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
	namespaceKind   = Kind{APIVersion: "v1", Kind: "Namespace", Resource: "namespaces"}
	statefulSetKind = Kind{APIVersion: "apps/v1", Kind: "StatefulSet", Resource: "statefulsets"}
	daemonSetKind   = Kind{APIVersion: "apps/v1", Kind: "DaemonSet", Resource: "daemonsets"}
	cronJobKind     = Kind{APIVersion: "batch/v1", Kind: "CronJob", Resource: "cronjobs"}
	jobKind         = Kind{APIVersion: "batch/v1", Kind: "Job", Resource: "jobs"}
)

// overviewNow is the clock every overview test reads at.
var overviewNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// overviewKindRows are the kinds an overview reads, as a discovery sweep lists them.
var overviewKindRows = []KindCatalogRow{
	podRow, deploymentRow,
	{APIVersion: "v1", Kind: "Node", Resource: "nodes", Scope: ScopeCluster},
	{APIVersion: "v1", Kind: "Namespace", Resource: "namespaces", Scope: ScopeCluster},
	{APIVersion: "apps/v1", Kind: "StatefulSet", Resource: "statefulsets", Scope: ScopeNamespaced},
	{APIVersion: "apps/v1", Kind: "DaemonSet", Resource: "daemonsets", Scope: ScopeNamespaced},
	{APIVersion: "batch/v1", Kind: "CronJob", Resource: "cronjobs", Scope: ScopeNamespaced},
	{APIVersion: "batch/v1", Kind: "Job", Resource: "jobs", Scope: ScopeNamespaced},
}

// overviewStore is a store whose catalog lists the kinds an overview reads.
func overviewStore(t testing.TB) *Store {
	t.Helper()
	s := newTestStore(t)
	require.NoError(t, s.SyncKindCatalog(context.Background(), overviewKindRows, true, 1))
	return s
}

// put writes each body as a watch delta of k.
func put(t testing.TB, s *Store, k Kind, bodies ...*unstructured.Unstructured) {
	t.Helper()
	for _, u := range bodies {
		require.NoError(t, s.ApplyChange(context.Background(), k, watch.Added, u))
	}
}

// object builds a body of k named ns/name, its uid ns/name, with meta added to its metadata
// and rest added to the body; both are JSON members, or "".
func object(t testing.TB, k Kind, ns, name, meta, rest string) *unstructured.Unstructured {
	t.Helper()
	if meta != "" {
		meta = "," + meta
	}
	if rest != "" {
		rest = "," + rest
	}
	return jsonBody(t, fmt.Sprintf(`{"apiVersion":%q,"kind":%q,"metadata":{"uid":"%s/%s","name":%q,"namespace":%q,"resourceVersion":"1"%s}%s}`,
		k.APIVersion, k.Kind, ns, name, name, ns, meta, rest))
}

// overviewPod is a pod whose status is status, a JSON object.
func overviewPod(t testing.TB, ns, name, status string) *unstructured.Unstructured {
	t.Helper()
	return withContainerSpecs(t, object(t, podKind, ns, name, "", `"status":`+status))
}

const (
	runningPod   = `{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}`
	notReadyPod  = `{"phase":"Running","conditions":[{"type":"Ready","status":"False"}]}`
	succeededPod = `{"phase":"Succeeded"}`
)

// crashingPod is a crash-looping pod whose Ready condition last changed at since, or that has
// no time at all when since is "".
func crashingPod(since string) string {
	conditions := ""
	if since != "" {
		conditions = fmt.Sprintf(`,"conditions":[{"type":"Ready","status":"False","lastTransitionTime":%q}]`, since)
	}
	return `{"phase":"Running","containerStatuses":[{"name":"web","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]` + conditions + `}`
}

// failedPod is a pod's status whose container exited with an error at finishedAt, the time the
// cluster puts on its reading.
func failedPod(finishedAt string) string {
	return fmt.Sprintf(`{"phase":"Running","containerStatuses":[{"name":"web",
		"state":{"terminated":{"exitCode":1,"reason":"Error","finishedAt":%q}}}]}`, finishedAt)
}

func namespaceObject(t testing.TB, name string) *unstructured.Unstructured {
	t.Helper()
	return object(t, namespaceKind, "", name, "", "")
}

