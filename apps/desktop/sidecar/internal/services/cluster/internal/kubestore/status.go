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

// statusReading is one object's status projection. The counts are NullInt64: the columns
// are nullable (a count that doesn't apply must stay NULL, not read as "none ready") and a
// value type keeps the per-object path allocation-free.
type statusReading struct {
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

// readyOverTotal is the workload kinds' reading: ready of total replicas.
func readyOverTotal(ready, total int64) statusReading {
	return statusReading{ReadyCount: count(ready), TotalCount: count(total)}
}

// boolReading is the reading of one-bit readiness (Node, PVC, Job), counted 0-or-1 of 1 so
// one "not ready" query spans them and the workload kinds.
func boolReading(ok bool) statusReading {
	ready := int64(0)
	if ok {
		ready = 1
	}
	return statusReading{ReadyCount: count(ready), TotalCount: count(1)}
}

// statusReaders maps a built-in's identity to its counts, keyed on api GROUP and Kind —
// never Kind alone: a CRD named "Pod" in its own group is that user's kind, not a
// built-in whose fields it lacks. A Pod's counts come from its container status lists
// (statusPod).
var statusReaders = map[[2]string]func(*unstructured.Unstructured, []conditionRow) statusReading{
	{"", "Node"}:                  statusNode,
	{"", "PersistentVolumeClaim"}: statusPVC,
	{"apps", "Deployment"}:        statusReplicaController,
	{"apps", "StatefulSet"}:       statusReplicaController,
	{"apps", "ReplicaSet"}:        statusReplicaController,
	{"apps", "DaemonSet"}:         statusDaemonSet,
	{"batch", "Job"}:              statusJob,
}

// extractStatus projects one object's status: its phase, and the counts of a kind that has
// a reader. conditions are the object's, as conditionsOf reads them. The identity comes from
// the BODY, so how a collection was addressed can't change how its objects are read.
func extractStatus(u *unstructured.Unstructured, conditions []conditionRow) statusReading {
	gk := groupKindOf(u)
	if gk == podGroupKind {
		return statusPod(u, readPodStatuses(u.Object))
	}
	var reading statusReading
	if read, ok := statusReaders[gk]; ok {
		reading = read(u, conditions)
	}
	reading.Phase = phaseOf(u)
	return reading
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

// statusList is one of a pod's container status lists, read in one pass: each status
// by the name of the container it describes, and the list's counts.
type statusList struct {
	byName       map[string]map[string]any
	ready        int64
	total        int64
	restartCount int64
}

// podStatuses are a pod's two container status lists. A write reads each once, and its counts,
// its containers rows and its containers' statuses all come from that reading.
type podStatuses struct {
	inits, regulars statusList
}

// readPodStatuses reads a pod body's status.initContainerStatuses and status.containerStatuses.
func readPodStatuses(pod map[string]any) podStatuses {
	return podStatuses{
		inits:    readStatusList(nestedSlice(pod, "status", "initContainerStatuses")),
		regulars: readStatusList(nestedSlice(pod, "status", "containerStatuses")),
	}
}

// readStatusList reads one containerStatuses-shaped list. A status with no name counts,
// but no container finds it.
func readStatusList(list []any) statusList {
	out := statusList{byName: make(map[string]map[string]any, len(list)), total: int64(len(list))}
	for _, s := range list {
		m, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if name, _, _ := unstructured.NestedString(m, "name"); name != "" {
			out.byName[name] = m
		}
		if r, _, _ := unstructured.NestedBool(m, "ready"); r {
			out.ready++
		}
		if n, _, _ := unstructured.NestedInt64(m, "restartCount"); n > 0 {
			out.restartCount += n
		}
	}
	return out
}

// podGroupKind is a Pod's api group and kind.
var podGroupKind = [2]string{"", "Pod"}

// statusPod is a Pod's reading: its regular containers ready of total, and the restarts of all
// its containers.
func statusPod(u *unstructured.Unstructured, statuses podStatuses) statusReading {
	nodeName, _, _ := unstructured.NestedString(u.Object, "spec", "nodeName")
	return statusReading{
		Phase:        phaseOf(u),
		ReadyCount:   count(statuses.regulars.ready),
		TotalCount:   count(statuses.regulars.total),
		RestartCount: count(statuses.regulars.restartCount + statuses.inits.restartCount),
		NodeName:     nodeName,
	}
}

func statusReplicaController(u *unstructured.Unstructured, _ []conditionRow) statusReading {
	// spec.replicas, not status.replicas: the observed count lags during scale-up, so a
	// desired-3 workload would read 0/0. Omitted defaults to 1.
	desired, found, _ := unstructured.NestedInt64(u.Object, "spec", "replicas")
	if !found {
		desired = 1
	}
	ready, _, _ := unstructured.NestedInt64(u.Object, "status", "readyReplicas")
	return readyOverTotal(ready, desired)
}

func statusDaemonSet(u *unstructured.Unstructured, _ []conditionRow) statusReading {
	desired, _, _ := unstructured.NestedInt64(u.Object, "status", "desiredNumberScheduled")
	ready, _, _ := unstructured.NestedInt64(u.Object, "status", "numberReady")
	return readyOverTotal(ready, desired)
}

func statusNode(_ *unstructured.Unstructured, conditions []conditionRow) statusReading {
	return boolReading(conditionIsTrue(conditions, "Ready"))
}

func statusPVC(u *unstructured.Unstructured, _ []conditionRow) statusReading {
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	return boolReading(phase == "Bound")
}

// statusJob counts a Job ready once it is Complete.
func statusJob(_ *unstructured.Unstructured, conditions []conditionRow) statusReading {
	return boolReading(conditionIsTrue(conditions, "Complete"))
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
