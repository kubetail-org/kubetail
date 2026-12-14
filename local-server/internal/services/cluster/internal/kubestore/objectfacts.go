// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package kubestore

import (
	"database/sql"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The kind-specific code in the write path that feeds the materialized objects columns
// (phase, ready/total/restart, node_name). Those exist to make the cache QUERYABLE in SQL
// ("which pods are not ready") without unpacking a blob per row; the dashboard derives its
// cells from the verbatim body, except a pod's status, which podstatus.go reads. Being wrong
// here is a query nuance, never correctness: every column is nullable and the body is
// authoritative.
//
// It runs per object write across a cache's hundred-plus workers, so it reads through
// NestedFieldNoCopy rather than the deep-copying Nested{Slice,Map} helpers, and mutates
// nothing it reads.

// objectFacts is what an object's body says of its phase, counts and node, the columns a write
// materializes. The counts are NullInt64: the columns are nullable (a count that doesn't apply must stay NULL,
// not read as "none ready") and a value type keeps the per-object path allocation-free.
type objectFacts struct {
	// Phase is status.phase as the object has it, read for every kind.
	Phase        string
	ReadyCount   sql.NullInt64
	TotalCount   sql.NullInt64
	RestartCount sql.NullInt64
	NodeName     string
}

// conditionTrue is a condition's status when it holds. Spelled out here because importing
// it from k8s.io/api links every API group into the binary.
const conditionTrue = "True"

func count(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }

// readyOverTotal is the workload kinds' counts: ready of total replicas.
func readyOverTotal(ready, total int64) objectFacts {
	return objectFacts{ReadyCount: count(ready), TotalCount: count(total)}
}

// boolCounts is the counts of one-bit readiness (Node, PVC, Job), counted 0-or-1 of 1 so
// one "not ready" query spans them and the workload kinds.
func boolCounts(ok bool) objectFacts {
	ready := int64(0)
	if ok {
		ready = 1
	}
	return objectFacts{ReadyCount: count(ready), TotalCount: count(1)}
}

// objectFactReaders maps a built-in's identity to its counts, keyed on api GROUP and
// Kind — never Kind alone: a CRD named "Pod" in its own group is that user's kind, not a
// built-in whose fields it lacks. A Pod's facts come from its containerStatuses lists
// (podFacts).
var objectFactReaders = map[[2]string]func(*unstructured.Unstructured, []conditionRow) objectFacts{
	{"", "Node"}:                  nodeFacts,
	{"", "PersistentVolumeClaim"}: pvcFacts,
	{"apps", "Deployment"}:        replicaControllerFacts,
	{"apps", "StatefulSet"}:       replicaControllerFacts,
	{"apps", "ReplicaSet"}:        replicaControllerFacts,
	{"apps", "DaemonSet"}:         daemonSetFacts,
	{"batch", "Job"}:              jobFacts,
}

// readObjectFacts projects one object's facts: its phase, and the counts of a kind that has a
// reader. conditions are the object's, as conditionsOf reads them. The identity
// comes from the BODY, so how a collection was addressed can't change how its objects are read.
func readObjectFacts(u *unstructured.Unstructured, conditions []conditionRow) objectFacts {
	gk := groupKindOf(u)
	if gk == podGroupKind {
		return podFacts(u, readKubeContainerStatuses(u.Object))
	}
	var facts objectFacts
	if read, ok := objectFactReaders[gk]; ok {
		facts = read(u, conditions)
	}
	facts.Phase = phaseOf(u)
	return facts
}

// phaseOf is the body's status.phase. A phase that is not a string reads as none.
func phaseOf(u *unstructured.Unstructured) string {
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	return phase
}

// apiGroup returns the group half of an apiVersion ("apps/v1" → "apps"; core "v1" → "").
func apiGroup(apiVersion string) string {
	group, _, ok := strings.Cut(apiVersion, "/")
	if !ok {
		return ""
	}
	return group
}

// nestedSlice reads a slice without apimachinery's deep copy; callers only read scalars
// out of the elements, so the shared view is safe.
func nestedSlice(obj map[string]any, fields ...string) []any {
	v, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if !found || err != nil {
		return nil
	}
	s, _ := v.([]any)
	return s
}

// nestedMap reads a map without a copy, and whether it is there.
func nestedMap(obj map[string]any, fields ...string) (map[string]any, bool) {
	v, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if !found || err != nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// stringField is a map's string field, "" when it is absent or not a string.
func stringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// podGroupKind is a Pod's api group and kind.
var podGroupKind = [2]string{"", "Pod"}

// podFacts is a Pod's phase, node and counts: its regular containers ready of total, and the
// restarts of all its containers.
func podFacts(u *unstructured.Unstructured, kubeStatuses kubeContainerStatuses) objectFacts {
	nodeName, _, _ := unstructured.NestedString(u.Object, "spec", "nodeName")
	return objectFacts{
		Phase:        phaseOf(u),
		ReadyCount:   count(kubeStatuses.regulars.ready),
		TotalCount:   count(kubeStatuses.regulars.total),
		RestartCount: count(kubeStatuses.regulars.restartCount + kubeStatuses.inits.restartCount),
		NodeName:     nodeName,
	}
}

func replicaControllerFacts(u *unstructured.Unstructured, _ []conditionRow) objectFacts {
	// spec.replicas, not status.replicas: the observed count lags during scale-up, so a
	// desired-3 workload would read 0/0. Omitted defaults to 1.
	desired, found, _ := unstructured.NestedInt64(u.Object, "spec", "replicas")
	if !found {
		desired = 1
	}
	ready, _, _ := unstructured.NestedInt64(u.Object, "status", "readyReplicas")
	return readyOverTotal(ready, desired)
}

func daemonSetFacts(u *unstructured.Unstructured, _ []conditionRow) objectFacts {
	desired, _, _ := unstructured.NestedInt64(u.Object, "status", "desiredNumberScheduled")
	ready, _, _ := unstructured.NestedInt64(u.Object, "status", "numberReady")
	return readyOverTotal(ready, desired)
}

func nodeFacts(_ *unstructured.Unstructured, conditions []conditionRow) objectFacts {
	return boolCounts(conditionIsTrue(conditions, "Ready"))
}

func pvcFacts(u *unstructured.Unstructured, _ []conditionRow) objectFacts {
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	return boolCounts(phase == "Bound")
}

// jobFacts counts a Job ready once it is Complete.
func jobFacts(_ *unstructured.Unstructured, conditions []conditionRow) objectFacts {
	return boolCounts(conditionIsTrue(conditions, "Complete"))
}

// conditionIsTrue says the condition of conditionType has the status True.
func conditionIsTrue(conditions []conditionRow, conditionType string) bool {
	for _, c := range conditions {
		if c.Type == conditionType {
			return c.Status != nil && *c.Status == conditionTrue
		}
	}
	return false
}