func readyNode(t testing.TB, name string, ready bool) *unstructured.Unstructured {
	t.Helper()
	status := "False"
	if ready {
		status = "True"
	}
	return object(t, nodeKind, "", name, "", fmt.Sprintf(`"status":{"conditions":[{"type":"Ready","status":%q}]}`, status))
}

// warningIn is a Warning event about a pod in ns, last seen at lastSeen, or never when it is zero.
func warningIn(t testing.TB, uid, ns string, lastSeen time.Time) *unstructured.Unstructured {
	t.Helper()
	seen := ""
	if !lastSeen.IsZero() {
		seen = fmt.Sprintf(`,"lastTimestamp":%q`, lastSeen.Format(time.RFC3339))
	}
	return jsonBody(t, fmt.Sprintf(`{"apiVersion":"v1","kind":"Event","type":"Warning","reason":"BackOff",
		"metadata":{"uid":%q,"name":%q,"namespace":%q},
		"involvedObject":{"kind":"Pod","namespace":%q,"name":"web"}%s}`, uid, uid, ns, ns, seen))
}

func overviewOf(t *testing.T, s *Store, namespace string) Overview {
	t.Helper()
	o, err := s.GetOverviewByNamespace(context.Background(), namespace, overviewNow)
	require.NoError(t, err)
	return o
}

func TestTheOverviewOfAnEmptyStoreIsZero(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Overview{}, overviewOf(t, newTestStore(t), ""))
}

func TestTheOverviewCountsEveryNodeWhateverTheNamespace(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	put(t, s, nodeKind, readyNode(t, "a", true), readyNode(t, "b", true), readyNode(t, "c", false))

	want := OverviewNodes{Total: 3, Ready: 2}
	assert.Equal(t, want, overviewOf(t, s, "").Nodes)
	assert.Equal(t, want, overviewOf(t, s, "shop").Nodes)
}

func TestTheOverviewCountsThePodsInScope(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	put(t, s, podKind,
		overviewPod(t, "shop", "running", runningPod),
		overviewPod(t, "shop", "not-ready", notReadyPod),
		overviewPod(t, "shop", "crashing", crashingPod("2026-11-30T10:00:00Z")),
		overviewPod(t, "shop", "done", succeededPod),
		object(t, podKind, "shop", "no-status", "", ""),
		overviewPod(t, "ops", "running", runningPod),
	)

	assert.Equal(t, OverviewPods{Total: 4, Running: 2, Failing: 1, Pending: 1}, overviewOf(t, s, "").Pods)
	assert.Equal(t, OverviewPods{Total: 3, Running: 1, Failing: 1, Pending: 1}, overviewOf(t, s, "shop").Pods)
}

func TestTheOverviewListsTheProblemPodsFailingFirstThenTheLongestStanding(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	f := openFileOf(t, s)
	at := func(rfc3339 string) func() int64 {
		clock := ms(t, rfc3339)
		return func() int64 { return clock }
	}
	f.now = at("2026-11-30T12:00:00Z")
	put(t, s, podKind, overviewPod(t, "shop", "pending", notReadyPod), overviewPod(t, "shop", "older", crashingPod("")))
	f.now = at("2026-11-30T13:00:00Z")
	put(t, s, podKind, overviewPod(t, "shop", "newer", crashingPod("")))
	// First seen last, but the cluster dates its failure before the others were seen.
	put(t, s, podKind, overviewPod(t, "shop", "dated", failedPod("2026-11-30T09:00:00Z")))

	var names []string
	for _, p := range overviewOf(t, s, "").ProblemPods {
		names = append(names, p.Name)
	}
	assert.Equal(t, []string{"dated", "older", "newer"}, names, "three rows, the pending one past them")
}

func TestTheProblemPodsKeptAreTheSameOnEveryRead(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	openFileOf(t, s).now = func() int64 { return 1000 }
	since := crashingPod("2026-11-30T10:00:00Z")
	put(t, s, podKind,
		overviewPod(t, "shop", "b", since),
		overviewPod(t, "ops", "z", since),
		overviewPod(t, "shop", "a", since),
		overviewPod(t, "web", "a", since),
	)

	var kept []string
	for _, p := range overviewOf(t, s, "").ProblemPods {
		kept = append(kept, p.Namespace+"/"+p.Name)
	}
	assert.Equal(t, []string{"ops/z", "shop/a", "shop/b"}, kept)
}

