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
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
)

var (
	nodeKind        = Kind{APIVersion: "v1", Kind: "Node", Resource: "nodes"}
	namespaceKind   = Kind{APIVersion: "v1", Kind: "Namespace", Resource: "namespaces"}
	statefulSetKind = Kind{APIVersion: "apps/v1", Kind: "StatefulSet", Resource: "statefulsets"}
	daemonSetKind   = Kind{APIVersion: "apps/v1", Kind: "DaemonSet", Resource: "daemonsets"}
	cronJobKind     = Kind{APIVersion: "batch/v1", Kind: "CronJob", Resource: "cronjobs"}
	jobKind         = Kind{APIVersion: "batch/v1", Kind: "Job", Resource: "jobs"}
)

// overviewNow is the clock every overview test reads at.
var overviewNow = time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)

// apply writes one object, failing the test on an error.
func apply(t *testing.T, s *Store, k Kind, u *unstructured.Unstructured) {
	t.Helper()
	require.NoError(t, s.ApplyChange(context.Background(), k, watch.Added, u))
}

// overviewOf reads the store's overview at overviewNow.
func overviewOf(t *testing.T, s *Store, namespace string) Overview {
	t.Helper()
	o, err := s.GetOverviewByNamespace(context.Background(), namespace, overviewNow)
	require.NoError(t, err)
	return o
}

// object builds a body of kind k with a uid, namespace and name, plus any top-level fields.
func object(k Kind, uid, namespace, name string, fields map[string]any) *unstructured.Unstructured {
	u := obj(map[string]any{
		"apiVersion": k.APIVersion, "kind": k.Kind,
		"metadata": map[string]any{"uid": uid, "namespace": namespace, "name": name, "resourceVersion": "1"},
	})
	maps.Copy(u.Object, fields)
	return u
}

// statusPodIn builds a pod in namespace whose status reads as tone: ok is ready and running,
// failing crash-loops, pending waits to start, done has Succeeded, unread carries no status.
func statusPodIn(uid, namespace, tone string) *unstructured.Unstructured {
	statuses := map[string]map[string]any{
		"ok":      {"phase": "Running", "conditions": []any{map[string]any{"type": "Ready", "status": "True"}}},
		"failing": {"phase": "Running", "containerStatuses": []any{waiting("app", "CrashLoopBackOff")}},
		"pending": {"phase": "Pending"},
		"done":    {"phase": "Succeeded"},
	}
	fields := map[string]any{}
	if status, ok := statuses[tone]; ok {
		fields["status"] = status
	}
	return object(podKind, uid, namespace, uid, fields)
}

func nodeBody(uid, ready string) *unstructured.Unstructured {
	return object(nodeKind, uid, "", uid, map[string]any{"status": map[string]any{
		"conditions": []any{map[string]any{"type": "Ready", "status": ready}},
	}})
}

func TestTheOverviewOfAnEmptyStoreIsZero(t *testing.T) {
	t.Parallel()

	o := overviewOf(t, newTestStore(t), "")

	assert.Equal(t, Overview{
		ProblemPods: []OverviewPod{},
		Namespaces:  []OverviewNamespace{},
		Warnings:    []OverviewWarning{},
	}, o)
}

// Nodes belong to no namespace, so every scope counts them all. Pods are counted in scope,
// leaving out finished ones and those with no status yet.
func TestTheOverviewCountsNodesAndPods(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	apply(t, s, nodeKind, nodeBody("n-1", "True"))
	apply(t, s, nodeKind, nodeBody("n-2", "True"))
	apply(t, s, nodeKind, nodeBody("n-3", "False"))
	for i, tone := range []string{"ok", "ok", "failing", "pending", "done", "unread"} {
		apply(t, s, podKind, statusPodIn(fmt.Sprintf("prod-%d", i), "prod", tone))
	}
	apply(t, s, podKind, statusPodIn("dev-0", "dev", "failing"))

	all := overviewOf(t, s, "")
	assert.Equal(t, OverviewNodes{Total: 3, Ready: 2}, all.Nodes)
	assert.Equal(t, OverviewPods{Total: 5, Running: 2, Failing: 2, Pending: 1}, all.Pods)

	prod := overviewOf(t, s, "prod")
	assert.Equal(t, OverviewNodes{Total: 3, Ready: 2}, prod.Nodes)
	assert.Equal(t, OverviewPods{Total: 4, Running: 2, Failing: 1, Pending: 1}, prod.Pods)
}

