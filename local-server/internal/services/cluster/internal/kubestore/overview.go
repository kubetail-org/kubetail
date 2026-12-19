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
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The dashboard overview: a cache's counts and its first few rows, read in SQL so the webview
// never downloads the objects behind them.

// overviewRowLimit is how many rows each of the overview's lists holds, so the value's size is
// fixed whatever the cluster holds. The problem pods hold problemPodLimit, the rows a new chat's
// glance lists.
const (
	overviewRowLimit = 3
	problemPodLimit  = 5
)

// Overview is one reading of the dashboard overview, for one namespace or every one.
type Overview struct {
	Nodes OverviewNodes
	Pods  OverviewPods
	// ProblemPods are the first few failing or pending pods.
	ProblemPods []OverviewPod
	// NamespaceCount is how many Namespace objects in scope the cache holds, and WorkloadCount
	// the workloads they hold; Namespaces is the busiest few of them.
	NamespaceCount int
	WorkloadCount  int
	Namespaces     []OverviewNamespace
	// WarningCount is how many Warning events in scope were last seen within the hour, and
	// Warnings the newest few of them.
	WarningCount int
	Warnings     []OverviewWarning
}

// OverviewNodes counts every node, whatever the namespace.
type OverviewNodes struct {
	Total int
	Ready int
}

// OverviewPods counts the pods in scope with a status, leaving out finished ones.
type OverviewPods struct {
	Total   int
	Running int
	Failing int
	Pending int
}

// OverviewPod is one problem pod.
type OverviewPod struct {
	UID       string
	Name      string
	Namespace string
	// OwnerKind and OwnerName are the workload that owns the pod, empty for none.
	OwnerKind     string
	OwnerName     string
	StatusLabel   string
	StatusVerdict string
	// StatusFirstSeenAt and StatusClusterAt are ObjectRow's, unix milliseconds, 0 for none.
	StatusFirstSeenAt int64
	StatusClusterAt   int64
	// StaticPodUID is the static Pod a mirror Pod stands for, empty for any other pod.
	StaticPodUID string
}

// OverviewNamespace is one namespace, with its workloads and every pod in it.
type OverviewNamespace struct {
	Name      string
	Workloads int
	Pods      int
}

// OverviewWarning is one Warning event. LastSeenAt is unix milliseconds.
type OverviewWarning struct {
	UID               string
	Reason            string
	InvolvedKind      string
	InvolvedNamespace string
	InvolvedName      string
	LastSeenAt        int64
}

// OverviewKeys are the bus keys of the writes an overview reads, so a write to any other kind
// wakes no reader of one. The catalog is one: an overview counts only the kinds it lists.
var OverviewKeys = []string{
	KindCatalogKey,
	ObjectsKey("v1", "pods"),
	ObjectsKey("v1", "nodes"),
	ObjectsKey("v1", "namespaces"),
	ObjectsKey("apps/v1", "deployments"),
	ObjectsKey("apps/v1", "statefulsets"),
	ObjectsKey("apps/v1", "daemonsets"),
	ObjectsKey("batch/v1", "cronjobs"),
	ObjectsKey("batch/v1", "jobs"),
	EventsKey,
}

// GetOverviewByNamespace reads the overview for namespace, "" for every namespace. now is the
// end of the hour the warnings are counted in. Every query runs in one read transaction, so
// the numbers describe one moment.
func (s *Store) GetOverviewByNamespace(ctx context.Context, namespace string, now time.Time) (Overview, error) {
	f, done, err := s.use()
	if err != nil {
		return Overview{}, err
	}
	defer done()
	var o Overview
	err = inReadTx(ctx, f, "read overview", func(st stmts) error {
		o = Overview{}
		if err := st.QueryRow(ctx, stmtOverviewNodes).Scan(&o.Nodes.Total, &o.Nodes.Ready); err != nil {
			return fmt.Errorf("nodes: %w", err)
		}
		if err := readOverviewPods(ctx, st, namespace, &o); err != nil {
			return fmt.Errorf("pods: %w", err)
		}
		if err := readOverviewNamespaces(ctx, st, namespace, &o); err != nil {
			return fmt.Errorf("namespaces: %w", err)
		}
		if err := readOverviewWarnings(ctx, st, namespace, now, &o); err != nil {
			return fmt.Errorf("warnings: %w", err)
		}
		return nil
	})
	return o, err
}

// inNamespace picks a statement's every-namespace form, or its one-namespace form.
func inNamespace(namespace string, every, one stmtID) stmtID {
	if namespace == "" {
		return every
	}
	return one
}

func readOverviewPods(ctx context.Context, st stmts, namespace string, o *Overview) error {
	if err := readOverviewPodCounts(ctx, st, namespace, o); err != nil {
		return err
	}
	if err := readOverviewProblemPods(ctx, st, namespace, o); err != nil {
		return err
	}
	// The owner and the mirror annotation are in the body alone: read it for the rows kept.
	for i := range o.ProblemPods {
		if err := readProblemPodBody(ctx, st, &o.ProblemPods[i]); err != nil {
			return err
		}
	}
	return nil
}