func TestAProblemPodCarriesItsStatusAndSince(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	openFileOf(t, s).now = func() int64 { return 1000 }
	put(t, s, podKind, overviewPod(t, "shop", "web", failedPod("2026-11-30T10:00:00Z")))

	assert.Equal(t, []OverviewPod{{
		UID: "shop/web", Name: "web", Namespace: "shop",
		StatusLabel: "Error", StatusVerdict: verdictFailing,
		StatusFirstSeenAt: 1000, StatusClusterAt: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC).UnixMilli(),
	}}, overviewOf(t, s, "").ProblemPods)
}

func TestAProblemPodNamesItsWorkload(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	// The ReplicaSet is not in the store: the owner is read off the pod.
	put(t, s, podKind,
		withContainerSpecs(t, object(t, podKind, "shop", "web-7d9f-x", `"labels":{"pod-template-hash":"7d9f"},
			"ownerReferences":[{"uid":"rs","kind":"ReplicaSet","name":"web-7d9f","controller":true}]`,
			`"status":`+failedPod("2026-11-30T09:00:00Z"))),
		withContainerSpecs(t, object(t, podKind, "shop", "db-0", `"ownerReferences":[{"uid":"sts","kind":"StatefulSet","name":"db","controller":true}]`,
			`"status":`+failedPod("2026-11-30T10:00:00Z"))),
		overviewPod(t, "shop", "bare", failedPod("2026-11-30T11:00:00Z")),
	)

	var owners [][2]string
	for _, p := range overviewOf(t, s, "").ProblemPods {
		owners = append(owners, [2]string{p.OwnerKind, p.OwnerName})
	}
	assert.Equal(t, [][2]string{{"Deployment", "web"}, {"StatefulSet", "db"}, {"", ""}}, owners)
}

// The owner is the first controller reference, as ownerOf reads it: one that is not a controller
// is passed over, and a controller naming no kind leaves the pod with no owner.
func TestAProblemPodsOwnerIsItsFirstController(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	put(t, s, podKind,
		object(t, podKind, "shop", "a", `"ownerReferences":[{"uid":"n","kind":"Node","name":"node-1"},
			{"uid":"j","kind":"Job","name":"once","controller":true}]`, `"status":`+crashingPod("2026-11-30T09:00:00Z")),
		object(t, podKind, "shop", "b", `"ownerReferences":[{"uid":"x","name":"nameless","controller":true},
			{"uid":"j","kind":"Job","name":"once","controller":true}]`, `"status":`+crashingPod("2026-11-30T10:00:00Z")),
	)

	pods := overviewOf(t, s, "").ProblemPods
	require.Len(t, pods, 2)
	assert.Equal(t, [2]string{"Job", "once"}, [2]string{pods[0].OwnerKind, pods[0].OwnerName})
	assert.Equal(t, [2]string{"", ""}, [2]string{pods[1].OwnerKind, pods[1].OwnerName})
}

// Each step of the read is its own statement, and a step that fails fails the read rather than
// answering a part of the overview as the whole of it.
func TestGetOverviewByNamespaceReportsAReadItCannotMake(t *testing.T) {
	t.Parallel()

	// Each break, and the step of the read it fails.
	breaks := map[string]struct {
		step string
		brk  func(*testing.T, *Store)
	}{
		"the nodes": {"nodes", func(t *testing.T, s *Store) { dropTable(t, s, "objects") }},
		"the pod counts": {"pods", func(t *testing.T, s *Store) {
			swapTable(t, s, "objects", `SELECT 'v1' AS api_version, 'Node' AS kind, 1 AS ready_count`)
		}},
		"the problem pods": {"pods", func(t *testing.T, s *Store) {
			swapTable(t, s, "objects", `SELECT 'v1' AS api_version, 'Node' AS kind, 1 AS ready_count,
				NULL AS status_verdict, NULL AS phase, '' AS namespace`)
		}},
		"a problem pod's body": {"pods", func(t *testing.T, s *Store) {
			swapTable(t, s, "objects", `SELECT 'v1' AS api_version, 'Pod' AS kind, NULL AS ready_count,
				'failing' AS status_verdict, 'Running' AS phase, 'shop' AS namespace, 'p' AS uid, 'p' AS name,
				'CrashLoopBackOff' AS status_label, 1 AS status_first_seen_at, NULL AS status_cluster_at`)
		}},
		"the namespaces":    {"namespaces", func(t *testing.T, s *Store) { dropTable(t, s, "owner_refs") }},
		"the warning count": {"warnings", func(t *testing.T, s *Store) { dropTable(t, s, "events") }},
		"the warnings": {"warnings", func(t *testing.T, s *Store) {
			swapTable(t, s, "events", `SELECT 1 AS last_seen_at, 'Warning' AS type, '' AS involved_namespace`)
		}},
	}
	for name, tt := range breaks {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := overviewStore(t)
			tt.brk(t, s)

			_, err := s.GetOverviewByNamespace(context.Background(), "", overviewNow)

			assert.ErrorContains(t, err, "read overview: "+tt.step+":")
		})
	}
}