// problemPod builds a failing or pending pod in namespace whose status began at since
// ("" for a pod that carries no time), owned by owners.
func problemPod(uid, namespace, tone, since string, owners ...map[string]any) *unstructured.Unstructured {
	u := statusPodIn(uid, namespace, tone)
	meta := u.Object["metadata"].(map[string]any)
	if since != "" {
		meta["creationTimestamp"] = since
	}
	if len(owners) > 0 {
		refs := make([]any, len(owners))
		for i, o := range owners {
			refs[i] = o
		}
		meta["ownerReferences"] = refs
	}
	return u
}

// controller is a controller owner reference.
func controller(kind, name string) map[string]any {
	return map[string]any{"uid": "owner-" + name, "kind": kind, "name": name, "controller": true}
}

func problemNames(o Overview) []string {
	names := make([]string, len(o.ProblemPods))
	for i, p := range o.ProblemPods {
		names[i] = p.Namespace + "/" + p.Name
	}
	return names
}

// Failing before pending, then the longest-standing first, a pod with no time after every
// dated one, then by namespace and name. Only the first three are kept.
func TestTheOverviewOrdersProblemPods(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	apply(t, s, podKind, problemPod("p-new", "prod", "pending", "2024-06-01T11:00:00Z"))
	apply(t, s, podKind, problemPod("p-old", "prod", "pending", "2024-06-01T09:00:00Z"))
	apply(t, s, podKind, problemPod("f-undated", "prod", "failing", ""))
	apply(t, s, podKind, problemPod("f-new", "prod", "failing", "2024-06-01T11:00:00Z"))
	apply(t, s, podKind, problemPod("ok", "prod", "ok", "2024-06-01T08:00:00Z"))

	o := overviewOf(t, s, "")

	assert.Equal(t, []string{"prod/f-new", "prod/f-undated", "prod/p-old"}, problemNames(o))
	assert.Equal(t, OverviewPod{
		UID: "f-new", Namespace: "prod", Name: "f-new", Label: "CrashLoopBackOff", Tone: ToneFailing,
		Since: time.Date(2024, 6, 1, 11, 0, 0, 0, time.UTC).UnixMilli(),
	}, o.ProblemPods[0])
	assert.Zero(t, o.ProblemPods[1].Since, "an undated pod carries no time")
}

// Ties fall to namespace, then name, so the three kept are the same on every read.
func TestTheOverviewKeepsTheSameThreeOfATie(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for _, p := range [][2]string{{"b", "x"}, {"a", "z"}, {"a", "y"}, {"c", "a"}} {
		apply(t, s, podKind, problemPod(p[0]+p[1], p[0], "failing", "2024-06-01T10:00:00Z"))
	}

	for range 3 {
		assert.Equal(t, []string{"a/ay", "a/az", "b/bx"}, problemNames(overviewOf(t, s, "")))
	}
}

// A problem pod in another namespace is not in scope.
func TestTheOverviewScopesProblemPods(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	apply(t, s, podKind, problemPod("a", "prod", "failing", "2024-06-01T10:00:00Z"))
	apply(t, s, podKind, problemPod("b", "dev", "failing", "2024-06-01T09:00:00Z"))

	assert.Equal(t, []string{"prod/a"}, problemNames(overviewOf(t, s, "prod")))
}