func readOverviewPodCounts(ctx context.Context, st stmts, namespace string, o *Overview) error {
	counts, err := st.Query(ctx, inNamespace(namespace, stmtOverviewPodCounts, stmtOverviewPodCountsIn), namespaceArgs(namespace)...)
	if err != nil {
		return err
	}
	defer counts.Close()
	for counts.Next() {
		var (
			verdict string
			n       int
		)
		if err := counts.Scan(&verdict, &n); err != nil { // coverage:ignore a verdict is a STRICT TEXT and a count an integer
			return err
		}
		o.Pods.Total += n
		switch verdict {
		case VerdictOK:
			o.Pods.Running = n
		case VerdictFailing:
			o.Pods.Failing = n
		case VerdictPending:
			o.Pods.Pending = n
		}
	}
	return counts.Err()
}

func readOverviewProblemPods(ctx context.Context, st stmts, namespace string, o *Overview) error {
	rows, err := st.Query(ctx, inNamespace(namespace, stmtOverviewProblemPods, stmtOverviewProblemPodsIn), namespace, problemPodLimit)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p OverviewPod
		if err := rows.Scan(&p.UID, &p.Name, &p.Namespace, &p.StatusLabel, &p.StatusVerdict, &p.StatusFirstSeenAt, &p.StatusClusterAt); err != nil { // coverage:ignore each column is the type it scans into
			return err
		}
		o.ProblemPods = append(o.ProblemPods, p)
	}
	return rows.Err()
}

// problemPodBody is what a problem pod's row reads off its body.
type problemPodBody struct {
	Metadata struct {
		Labels          map[string]string `json:"labels"`
		Annotations     map[string]string `json:"annotations"`
		OwnerReferences []struct {
			Kind       string `json:"kind"`
			Name       string `json:"name"`
			Controller bool   `json:"controller"`
		} `json:"ownerReferences"`
	} `json:"metadata"`
}

// readProblemPodBody fills a problem pod's owner and its static Pod's uid from its body. A body
// that will not load leaves both empty: the row is still worth showing.
func readProblemPodBody(ctx context.Context, st stmts, p *OverviewPod) error {
	var stored []byte
	if err := st.QueryRow(ctx, stmtSelectObjectBody, p.UID).Scan(&stored); err != nil {
		return err
	}
	raw, err := decompressRaw(stored)
	if err != nil { // coverage:ignore the write path compresses every body it stores
		return nil
	}
	var body problemPodBody
	if json.Unmarshal(raw, &body) != nil { // coverage:ignore a stored body is the JSON the write path marshalled
		return nil
	}
	meta := body.Metadata
	p.StaticPodUID = meta.Annotations["kubernetes.io/config.mirror"]
	for _, ref := range meta.OwnerReferences {
		if !ref.Controller {
			continue
		}
		if ref.Kind == "" || ref.Name == "" {
			break
		}
		p.OwnerKind, p.OwnerName = ref.Kind, ref.Name
		// A Deployment's pods are owned by a ReplicaSet named <deployment>-<pod-template-hash>.
		if hash := meta.Labels["pod-template-hash"]; ref.Kind == "ReplicaSet" && hash != "" {
			if name, ok := strings.CutSuffix(ref.Name, "-"+hash); ok {
				p.OwnerKind, p.OwnerName = "Deployment", name
			}
		}
		break
	}
	return nil
}

func readOverviewNamespaces(ctx context.Context, st stmts, namespace string, o *Overview) error {
	id := inNamespace(namespace, stmtOverviewNamespaces, stmtOverviewNamespacesIn)
	rows, err := st.Query(ctx, id, namespaceArgs(namespace)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n OverviewNamespace
		if err := rows.Scan(&n.Name, &n.Pods, &n.Workloads); err != nil { // coverage:ignore a name is a STRICT TEXT and each count an integer
			return err
		}
		o.NamespaceCount++
		o.WorkloadCount += n.Workloads
		// The busiest few so far: the most pods first, then by name in byte order.
		o.Namespaces = append(o.Namespaces, n)
		slices.SortFunc(o.Namespaces, func(a, b OverviewNamespace) int {
			return cmp.Or(cmp.Compare(b.Pods, a.Pods), strings.Compare(a.Name, b.Name))
		})
		if len(o.Namespaces) > overviewRowLimit {
			o.Namespaces = o.Namespaces[:overviewRowLimit]
		}
	}
	return rows.Err()
}

func readOverviewWarnings(ctx context.Context, st stmts, namespace string, now time.Time, o *Overview) error {
	since := now.Add(-time.Hour).UnixMilli()
	countID := inNamespace(namespace, stmtOverviewWarningCount, stmtOverviewWarningCountIn)
	if err := st.QueryRow(ctx, countID, append([]any{since}, namespaceArgs(namespace)...)...).Scan(&o.WarningCount); err != nil {
		return err
	}

	rows, err := st.Query(ctx, inNamespace(namespace, stmtOverviewWarnings, stmtOverviewWarningsIn), since, namespace, overviewRowLimit)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var w OverviewWarning
		if err := rows.Scan(&w.UID, &w.Reason, &w.InvolvedKind, &w.InvolvedNamespace, &w.InvolvedName, &w.LastSeenAt); err != nil { // coverage:ignore each column is the type it scans into
			return err
		}
		o.Warnings = append(o.Warnings, w)
	}
	return rows.Err()
}

// namespaceArgs binds a one-namespace statement's namespace, and nothing for an
// every-namespace one.
func namespaceArgs(namespace string) []any {
	if namespace == "" {
		return nil
	}
	return []any{namespace}
}