func TestAMirrorPodsRowCarriesItsStaticPodsUID(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	put(t, s, podKind,
		withContainerSpecs(t, object(t, podKind, "kube-system", "etcd-node", `"annotations":{"kubernetes.io/config.mirror":"static-uid"}`,
			`"status":`+crashingPod("2026-11-30T09:00:00Z"))),
		overviewPod(t, "shop", "web", crashingPod("2026-11-30T10:00:00Z")),
	)

	pods := overviewOf(t, s, "").ProblemPods
	require.Len(t, pods, 2)
	assert.Equal(t, "static-uid", pods[0].StaticPodUID)
	assert.Empty(t, pods[1].StaticPodUID)
}

func TestTheOverviewCountsEveryNamespaceAndListsTheBusiest(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	for _, ns := range []string{"a", "b", "c", "d", "empty"} {
		put(t, s, namespaceKind, namespaceObject(t, ns))
	}
	put(t, s, podKind,
		overviewPod(t, "c", "1", runningPod), overviewPod(t, "c", "2", runningPod), overviewPod(t, "c", "3", succeededPod),
		overviewPod(t, "b", "1", runningPod), overviewPod(t, "b", "2", runningPod),
		overviewPod(t, "a", "1", runningPod), overviewPod(t, "a", "2", runningPod),
		overviewPod(t, "d", "1", runningPod),
	)
	put(t, s, deploymentKind, object(t, deploymentKind, "a", "web", "", ""))
	put(t, s, statefulSetKind, object(t, statefulSetKind, "b", "db", "", ""))
	put(t, s, daemonSetKind, object(t, daemonSetKind, "c", "agent", "", ""))
	put(t, s, cronJobKind, object(t, cronJobKind, "d", "nightly", "", ""))
	put(t, s, jobKind,
		object(t, jobKind, "d", "once", "", ""),
		// A CronJob's Job, though the cache does not hold the CronJob.
		object(t, jobKind, "d", "hourly-1", `"ownerReferences":[{"uid":"cj","apiVersion":"batch/v1","kind":"CronJob","name":"hourly","controller":true}]`, ""),
		// A Job a kind named CronJob of another group owns is no CronJob's.
		object(t, jobKind, "d", "workflow-1", `"ownerReferences":[{"uid":"wf","apiVersion":"example.io/v1","kind":"CronJob","name":"workflow","controller":true}]`, ""),
	)

	o := overviewOf(t, s, "")
	assert.Equal(t, 5, o.NamespaceCount)
	assert.Equal(t, 6, o.WorkloadCount, "Deployment, StatefulSet, DaemonSet, CronJob and the two Jobs no batch CronJob owns")
	assert.Equal(t, []OverviewNamespace{
		{Name: "c", Workloads: 1, Pods: 3},
		{Name: "a", Workloads: 1, Pods: 2},
		{Name: "b", Workloads: 1, Pods: 2},
	}, o.Namespaces, "a finished pod counts in its namespace")
}

func TestAnEmptyNamespaceIsCountedAndHasARow(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	put(t, s, namespaceKind, namespaceObject(t, "empty"))

	o := overviewOf(t, s, "")
	assert.Equal(t, 1, o.NamespaceCount)
	assert.Equal(t, []OverviewNamespace{{Name: "empty"}}, o.Namespaces)
}