// A pod's owner is its controller, none when it names no kind. A ReplicaSet named <deployment>-<pod-template-hash>
// reads as its Deployment, whether or not the cache holds the ReplicaSet.
func TestTheOverviewNamesAProblemPodsOwner(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	deployed := problemPod("a", "prod", "failing", "2024-06-01T09:00:00Z", controller("ReplicaSet", "api-7d9f"))
	deployed.Object["metadata"].(map[string]any)["labels"] = map[string]any{"pod-template-hash": "7d9f"}
	apply(t, s, podKind, deployed)
	apply(t, s, podKind, problemPod("b", "prod", "failing", "2024-06-01T10:00:00Z",
		map[string]any{"uid": "u-other", "kind": "Node", "name": "n-1"}, controller("Job", "backup")))
	apply(t, s, podKind, problemPod("c", "prod", "failing", "2024-06-01T11:00:00Z",
		map[string]any{"uid": "u-kindless", "controller": true}))

	o := overviewOf(t, s, "")

	require.Len(t, o.ProblemPods, 3)
	assert.Equal(t, [2]string{"Deployment", "api"}, [2]string{o.ProblemPods[0].OwnerKind, o.ProblemPods[0].OwnerName})
	assert.Equal(t, [2]string{"Job", "backup"}, [2]string{o.ProblemPods[1].OwnerKind, o.ProblemPods[1].OwnerName})
	assert.Equal(t, [2]string{"", ""}, [2]string{o.ProblemPods[2].OwnerKind, o.ProblemPods[2].OwnerName})
}

func namespaceBody(name string) *unstructured.Unstructured {
	return object(namespaceKind, "ns-"+name, "", name, nil)
}

// A namespace's row counts every pod in it, finished ones included, and its workloads: its
// Deployments, StatefulSets, DaemonSets and CronJobs, and the Jobs no CronJob created,
// whether or not the cache holds that CronJob. Most pods first, then by name in byte order.
func TestTheOverviewCountsEachNamespace(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for _, name := range []string{"prod", "dev", "Batch", "empty"} {
		apply(t, s, namespaceKind, namespaceBody(name))
	}
	apply(t, s, podKind, statusPodIn("p-1", "prod", "ok"))
	apply(t, s, podKind, statusPodIn("p-2", "prod", "done"))
	apply(t, s, podKind, statusPodIn("p-3", "prod", "unread"))
	apply(t, s, podKind, statusPodIn("d-1", "dev", "failing"))
	apply(t, s, podKind, statusPodIn("b-1", "Batch", "ok"))
	apply(t, s, deploymentKind, object(deploymentKind, "dep", "prod", "api", nil))
	apply(t, s, statefulSetKind, object(statefulSetKind, "sts", "prod", "db", nil))
	apply(t, s, daemonSetKind, object(daemonSetKind, "ds", "prod", "agent", nil))
	apply(t, s, cronJobKind, object(cronJobKind, "cj", "dev", "nightly", nil))
	scheduled := object(jobKind, "job-1", "dev", "nightly-1", nil)
	scheduled.Object["metadata"].(map[string]any)["ownerReferences"] = []any{controller("CronJob", "nightly")}
	apply(t, s, jobKind, scheduled)
	orphaned := object(jobKind, "job-2", "Batch", "gone-1", nil)
	orphaned.Object["metadata"].(map[string]any)["ownerReferences"] = []any{controller("CronJob", "gone")}
	apply(t, s, jobKind, orphaned)
	apply(t, s, jobKind, object(jobKind, "job-3", "Batch", "migrate", nil))

	assert.Equal(t, []OverviewNamespace{
		{Name: "prod", Workloads: 3, Pods: 3},
		{Name: "Batch", Workloads: 1, Pods: 1},
		{Name: "dev", Workloads: 1, Pods: 1},
		{Name: "empty", Workloads: 0, Pods: 0},
	}, overviewOf(t, s, "").Namespaces)
	assert.Equal(t, []OverviewNamespace{{Name: "dev", Workloads: 1, Pods: 1}}, overviewOf(t, s, "dev").Namespaces)
}

// The read has no row limit, so a cluster with more namespaces than any of the sidecar's
// own queries would return still lists every one.
func TestTheOverviewListsEveryNamespace(t *testing.T) {
	t.Parallel()

	const n = 10_001
	s := newTestStore(t)
	items := make([]*unstructured.Unstructured, n)
	for i := range items {
		items[i] = namespaceBody(fmt.Sprintf("ns-%05d", i))
	}
	session := beginReplace(t, s, namespaceKind)
	require.NoError(t, session.WritePage(context.Background(), items))
	_, err := session.Commit(context.Background(), "1")
	require.NoError(t, err)

	assert.Len(t, overviewOf(t, s, "").Namespaces, n)
}