func TestUnderANamespaceTheOverviewCountsThatNamespaceAlone(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	put(t, s, namespaceKind, namespaceObject(t, "shop"), namespaceObject(t, "ops"))
	put(t, s, deploymentKind, object(t, deploymentKind, "shop", "api", "", ""), object(t, deploymentKind, "ops", "web", "", ""))
	put(t, s, podKind, overviewPod(t, "shop", "1", runningPod), overviewPod(t, "ops", "1", crashingPod("2026-11-30T10:00:00Z")))

	o := overviewOf(t, s, "shop")
	assert.Equal(t, 1, o.NamespaceCount)
	assert.Equal(t, 1, o.WorkloadCount)
	assert.Equal(t, []OverviewNamespace{{Name: "shop", Workloads: 1, Pods: 1}}, o.Namespaces)
	assert.Empty(t, o.ProblemPods)

	missing := overviewOf(t, s, "gone")
	assert.Zero(t, missing.NamespaceCount)
	assert.Empty(t, missing.Namespaces)
}

func TestTheOverviewCountsTheWarningsOfTheLastHour(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	put(t, s, eventsKind,
		warningIn(t, "old", "shop", overviewNow.Add(-61*time.Minute)),
		warningIn(t, "never", "shop", time.Time{}),
		warningIn(t, "future", "shop", overviewNow.Add(time.Minute)),
		warningIn(t, "a", "shop", overviewNow.Add(-10*time.Minute)),
		warningIn(t, "b", "shop", overviewNow.Add(-10*time.Minute)),
		warningIn(t, "elsewhere", "ops", overviewNow.Add(-5*time.Minute)),
	)
	put(t, s, eventsKind, jsonBody(t, fmt.Sprintf(`{"apiVersion":"v1","kind":"Event","type":"Normal","reason":"Pulled",
		"metadata":{"uid":"normal","name":"normal","namespace":"shop"},"involvedObject":{"kind":"Pod","namespace":"shop","name":"web"},
		"lastTimestamp":%q}`, overviewNow.Format(time.RFC3339))))

	o := overviewOf(t, s, "")
	assert.Equal(t, 4, o.WarningCount)
	var uids []string
	for _, w := range o.Warnings {
		uids = append(uids, w.UID)
	}
	assert.Equal(t, []string{"future", "elsewhere", "b"}, uids, "newest first, then by uid descending")
	assert.Equal(t, OverviewWarning{
		UID: "future", Reason: "BackOff", InvolvedKind: "Pod", InvolvedNamespace: "shop", InvolvedName: "web",
		LastSeenAt: overviewNow.Add(time.Minute).UnixMilli(),
	}, o.Warnings[0])

	shop := overviewOf(t, s, "shop")
	assert.Equal(t, 3, shop.WarningCount)
	assert.Len(t, shop.Warnings, 3)
}

func TestAWarningLeavesTheOverviewOnceItIsAnHourOld(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	put(t, s, eventsKind, warningIn(t, "w", "shop", overviewNow.Add(-59*time.Minute)))

	assert.Equal(t, 1, overviewOf(t, s, "").WarningCount)
	later, err := s.GetOverviewByNamespace(context.Background(), "", overviewNow.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Zero(t, later.WarningCount)
}

// A kind the catalog has stopped listing reads empty on its own page, so the overview counts
// none of its objects.
func TestTheOverviewLeavesOutAKindTheCatalogDoesNotList(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	put(t, s, namespaceKind, namespaceObject(t, "shop"))
	put(t, s, podKind, overviewPod(t, "shop", "web", notReadyPod))
	put(t, s, deploymentKind, object(t, deploymentKind, "shop", "api", "", ""))
	listed := overviewOf(t, s, "")
	require.Equal(t, 1, listed.Pods.Total)
	require.Len(t, listed.ProblemPods, 1)

	withoutPods := slices.DeleteFunc(slices.Clone(overviewKindRows), func(r KindCatalogRow) bool { return r == podRow })
	require.NoError(t, s.SyncKindCatalog(context.Background(), withoutPods, true, 2))

	for _, namespace := range []string{"", "shop"} {
		o := overviewOf(t, s, namespace)
		assert.Zero(t, o.Pods, namespace)
		assert.Empty(t, o.ProblemPods, namespace)
		assert.Equal(t, []OverviewNamespace{{Name: "shop", Workloads: 1}}, o.Namespaces, namespace)
	}
}

// Every overview statement reads through an index, so its cost is the rows in scope rather
// than the table.
func TestTheOverviewIsServedByIndexes(t *testing.T) {
	t.Parallel()

	s := overviewStore(t)
	tests := []struct {
		name  string
		id    stmtID
		args  []any
		index string
		// inOrder is a read the index hands over already sorted.
		inOrder bool
	}{
		{"nodes", stmtOverviewNodes, nil, "COVERING INDEX objects_kind_ready", false},
		{"pod counts", stmtOverviewPodCounts, nil, "COVERING INDEX objects_kind_verdict", false},
		{"pod counts in a namespace", stmtOverviewPodCountsIn, []any{"shop"}, "COVERING INDEX objects_kind_verdict (api_version=? AND kind=? AND status_verdict=? AND namespace=?)", false},
		{"problem pods", stmtOverviewProblemPods, []any{"", overviewRowLimit}, "objects_kind_verdict", false},
		{"problem pods in a namespace", stmtOverviewProblemPodsIn, []any{"shop", overviewRowLimit}, "objects_kind_verdict (api_version=? AND kind=? AND status_verdict=? AND namespace=?)", false},
		{"namespaces", stmtOverviewNamespaces, nil, "COVERING INDEX objects_kind_namespace_name", false},
		{"one namespace", stmtOverviewNamespacesIn, []any{"shop"}, "objects_kind_namespace_name (api_version=? AND kind=? AND namespace=? AND name=?)", false},
		{"warning count", stmtOverviewWarningCount, []any{0}, "COVERING INDEX events_warning (last_seen_at>?)", false},
		{"warning count in a namespace", stmtOverviewWarningCountIn, []any{0, "shop"}, "COVERING INDEX events_warning_namespace (involved_namespace=? AND last_seen_at>?)", false},
		{"warnings", stmtOverviewWarnings, []any{0, "", overviewRowLimit}, "events_warning (last_seen_at>?)", true},
		{"warnings in a namespace", stmtOverviewWarningsIn, []any{0, "shop", overviewRowLimit}, "events_warning_namespace (involved_namespace=? AND last_seen_at>?)", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			plan := queryPlan(t, s, statements[tt.id].Text, tt.args...)
			assert.Contains(t, plan, tt.index)
			assert.NotContains(t, plan, "SCAN ")
			if tt.inOrder {
				assert.NotContains(t, plan, "TEMP B-TREE")
			}
		})
	}
}

// An owner's group and kind are the dashboard's: a query joins owners for them, so no KubeQuery
// view shows them.
func TestNoViewShowsAnOwnersGroupOrKind(t *testing.T) {
	t.Parallel()

	s := populated(t)
	views := query(t, s, `SELECT name FROM sqlite_temp_master WHERE type = 'view' ORDER BY name`)
	require.NotEmpty(t, views.Rows)
	for _, row := range views.Rows {
		view := row[0].(string)
		columns := query(t, s, `SELECT * FROM `+view+` LIMIT 0`).Columns
		assert.NotContains(t, columns, "owner_kind", view)
		assert.NotContains(t, columns, "owner_api_group", view)
	}
}

// overviewFixtureNamespaces is how many namespaces seedOverviewFixture fills.
const overviewFixtureNamespaces = 50

// seedOverviewFixture fills s as the spec's Speed fixture describes, scaled to pods: 50
// namespaces, a tenth of the pods failing or pending, 0.9 workloads per pod of which a third are
// Jobs, two thirds of those a CronJob's, and five events per pod, a tenth of them Warnings seen
// within the hour. Every namespace holds the same share of each. Written as relist pages, which
// is how a cache fills.
func seedOverviewFixture(b *testing.B, s *Store, pods int) {
	b.Helper()
	ctx := context.Background()
	page := func(k Kind, n int, body func(i int) map[string]any) {
		session, err := s.BeginReplace(k)
		require.NoError(b, err)
		var items []*unstructured.Unstructured
		for i := range n {
			items = append(items, obj(body(i)))
			if len(items) == 500 || i == n-1 {
				require.NoError(b, session.WritePage(ctx, items))
				items = nil
			}
		}
		_, err = session.Commit(ctx, "1")
		require.NoError(b, err)
	}
	const namespaces = overviewFixtureNamespaces
	// The store keys an object by its uid alone, so the kind is in it. Objects fill the
	// namespaces in rounds, and what varies between objects varies by round, so it reaches
	// every namespace.
	round := func(i int) int { return i / namespaces }
	meta := func(kind string, i int, extra map[string]any) map[string]any {
		m := map[string]any{"uid": fmt.Sprintf("%s-uid-%d", kind, i), "name": fmt.Sprintf("%s-%d", kind, i),
			"namespace": fmt.Sprintf("ns-%d", i%namespaces), "resourceVersion": "1",
			"creationTimestamp": "2026-11-30T00:00:00Z"}
		maps.Copy(m, extra)
		return m
	}

	page(namespaceKind, namespaces, func(i int) map[string]any {
		return map[string]any{"apiVersion": "v1", "kind": "Namespace",
			"metadata": map[string]any{"uid": fmt.Sprintf("ns-uid-%d", i), "name": fmt.Sprintf("ns-%d", i), "resourceVersion": "1"}}
	})
	page(podKind, pods, func(i int) map[string]any {
		ready := map[string]any{"type": "Ready", "status": "True", "lastTransitionTime": "2026-11-30T01:00:00Z"}
		status := map[string]any{"phase": "Running", "conditions": []any{ready}}
		switch round(i) % 20 {
		case 0: // failing
			ready["status"] = "False"
			status["containerStatuses"] = []any{map[string]any{"name": "web", "state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}}}
		case 1: // pending
			ready["status"] = "False"
		}
		return map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": meta("pod", i, map[string]any{
			"labels":          map[string]any{"pod-template-hash": "abc"},
			"ownerReferences": []any{map[string]any{"uid": "rs", "kind": "ReplicaSet", "name": "web-abc", "controller": true}},
		}), "status": status}
	})
	workloads := pods * 9 / 10
	jobs := workloads / 3
	page(deploymentKind, workloads-jobs, func(i int) map[string]any {
		return map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": meta("deployment", i, nil)}
	})
	page(jobKind, jobs, func(i int) map[string]any {
		var owners []any
		if round(i)%3 != 0 {
			owners = []any{map[string]any{"uid": "cj", "apiVersion": "batch/v1", "kind": "CronJob", "name": "nightly", "controller": true}}
		}
		return map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": meta("job", i, map[string]any{"ownerReferences": owners})}
	})
	page(eventsKind, pods*5, func(i int) map[string]any {
		kind, seen := "Normal", overviewNow.Add(-2*time.Hour)
		if round(i)%10 == 0 {
			kind, seen = "Warning", overviewNow.Add(-time.Duration(i%3600)*time.Second)
		}
		return map[string]any{"apiVersion": "v1", "kind": "Event", "type": kind, "reason": "BackOff",
			"metadata":       map[string]any{"uid": fmt.Sprintf("ev-%d", i), "name": fmt.Sprintf("ev-%d", i), "namespace": fmt.Sprintf("ns-%d", i%namespaces)},
			"involvedObject": map[string]any{"kind": "Pod", "namespace": fmt.Sprintf("ns-%d", i%namespaces), "name": fmt.Sprintf("pod-%d", i)},
			"lastTimestamp":  seen.Format(time.RFC3339)}
	})
}