// warning builds an event of type kind about a pod in namespace, last seen ago before
// overviewNow ("" for an event that carries no time).
func warning(uid, kind, namespace string, ago time.Duration, count int64) *unstructured.Unstructured {
	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"uid": uid, "name": uid, "resourceVersion": "1"},
		"involvedObject": map[string]any{"kind": "Pod", "namespace": namespace, "name": "api-0"},
		"type":           kind, "reason": "BackOff", "count": count,
	})
	if ago != noTime {
		u.Object["lastTimestamp"] = overviewNow.Add(-ago).Format(time.RFC3339)
	}
	return u
}

// noTime is the age of an event that carries no lastSeen.
const noTime = time.Duration(-1 << 62)

func warningUIDs(o Overview) []string {
	uids := make([]string, len(o.Warnings))
	for i, w := range o.Warnings {
		uids[i] = w.UID
	}
	return uids
}

// A warning counts when it was last seen within the hour before now, once whatever its
// count, and one dated after now counts, to allow for clock skew. One with no time, one
// older than the hour and a Normal event do not.
func TestTheOverviewCountsTheLastHoursWarnings(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	apply(t, s, eventsKind, warning("w-new", "Warning", "prod", time.Minute, 40))
	apply(t, s, eventsKind, warning("w-future", "Warning", "prod", -time.Minute, 1))
	apply(t, s, eventsKind, warning("w-59", "Warning", "dev", 59*time.Minute, 1))
	apply(t, s, eventsKind, warning("w-61", "Warning", "prod", 61*time.Minute, 1))
	apply(t, s, eventsKind, warning("w-undated", "Warning", "prod", noTime, 1))
	apply(t, s, eventsKind, warning("normal", "Normal", "prod", time.Minute, 1))

	all := overviewOf(t, s, "")
	assert.Equal(t, 3, all.WarningCount)
	assert.Equal(t, []string{"w-future", "w-new", "w-59"}, warningUIDs(all))
	assert.Equal(t, OverviewWarning{
		UID: "w-new", Reason: "BackOff", InvolvedKind: "Pod", InvolvedNamespace: "prod", InvolvedName: "api-0",
		LastSeen: overviewNow.Add(-time.Minute).UnixMilli(),
	}, all.Warnings[1])

	prod := overviewOf(t, s, "prod")
	assert.Equal(t, 2, prod.WarningCount)
	assert.Equal(t, []string{"w-future", "w-new"}, warningUIDs(prod))
}

// Newest first, ties by uid descending, and only the newest three are listed beside the
// count of all of them.
func TestTheOverviewListsTheNewestThreeWarnings(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	for _, uid := range []string{"a", "b", "c", "d"} {
		apply(t, s, eventsKind, warning(uid, "Warning", "prod", time.Minute, 1))
	}
	apply(t, s, eventsKind, warning("e", "Warning", "prod", 2*time.Minute, 1))

	o := overviewOf(t, s, "")
	assert.Equal(t, 5, o.WarningCount)
	assert.Equal(t, []string{"d", "c", "b"}, warningUIDs(o))
}

// With no write at all, a warning leaves the value once it is more than an hour old.
func TestAWarningLeavesTheOverviewAfterAnHour(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	apply(t, s, eventsKind, warning("w", "Warning", "prod", 59*time.Minute, 1))

	later, err := s.GetOverviewByNamespace(context.Background(), "", overviewNow.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 1, overviewOf(t, s, "").WarningCount)
	assert.Zero(t, later.WarningCount)
}

// seedOverview fills a store as a cluster of pods pods in 50 namespaces would: a
// Deployment per ten pods, and one Warning event per pod.
func seedOverview(b *testing.B, s *Store, pods int) {
	b.Helper()
	ctx := context.Background()
	write := func(k Kind, items []*unstructured.Unstructured) {
		session, err := s.BeginReplace(k)
		require.NoError(b, err)
		for page := range slices.Chunk(items, 500) {
			require.NoError(b, session.WritePage(ctx, page))
		}
		_, err = session.Commit(ctx, "1")
		require.NoError(b, err)
	}
	tones := []string{"ok", "ok", "ok", "ok", "ok", "ok", "ok", "failing", "pending", "done"}
	var namespaces, podItems, deployments, events []*unstructured.Unstructured
	for i := range 50 {
		namespaces = append(namespaces, namespaceBody(fmt.Sprintf("ns-%02d", i)))
	}
	for i := range pods {
		ns := fmt.Sprintf("ns-%02d", i%50)
		p := problemPod(fmt.Sprintf("pod-%d", i), ns, tones[i%len(tones)], "2024-06-01T10:00:00Z",
			controller("ReplicaSet", fmt.Sprintf("app-%d-7d9f", i/10)))
		p.Object["metadata"].(map[string]any)["labels"] = map[string]any{"pod-template-hash": "7d9f"}
		podItems = append(podItems, p)
		events = append(events, warning(fmt.Sprintf("ev-%d", i), "Warning", ns, time.Duration(i)*time.Second, 1))
		if i%10 == 0 {
			deployments = append(deployments, object(deploymentKind, fmt.Sprintf("dep-%d", i), ns, fmt.Sprintf("app-%d", i/10), nil))
		}
	}
	write(namespaceKind, namespaces)
	write(podKind, podItems)
	write(deploymentKind, deployments)
	write(eventsKind, events)
}

// The overview's read on a seeded file, at every scope and at one namespace. The 10,000-pod
// read is the one the page's first frame waits on.
func BenchmarkGetOverviewByNamespace(b *testing.B) {
	for _, pods := range []int{10_000, 100_000} {
		m := NewManager(b.TempDir(), Retention{})
		s, err := m.OpenOrCreate(1)
		require.NoError(b, err)
		seedOverview(b, s, pods)
		for _, namespace := range []string{"", "ns-07"} {
			b.Run(fmt.Sprintf("pods=%d/namespace=%q", pods, namespace), func(b *testing.B) {
				for b.Loop() {
					if _, err := s.GetOverviewByNamespace(context.Background(), namespace, overviewNow); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
		s.Release()
		require.NoError(b, m.Close())
	}
}

// A read that cannot reach its file or its tables reports the fault, rather than an
// overview of an empty cluster.
func TestTheOverviewReportsWhatItCannotRead(t *testing.T) {
	t.Parallel()

	for name, breakStore := range map[string]func(t *testing.T, s *Store){
		"the objects":        func(t *testing.T, s *Store) { dropTable(t, s, "objects") },
		"the events":         func(t *testing.T, s *Store) { dropTable(t, s, "events") },
		"a pod's owner refs": func(t *testing.T, s *Store) { dropTable(t, s, "owner_refs") },
		// A view in the table's place, so the read prepares and then scans a value its row
		// cannot hold.
		"a warning that will not scan": func(t *testing.T, s *Store) {
			swapTable(t, s, "events", `SELECT 'w' AS uid, 'BackOff' AS reason, 'Pod' AS involved_kind,
				'prod' AS involved_ns, 'api-0' AS involved_name, 'Warning' AS type, 'x' AS last_seen`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			apply(t, s, podKind, problemPod("a", "prod", "failing", "2024-06-01T10:00:00Z"))
			breakStore(t, s)

			_, err := s.GetOverviewByNamespace(context.Background(), "", overviewNow)
			assert.Error(t, err)
		})
	}
}

func TestTheOverviewOfAClosedStoreFails(t *testing.T) {
	t.Parallel()

	_, err := closedStore(t).GetOverviewByNamespace(context.Background(), "", overviewNow)
	assert.ErrorIs(t, err, ErrClosed)
}

// A node count that will not scan ends the read there.
func TestTheOverviewReportsARowThatWillNotScan(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	swapTable(t, s, "objects", `SELECT 'v1' AS api_version, 'Node' AS kind, 'x' AS ready_count`)

	_, err := s.GetOverviewByNamespace(context.Background(), "", overviewNow)
	assert.Error(t, err)
}