// The spec's target: under 50 ms per read at 10,000 pods, every namespace in scope, measured
// without -race. 100,000 pods records its time and has no target.
func BenchmarkGetOverviewByNamespace(b *testing.B) {
	for _, pods := range []int{10_000, 100_000} {
		b.Run(fmt.Sprintf("%d pods", pods), func(b *testing.B) {
			s := overviewStore(b)
			seedOverviewFixture(b, s, pods)
			ctx := context.Background()
			for _, namespace := range []string{"", "ns-7"} {
				b.Run("namespace="+namespace, func(b *testing.B) {
					// A reading that loads no rows would time less than the page costs.
					inScope := 1
					if namespace != "" {
						inScope = overviewFixtureNamespaces
					}
					o, err := s.GetOverviewByNamespace(ctx, namespace, overviewNow)
					require.NoError(b, err)
					require.Equal(b, OverviewPods{Total: pods / inScope, Running: pods * 18 / 20 / inScope,
						Failing: pods / 20 / inScope, Pending: pods / 20 / inScope}, o.Pods)
					require.Equal(b, pods*7/10/inScope, o.WorkloadCount)
					require.Equal(b, pods/2/inScope, o.WarningCount)
					require.Len(b, o.ProblemPods, overviewRowLimit)
					require.Len(b, o.Warnings, overviewRowLimit)
					b.ResetTimer()
					for b.Loop() {
						if _, err := s.GetOverviewByNamespace(ctx, namespace, overviewNow); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

func TestTheOverviewOfAClosedStoreIsAnError(t *testing.T) {
	t.Parallel()

	_, err := closedStore(t).GetOverviewByNamespace(context.Background(), "", overviewNow)
	assert.ErrorIs(t, err, ErrClosed)
}
