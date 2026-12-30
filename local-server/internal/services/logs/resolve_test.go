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

package logs

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// resolveOf is what view resolves to over f.
func resolveOf(t *testing.T, f *fakeService, view Scope) (resolvedScope, error) {
	t.Helper()
	return resolveScope(t.Context(), f, "7", "", view)
}

// statesOf is the state of each of view's sources over f, as the LogsView tool checks
// them.
func statesOf(t *testing.T, f *fakeService, view Scope) []SourceState {
	t.Helper()
	var states []SourceState
	err := f.CachedData().ReadActive(t.Context(), "7", "", maxRows, maxBytes, func(q cluster.CacheReading, _ cluster.ActiveCluster) (err error) {
		states, err = Check(q, view)
		return err
	})
	require.NoError(t, err)
	return states
}

// A deployment's pods come off the mirror through its replica set, one stream per
// container named, with where each runs.
func TestADeploymentsPodsComeOffTheMirror(t *testing.T) {
	t.Parallel()
	got, err := resolveOf(t, sharedMirror(t), webScope)

	require.NoError(t, err)
	assert.Equal(t, "uid-1", got.serverUID)
	assert.Equal(t, cluster.ClusterCacheID(11), got.cacheID)
	assert.Equal(t, []logline.StreamKey{
		{Namespace: "prod", PodName: "web-1", ContainerName: "app"},
		{Namespace: "prod", PodName: "web-2", ContainerName: "app"},
	}, keysOf(got))
	assert.Equal(t, []logline.Place{
		{NodeName: "node-a", Region: "eu", Zone: "eu-1a", OS: "linux", Arch: "amd64"},
		{NodeName: "node-b", Region: "eu", Zone: "eu-1b", OS: "linux", Arch: "arm64"},
	}, placesOf(got))
}

// A workload is walked down through controller references alone: a pod that only
// names it as an owner, without controlling, is not one of its pods.
func TestAWorkloadIsWalkedDownItsControllers(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	notController := webReplicaSet()
	notController["controller"] = false
	f.store.Apply(t, pod("adopted", "uid-adopted", "node-a", notController, container{name: "app"}))

	got, err := resolveOf(t, f, webScope)

	require.NoError(t, err)
	assert.Len(t, keysOf(got), 2)
}

// A resolved scope carries each source's UID: a source with pods carries its own as
// one with none does, and a source the mirror lacks, none.
func TestAResolvedScopeCarriesEachSourcesUID(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Apply(t, workload("apps/v1", "Deployment", "idle", "dep-idle", nil))
	scope := Scope{Sources: []ScopeSource{
		webScope.Sources[0],
		{Namespace: "prod", Kind: SourceDeployment, Name: "idle"},
		{Namespace: "prod", Kind: SourceDeployment, Name: "missing"},
		{Namespace: "prod", Kind: SourcePod, Name: "web-1"},
	}}

	got, err := resolveOf(t, f, scope)

	require.NoError(t, err)
	assert.Equal(t, []string{"dep-web", "dep-idle", "", "uid-web-1"}, got.sourceUIDs)
	assert.Equal(t, []SourceState{Reading, Idle, Missing, Reading}, statesOf(t, f, scope))
}

// A source bound to a UID reads its object alone: under another UID, a pod or a
// workload of its name reads as missing, and a workload's pods are not walked.
func TestASourceBoundToAUIDReadsItsObjectAlone(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	bound := func(src ScopeSource, uid string) ScopeSource {
		src.UID = uid
		return src
	}
	web1 := ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "web-1", Containers: []string{"app"}}
	scope := Scope{Sources: []ScopeSource{
		bound(webScope.Sources[0], "dep-web"),
		bound(webScope.Sources[0], "dep-web-before"),
		bound(web1, "uid-web-1"),
		bound(web1, "uid-web-1-before"),
	}}

	got, err := resolveOf(t, f, scope)

	require.NoError(t, err)
	assert.Equal(t, []string{"dep-web", "", "uid-web-1", ""}, got.sourceUIDs)
	assert.Equal(t, []SourceState{Reading, Missing, Reading, Missing}, statesOf(t, f, scope))
	assert.Equal(t, []logline.StreamKey{
		{Namespace: "prod", PodName: "web-1", ContainerName: "app"},
		{Namespace: "prod", PodName: "web-2", ContainerName: "app"},
	}, keysOf(got))
}

// AllContainers reads every container, and previous goes through.
func TestAllContainersReadsEveryContainer(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Apply(t, pod("web-1", "uid-web-1", "node-a", nil, container{name: "app", restarted: true}, container{name: "istio-proxy", restarted: true}))

	got, err := resolveOf(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "web-1", AllContainers: true, Previous: true}}})

	require.NoError(t, err)
	assert.Equal(t, []logline.StreamKey{
		{Namespace: "prod", PodName: "web-1", ContainerName: "app", Previous: true},
		{Namespace: "prod", PodName: "web-1", ContainerName: "istio-proxy", Previous: true},
	}, keysOf(got))
}

// With no container named, each pod reads its own default, as kubectl logs picks
// it: the one its annotation names when that is one of its containers, else its
// first container, never an init container.
func TestEachPodReadsItsOwnDefault(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	annotated := pod("web-2", "uid-web-2", "node-b", webReplicaSet(), container{name: "app"}, container{name: "istio-proxy"})
	annotated["metadata"].(map[string]any)["annotations"] = map[string]any{DefaultContainerAnnotation: "istio-proxy"}
	f.store.Apply(t, annotated)
	stale := pod("web-3", "uid-web-3", "node-b", webReplicaSet(), container{name: "app"})
	stale["metadata"].(map[string]any)["annotations"] = map[string]any{DefaultContainerAnnotation: "gone"}
	f.store.Apply(t, withInit(stale, "migrate"))

	got, err := resolveOf(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web"}}})

	require.NoError(t, err)
	assert.Equal(t, []logline.StreamKey{
		{Namespace: "prod", PodName: "web-1", ContainerName: "app"},
		{Namespace: "prod", PodName: "web-2", ContainerName: "istio-proxy"},
		{Namespace: "prod", PodName: "web-3", ContainerName: "app"},
	}, keysOf(got))
}

// Init containers come before the others, as they run and as kubectl lists them.
func TestInitContainersComeFirst(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Apply(t, withInit(pod("web-1", "uid-web-1", "node-a", nil, container{name: "app"}), "migrate"))

	got, err := resolveOf(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "web-1", AllContainers: true}}})

	require.NoError(t, err)
	assert.Equal(t, []logline.StreamKey{
		{Namespace: "prod", PodName: "web-1", ContainerName: "migrate"},
		{Namespace: "prod", PodName: "web-1", ContainerName: "app"},
	}, keysOf(got))
}

// CountPods counts the pods the view reads: those a workload controls, and among
// them those with a container named that restarted.
func TestCountPodsCountsTheViewsPods(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Apply(t, pod("web-2", "uid-web-2", "node-b", webReplicaSet(), container{name: "app", restarted: true}, container{name: "istio-proxy", restarted: true}))
	notController := webReplicaSet()
	notController["controller"] = false
	f.store.Apply(t, pod("adopted", "uid-adopted", "node-a", notController, container{name: "app", restarted: true}))

	count := func(src ScopeSource) PodCount {
		t.Helper()
		var c PodCount
		require.NoError(t, f.CachedData().ReadActive(t.Context(), "7", "", maxRows, maxBytes, func(q cluster.CacheReading, _ cluster.ActiveCluster) error {
			var err error
			c, err = CountPods(q, src)
			return err
		}))
		return c
	}

	assert.Equal(t, PodCount{Pods: 2, Previous: 1}, count(webScope.Sources[0]))
	assert.Equal(t, PodCount{Pods: 2, Previous: 1}, count(ScopeSource{Namespace: "prod", Kind: SourceDeployment, Name: "web"}))
	assert.Equal(t, PodCount{Pods: 2}, count(ScopeSource{Namespace: "prod", Kind: SourceDeployment, Name: "web", Containers: []string{"db"}}))
}

// A filter on a node's label leaves a pod out before any stream opens.
func TestALabelFilterLeavesAPodOut(t *testing.T) {
	t.Parallel()
	for _, f := range []ScopeFilter{
		{Field: FilterZone, Values: []string{"eu-1b"}},
		{Field: FilterArch, Values: []string{"arm64"}},
		{Field: FilterRegion, Values: []string{"eu"}},
		{Field: FilterOS, Values: []string{"linux"}},
	} {
		got, err := resolveOf(t, sharedMirror(t), Scope{Sources: webScope.Sources, Filters: []ScopeFilter{f}})

		require.NoError(t, err, f.Field)
		switch f.Field {
		case FilterZone, FilterArch:
			require.Len(t, keysOf(got), 1, f.Field)
			assert.Equal(t, "web-2", keysOf(got)[0].PodName)
		default:
			assert.Len(t, keysOf(got), 2, f.Field)
		}
	}
}

// A stream filter keeps the containers it names, of the pods it names, and joins
// the other filters with AND; its values join with OR.
func TestAStreamFilterKeepsTheContainersItNames(t *testing.T) {
	t.Parallel()
	all := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", AllContainers: true}}}
	streams := ScopeFilter{Field: FilterStream, Values: []string{"prod/web-1/istio-proxy", "prod/web-2/app", "other/web-1/app"}}
	names := func(got resolvedScope) []string {
		var out []string
		for _, k := range keysOf(got) {
			out = append(out, k.PodName+"/"+k.ContainerName)
		}
		return out
	}

	view := all
	view.Filters = []ScopeFilter{streams}
	got, err := resolveOf(t, webMirror(t), view)
	require.NoError(t, err)
	assert.Equal(t, []string{"web-1/istio-proxy", "web-2/app"}, names(got))

	view.Filters = []ScopeFilter{streams, {Field: FilterZone, Values: []string{"eu-1a"}}}
	got, err = resolveOf(t, webMirror(t), view)
	require.NoError(t, err)
	assert.Equal(t, []string{"web-1/istio-proxy"}, names(got))
}

// A stream filter reads no node, so a mirror without nodes does not refuse it.
func TestAStreamFilterNeedsNoNodes(t *testing.T) {
	t.Parallel()
	got, err := resolveOf(t, newMirror(t, webObjects()...), Scope{
		Sources: webScope.Sources,
		Filters: []ScopeFilter{{Field: FilterStream, Values: []string{"prod/web-9/app"}}},
	})
	require.NoError(t, err)
	assert.Empty(t, keysOf(got))
	assert.NoError(t, got.noNodes)
}

// A stream value that is not three non-empty names is refused.
func TestABadStreamValueIsRefused(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"prod/web-1", "prod/web-1/app/x", "prod//app", "", "/web-1/app"} {
		_, err := resolveOf(t, webMirror(t), Scope{Sources: webScope.Sources, Filters: []ScopeFilter{{Field: FilterStream, Values: []string{v}}}})
		assert.EqualError(t, err, fmt.Sprintf("Kubetail cannot filter by the stream %q: a stream is namespace/pod/container", v), v)
	}
}

// A Node filter reads the pod's node and needs no Node object.
func TestANodeFilterNeedsNoNodeObject(t *testing.T) {
	t.Parallel()
	got, err := resolveOf(t, newMirror(t, webObjects()...), Scope{
		Sources: webScope.Sources,
		Filters: []ScopeFilter{{Field: FilterNode, Values: []string{"node-a"}}},
	})

	require.NoError(t, err)
	require.Len(t, keysOf(got), 1)
	assert.Equal(t, "web-1", keysOf(got)[0].PodName)
}

// A label filter on a mirror with no nodes is refused, naming every label, by a
// page or a tail once the file holds nothing the filter keeps.
func TestALabelFilterWithNoNodesIsRefused(t *testing.T) {
	t.Parallel()
	f := newMirror(t, webObjects()...)
	view := Scope{
		Sources: webScope.Sources,
		Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a"}}, {Field: FilterArch, Values: []string{"arm64"}}},
	}
	const refused = "Kubetail cannot read this cluster's nodes, so it cannot filter by zone or arch"

	for _, follow := range []bool{false, true} {
		got, err := resolveWith(t.Context(), f, "7", "", view, follow, nil)
		require.NoError(t, err, "the caller refuses")
		assert.EqualError(t, got.noNodes, refused)
		assert.Equal(t, []string{"dep-web"}, got.sourceUIDs, "a running tail judges by it whether the workload is gone")
	}
}

// A pod whose node the mirror does not hold, while it holds others, is left out
// by a label filter, and the view reads no node.
func TestAPodOnAnUnknownNodeIsLeftOut(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	view := Scope{
		Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "job-1"}},
		Filters: []ScopeFilter{{Field: FilterOS, Values: []string{"linux"}}},
	}
	got, err := resolveOf(t, f, view)

	require.NoError(t, err)
	assert.Empty(t, keysOf(got))
	assert.Equal(t, []SourceState{Idle}, statesOf(t, f, view))
	for _, s := range f.statements {
		assert.NotContains(t, s, "n.name IN")
	}
}

// A previous instance is read only of a container that restarted.
func TestAPreviousInstanceIsReadOnlyWhereItRestarted(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Apply(t, pod("web-2", "uid-web-2", "node-b", webReplicaSet(), container{name: "app", restarted: true}, container{name: "istio-proxy"}))

	got, err := resolveOf(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", Containers: []string{"app"}, Previous: true}}})

	require.NoError(t, err)
	assert.Equal(t, []logline.StreamKey{{Namespace: "prod", PodName: "web-2", ContainerName: "app", Previous: true}}, keysOf(got))
}

// A source reads each container's previous and current instances, the previous first;
// one with previous, the previous alone.
func TestASourceReadsThePreviousAndCurrentInstances(t *testing.T) {
	t.Parallel()
	odd := web1At(2)
	appStatus(odd)["lastState"] = map[string]any{"terminated": map[string]any{"containerID": "containerd://a\tb"}}
	id := func(n int) string { return containerID("uid-web-1", "app", n) }
	for name, c := range map[string]struct {
		body            map[string]any
		plain, previous []string
	}{
		"never restarted":         {body: web1At(0), plain: []string{id(0)}},
		"restarted":               {body: web1At(2), plain: []string{id(1), id(2)}, previous: []string{id(1)}},
		"waiting to restart":      {body: waiting(web1At(2)), plain: []string{id(1)}, previous: []string{id(1)}},
		"an id no cursor carries": {body: odd, plain: []string{id(2)}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newMirror(t, c.body)
			for previous, want := range map[bool][]string{false: c.plain, true: c.previous} {
				got, err := resolveOf(t, f, podSource("web-1", previous, "app"))

				require.NoError(t, err)
				var ids []string
				for _, st := range got.streams {
					ids = append(ids, st.gen.instance)
				}
				assert.Equal(t, want, ids, "previous %v", previous)
			}
		})
	}
}

// MaxStreams counts containers, so a restarted one's two instances count once.
func TestARestartedContainerCountsOnceTowardTheMostStreams(t *testing.T) {
	t.Parallel()
	f := newMirror(t, workload("apps/v1", "ReplicaSet", "crash", "rs-crash", nil))
	add := func(i int) {
		name := "crash-" + strconv.Itoa(i)
		f.store.Apply(t, pod(name, "uid-"+name, "node-a", controller("apps/v1", "ReplicaSet", "crash", "rs-crash"), container{name: "app", restarted: true}))
	}
	for i := range MaxStreams {
		add(i)
	}
	scope := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceReplicaSet, Name: "crash"}}}

	got, err := resolveOf(t, f, scope)
	require.NoError(t, err)
	assert.Equal(t, 2*MaxStreams, len(got.streams))

	add(MaxStreams)
	_, err = resolveOf(t, f, scope)
	assert.ErrorIs(t, err, ErrTooMany)
}

// Each stream carries the runtime id of the instance it reads, and a container
// whose id a cursor could not carry is not read: the cluster wrote the id, and a
// page must never hand out a cursor it would refusal.New.
func TestAStreamCarriesItsInstancesID(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	body := pod("odd", "uid-odd", "node-a", nil, container{name: "app"}, container{name: "tabbed"}, container{name: "long"})
	statuses := body["status"].(map[string]any)["containerStatuses"].([]any)
	statuses[1].(map[string]any)["containerID"] = "containerd://a\tb"
	statuses[2].(map[string]any)["containerID"] = "containerd://" + strings.Repeat("a", 244)
	f.store.Apply(t, body)

	got, err := resolveOf(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "odd", AllContainers: true}}})

	require.NoError(t, err)
	assert.Equal(t, []logline.StreamKey{{Namespace: "prod", PodName: "odd", ContainerName: "app"}}, keysOf(got))
	assert.Equal(t, containerID("uid-odd", "app", 0), got.streams[0].gen.instance)
}

// Each stream carries the pod's UID, and when the instance read started and finished.
// The current instance's log also carries when the one before it finished.
func TestResolveCarriesEachStreamsTimes(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	body := pod("api", "uid-api", "node-a", nil, container{name: "app", restarted: true}, container{name: "sidecar"})
	app := appStatus(body)
	app["state"] = map[string]any{"running": map[string]any{"startedAt": "2026-10-08T10:05:00Z"}}
	app["lastState"].(map[string]any)["terminated"].(map[string]any)["startedAt"] = "2026-10-08T10:00:00Z"
	app["lastState"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = "2026-10-08T10:04:59Z"
	f.store.Apply(t, body)
	source := ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "api", AllContainers: true}
	previous := source
	previous.Previous = true

	got, err := resolveOf(t, f, Scope{Sources: []ScopeSource{source, previous}})

	require.NoError(t, err)
	require.Len(t, got.streams, 3)
	last, current := got.streams[0], got.streams[1]
	assert.Equal(t, "uid-api", current.gen.uid)
	assert.Equal(t, at(5*time.Minute).UnixNano(), current.startedAt)
	assert.Zero(t, current.finishedAt)
	assert.Equal(t, containerID("uid-api", "app", 1), current.gen.instance)
	assert.Equal(t, containerID("uid-api", "app", 0), last.gen.instance)
	assert.Equal(t, at(0).UnixNano(), last.startedAt)
	assert.Equal(t, at(5*time.Minute-time.Second).UnixNano(), last.finishedAt)
	assert.Equal(t, at(5*time.Minute-time.Second).UnixNano(), current.log().PreviousFinishedAt)
	assert.Zero(t, last.log().PreviousFinishedAt)
}

// A container waiting to start has no log, so its source is idle until it does;
// one restarting after a crash still has its last instance's, which kubectl logs
// serves meanwhile.
func TestAContainerWaitingToStartIsNotRead(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Apply(t, waiting(pod("creating", "uid-creating", "node-a", nil, container{name: "app"})))
	f.store.Apply(t, waiting(pod("crashing", "uid-crashing", "node-a", nil, container{name: "app", restarted: true})))

	view := Scope{Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourcePod, Name: "creating"},
		{Namespace: "prod", Kind: SourcePod, Name: "crashing"},
	}}
	got, err := resolveOf(t, f, view)

	require.NoError(t, err)
	assert.Equal(t, []SourceState{Idle, Reading}, statesOf(t, f, view))
	assert.Equal(t, []logline.StreamKey{{Namespace: "prod", PodName: "crashing", ContainerName: "app"}}, keysOf(got))
}

// A container named twice across sources is read once, and its instance names each
// source that leads to it.
func TestAContainerIsReadOnce(t *testing.T) {
	t.Parallel()
	got, err := resolveOf(t, sharedMirror(t), Scope{Sources: []ScopeSource{
		webScope.Sources[0],
		{Namespace: "prod", Kind: SourcePod, Name: "web-1", Containers: []string{"app"}},
	}})

	require.NoError(t, err)
	assert.Len(t, keysOf(got), 2)
	sources := map[string][]int{}
	for _, st := range got.streams {
		sources[st.key.PodName] = st.sources
	}
	assert.Equal(t, map[string][]int{"web-1": {0, 1}, "web-2": {0}}, sources)
}

// A view follows each source as its object and pods come and go, so none is
// refused for reading nothing now: each says whether its object is missing or
// it has nothing to read yet.
func TestEachSourceSaysWhatItHoldsNow(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Mirror(t, "apps/v1", "StatefulSet")
	f.store.Apply(t, workload("apps/v1", "Deployment", "idle", "dep-idle", nil))
	f.store.Apply(t, pod("bare", "uid-bare", "", nil))
	sources := []struct {
		src  ScopeSource
		want SourceState
	}{
		{ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "web-1"}, Reading},
		{ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "nope"}, Missing},
		{ScopeSource{Namespace: "prod", Kind: SourceStatefulSet, Name: "web"}, Missing},
		{ScopeSource{Namespace: "prod", Kind: SourceDeployment, Name: "idle"}, Idle},
		{ScopeSource{Namespace: "prod", Kind: SourceDeployment, Name: "web", Containers: []string{"api"}}, Idle},
		{ScopeSource{Namespace: "prod", Kind: SourceDeployment, Name: "web", Previous: true}, Idle},
		{ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "bare"}, Idle},
		{ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "web-1", Previous: true}, Idle},
		{ScopeSource{Namespace: "prod", Kind: SourceDeployment, Name: "idle", UID: "dep-web"}, Missing},
	}
	var view Scope
	var want []SourceState
	for _, s := range sources {
		view.Sources = append(view.Sources, s.src)
		want = append(want, s.want)
	}

	got, err := resolveOf(t, f, view)

	require.NoError(t, err)
	assert.Equal(t, want, statesOf(t, f, view))
	assert.Equal(t, []logline.StreamKey{{Namespace: "prod", PodName: "web-1", ContainerName: "app"}}, keysOf(got))
}

// A source bound to a UID reads nothing under another object's name once that object
// is deleted too: the mirror keeps what the UID named. The object's own source reads
// the pods it left.
func TestABoundSourceNamingAnotherDeletedObjectIsMissing(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Apply(t, workload("apps/v1", "Deployment", "idle", "dep-idle", nil))
	f.store.Delete(t, webObjects()[0])
	web1 := []logline.StreamKey{{Namespace: "prod", PodName: "web-1", ContainerName: "app"}, {Namespace: "prod", PodName: "web-2", ContainerName: "app"}}

	view := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "idle", UID: "dep-web"}}}
	other, err := resolveOf(t, f, view)
	require.NoError(t, err)
	assert.Equal(t, []SourceState{Missing}, statesOf(t, f, view))
	assert.Empty(t, other.streams)

	own, err := resolveOf(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: "web", UID: "dep-web"}}})
	require.NoError(t, err)
	assert.Equal(t, web1, keysOf(own))

	// Once the mirror trims the deleted object, nothing ties the UID to a name, and
	// neither source reads the pods its ReplicaSet still links to it.
	trimDeleted(t, f, "dep-web")
	for _, name := range []string{"idle", "web"} {
		got, err := resolveOf(t, f, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceDeployment, Name: name, UID: "dep-web"}}})
		require.NoError(t, err)
		assert.Empty(t, got.streams, name)
	}
}

// A container whose runtime id a line cursor could not carry is left out, so a
// pod with no other reads as idle.
func TestAContainerWithAnUnreadableIDIsLeftOut(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	odd := pod("odd", "uid-odd", "node-a", nil, container{name: "app"})
	odd["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)["containerID"] = "containerd://odd\x01"
	f.store.Apply(t, odd)

	view := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "odd"}}}
	got, err := resolveOf(t, f, view)

	require.NoError(t, err)
	assert.Empty(t, keysOf(got))
	assert.Equal(t, []SourceState{Idle}, statesOf(t, f, view))
}

// A kind the cache does not mirror is refused, since no object of it could ever
// appear to follow, and so is a cache that mirrors no pods.
func TestAnUnmirroredKindIsRefused(t *testing.T) {
	t.Parallel()
	_, err := resolveOf(t, sharedMirror(t), Scope{Sources: []ScopeSource{webScope.Sources[0], {Namespace: "prod", Kind: SourceJob, Name: "nightly"}}})
	assert.EqualError(t, err, "Kubetail's cache of this cluster holds no jobs, so it cannot follow jobs/nightly in prod")
	var unmirrored refusal.Unmirrored
	require.ErrorAs(t, err, &unmirrored)
	assert.Equal(t, 1, unmirrored.Source)

	_, err = resolveOf(t, newMirror(t, workload("apps/v1", "Deployment", "web", "dep-web", nil)), webScope)
	require.ErrorAs(t, err, &unmirrored)
	assert.Equal(t, -1, unmirrored.Source)
}

// A kind Kubetail does not know is refused, never read as matching nothing.
func TestAnUnknownKindIsRefused(t *testing.T) {
	t.Parallel()
	_, err := resolveOf(t, sharedMirror(t), Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: "cronjobs", Name: "web"}}})
	assert.EqualError(t, err, `Kubetail cannot read the logs of a "cronjobs"`)
}

// A filter field Kubetail does not know is refused, never read as matching nothing.
func TestAnUnknownFilterFieldIsRefused(t *testing.T) {
	t.Parallel()
	_, err := resolveOf(t, sharedMirror(t), Scope{Sources: webScope.Sources, Filters: []ScopeFilter{{Field: "rack", Values: []string{"a"}}}})
	assert.EqualError(t, err, `Kubetail cannot filter by "rack"`)
}

// A cluster with no cache, or a cache still syncing, is refused as the tool
// refuses it, and so is a cluster gone or moved under the read, or a cache gone
// under one of its statements.
func TestACacheNotReadyIsRefused(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(f *fakeService){
		"no cache":       func(f *fakeService) { f.active.Cache = nil },
		"no health":      func(f *fakeService) { f.noHealth = true },
		"record gone":    func(f *fakeService) { f.readActiveErr = cluster.ErrNotFound },
		"identity moved": func(f *fakeService) { f.readActiveErr = cluster.ErrIdentityMoved },
		"no cache file":  func(f *fakeService) { f.noQuery = true },
	} {
		t.Run(name, func(t *testing.T) {
			f := sharedMirror(t)
			set(f)
			_, err := resolveOf(t, f, webScope)
			assert.ErrorIs(t, err, ErrNoCache)
		})
	}

	f := sharedMirror(t)
	f.health = cluster.ClusterCacheHealth{Reason: "Connecting"}
	_, err := resolveOf(t, f, Scope{})
	assert.ErrorIs(t, err, ErrSyncing)
}

// A read of the cluster that fails is the failure, whichever statement it fails on.
func TestAFailedReadIsTheFailure(t *testing.T) {
	t.Parallel()
	// starting opens with a previous instance, which never starts, so the check
	// asks of the source after it.
	starting := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "web-2", Previous: true}, webScope.Sources[0]}}
	nowhere := webScope
	nowhere.Filters = []ScopeFilter{{Field: FilterZone, Values: []string{"nowhere"}}}
	// bound names a pod by a UID the mirror lacks, whose deletion the check asks of.
	bound := podSource("web-9", false, "app")
	bound.Sources[0].UID = "uid-web-9"
	for name, c := range map[string]struct {
		set    func(f *fakeService)
		view   Scope
		follow bool
		pods   []string
	}{
		"reading":         {set: func(f *fakeService) { f.readActiveErr = errors.New("db closed") }, view: webScope},
		"health":          {set: func(f *fakeService) { f.healthErr = errors.New("db closed") }, view: webScope},
		"every query":     {set: func(f *fakeService) { f.queryErr = errors.New("db closed") }, view: webScope},
		"the node query":  {set: func(f *fakeService) { f.queryErr, f.queryErrOn = errors.New("db closed"), "kind = 'Node'" }, view: webScope},
		"the kinds query": {set: func(f *fakeService) { f.queryErr, f.queryErrOn = errors.New("db closed"), "FROM kinds" }, view: webScope},
		"the source's kind": {set: func(f *fakeService) {
			f.queryErr, f.queryErrOn = errors.New("db closed"), "FROM kinds WHERE api_version = 'apps/v1'"
		}, view: webScope},
		"the nodes listed": {set: func(f *fakeService) {
			f.queryErr, f.queryErrOn = errors.New("db closed"), "n.kind = 'Node' LIMIT 1"
		}, view: nowhere},
		"the starting query": {set: func(f *fakeService) {
			f.queryErr, f.queryErrOn = errors.New("db closed"), "coalesce(c.last_container_id, '') = '' LIMIT 1"
		}, view: starting, follow: true},
		"a source's deletion": {set: func(f *fakeService) {
			f.queryErr, f.queryErrOn = errors.New("db closed"), "FROM deleted_objects d WHERE d.uid"
		}, view: bound, follow: true},
		"the pods' deletions": {set: func(f *fakeService) {
			f.queryErr, f.queryErrOn = errors.New("db closed"), "json_group_array"
		}, view: webScope, follow: true, pods: []string{"uid-web-1"}},
		"the finished query": {set: func(f *fakeService) {
			f.queryErr, f.queryErrOn = errors.New("db closed"), "IN ('Succeeded', 'Failed')"
		}, view: web1Scope, follow: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := sharedMirror(t)
			c.set(f)
			_, err := resolveWith(t.Context(), f, "7", "", c.view, c.follow, c.pods)
			assert.EqualError(t, err, "db closed")
		})
	}
}

// CountPods refuses a kind it cannot read, and fails with the mirror.
func TestCountPodsFailsWithItsRead(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	count := func(src ScopeSource) error {
		return f.CachedData().ReadActive(t.Context(), "7", "", maxRows, maxBytes, func(q cluster.CacheReading, _ cluster.ActiveCluster) error {
			_, err := CountPods(q, src)
			return err
		})
	}

	assert.EqualError(t, count(ScopeSource{Namespace: "prod", Kind: "Gadget", Name: "web"}), `Kubetail cannot read the logs of a "Gadget"`)
	f.queryErr = errors.New("db closed")
	assert.EqualError(t, count(webScope.Sources[0]), "db closed")
}

// An answer the mirror cut short is refused rather than read as every row: the
// nodes, or a source's pods.
func TestACutAnswerIsRefused(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]string{"nodes": "kind = 'Node'", "pods": "kind = 'Pod'"} {
		t.Run(name, func(t *testing.T) {
			f := sharedMirror(t)
			f.moreOn = on
			_, err := resolveOf(t, f, webScope)
			assert.EqualError(t, err, "the cluster's cache answered more than Kubetail reads at once")
		})
	}
}

// A view's containers and filters narrow the pods statement itself, so the row cap
// counts only what the view reads, and the nodes statement reads only the nodes
// its streams run on.
func TestTheFiltersNarrowTheStatement(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	got, err := resolveOf(t, f, Scope{
		Sources: webScope.Sources,
		Filters: []ScopeFilter{
			{Field: FilterNode, Values: []string{"node-a"}},
			{Field: FilterZone, Values: []string{"eu-1a", "eu-1b"}},
		},
	})
	require.NoError(t, err)
	require.Len(t, keysOf(got), 1)

	n := len(f.statements)
	pods := f.statements[n-2]
	assert.Contains(t, pods, "c.name IN ('app')")
	assert.Contains(t, pods, "p.node_name IN ('node-a')")
	assert.Contains(t, pods, "l.key = 'topology.kubernetes.io/zone' AND l.value IN ('eu-1a', 'eu-1b')")
	assert.Contains(t, f.statements[n-1], "n.name IN ('node-a')")
}

// A view of more containers than Kubetail reads at once is refused, reading no more
// than one past the limit and no node; one at the limit is not.
func TestAViewOfTooManyContainersIsRefused(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	addPods(t, f, MaxStreams-1)
	_, err := resolveOf(t, f, webScope)
	require.EqualError(t, err, "this view reads more than 100 containers, the most Kubetail reads at once; filter it by node, or narrow it to fewer sources, containers or pods")
	pods := f.statements[len(f.statements)-1]
	assert.True(t, strings.HasSuffix(pods, "LIMIT 101"), pods)

	f = webMirror(t)
	addPods(t, f, MaxStreams-2)
	got, err := resolveOf(t, f, webScope)
	require.NoError(t, err)
	assert.Len(t, got.streams, MaxStreams)
}

// Too many containers across sources are refused too.
func TestTooManyAcrossSourcesIsRefused(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	addPods(t, f, MaxStreams-2)
	_, err := resolveOf(t, f, Scope{Sources: []ScopeSource{webScope.Sources[0], {Namespace: "prod", Kind: SourcePod, Name: "job-1"}}})
	assert.ErrorIs(t, err, ErrTooMany)
}

// A resolve decompresses a pod's body once a statement, however many containers
// the pod has: a tail's resolve of a Pod source reads the pod in three statements.
func TestAResolveReadsEachPodsBodyOnceAStatement(t *testing.T) {
	t.Parallel()
	containers := make([]container, MaxStreams)
	for i := range containers {
		containers[i] = container{name: "c" + strconv.Itoa(i)}
	}
	f := newMirror(t, append([]map[string]any{pod("big", "uid-big", "node-a", nil, containers...)}, webNodes()...)...)
	all := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "big", AllContainers: true}}}

	for _, view := range []Scope{podSource("big", false), all} {
		before := f.store.BodyCalls()
		got, err := resolveWith(t.Context(), f, "7", "", view, true, nil)
		require.NoError(t, err)
		require.NotEmpty(t, got.streams)
		assert.LessOrEqual(t, f.store.BodyCalls()-before, int64(3))
	}
}

// A container status the mirror serves that is not one Kubetail can read dates the
// instance at nothing, so a stream of it has no start and no end.
func TestAnUnreadableStatusDatesNothing(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"", "not json", `{"state":{"running":{"startedAt":7}}}`} {
		started, finished := instanceTimes(status, false)
		assert.Zero(t, started, status)
		assert.Zero(t, finished, status)
	}
}

// A resolve fails with whichever of its reads of the mirror fails, rather than
// reading a refused answer as a kind not mirrored, an object missing or a pod gone.
func TestAResolveFailsWithEachOfItsReads(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]string{
		"kinds":        "FROM kinds",
		"object":       "SELECT uid FROM objects WHERE api_version",
		"first starts": "JOIN containers c ON c.pod_uid = p.uid",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := sharedMirror(t)
			f.queryErr, f.queryErrOn = errors.New("db closed"), on
			view := Scope{Sources: []ScopeSource{webScope.Sources[0], {Namespace: "prod", Kind: SourcePod, Name: "nope"}}}
			_, err := resolveWith(t.Context(), f, "7", "", view, true, nil)
			assert.EqualError(t, err, "db closed")
		})
	}
}

// refusal.New builds a refusal of its code and words.
func TestRefuseBuildsACodedRefusal(t *testing.T) {
	t.Parallel()
	r := refusal.New(refusal.CodeBadPage, "a page holds at most 500 lines")

	assert.Equal(t, refusal.CodeBadPage, r.Code)
	assert.EqualError(t, r, "a page holds at most 500 lines")
}

// Every refusal the package makes names its code.
func TestEveryRefusalCarriesItsCode(t *testing.T) {
	t.Parallel()
	_, badGrep := logline.CompileGrep("(")
	_, longGrep := logline.CompileGrep(string(make([]byte, logline.MaxGrep+1)))
	_, badKind := kindOf(ScopeSource{Kind: "secret"})
	unauthorized := kubelet.FatalError(&kubelet.StatusError{Code: http.StatusUnauthorized})
	for code, refusals := range map[refusal.Code][]error{
		refusal.CodeNoCache:      {ErrNoCache},
		refusal.CodeSyncing:      {ErrSyncing},
		refusal.CodeTooMany:      {ErrTooMany, errCut},
		refusal.CodeRevoked:      {kubelet.ErrRevoked},
		refusal.CodeBadGrep:      {badGrep, longGrep},
		refusal.CodeBadScope:     {checkFilters([]ScopeFilter{{Field: "color"}}), badKind},
		refusal.CodeUnauthorized: {unauthorized},
		refusal.CodeTooLoud:      {kubelet.LoudAt(time.Time{}).Refusal},
	} {
		for _, err := range refusals {
			r, ok := refusal.As(err)
			if assert.True(t, ok, "%s: %v", code, err) {
				assert.Equal(t, code, r.Code, err.Error())
			}
		}
	}
}

// A resolve of a deployment's view over a real store, as every page and tail
// reconcile runs one.
func BenchmarkResolve(b *testing.B) {
	f := sharedMirror(b)
	for b.Loop() {
		if _, err := resolveScope(b.Context(), f, "7", "", webScope); err != nil {
			b.Fatal(err)
		}
	}
}

// bothSources is the current and the previous log of pod's app container, the
// previous source first with previousFirst.
func bothSources(pod string, previousFirst bool) Scope {
	current := ScopeSource{Namespace: "prod", Kind: SourcePod, Name: pod, Containers: []string{"app"}}
	previous := current
	previous.Previous = true
	if previousFirst {
		return Scope{Sources: []ScopeSource{previous, current}}
	}
	return Scope{Sources: []ScopeSource{current, previous}}
}

// Every stream carries its container's two ids as the mirror holds them, whichever
// it reads: none running while the container waits.
func TestAStreamCarriesItsContainersIDs(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	f.store.Apply(t, restartedWeb1())
	f.store.Apply(t, waiting(pod("crash", "uid-crash", "node-a", nil, container{name: "app", restarted: true})))
	workload := webScope.Sources[0]
	workload.Previous = true
	for name, c := range map[string]struct {
		scope         Scope
		current, last string
	}{
		"current source":           {web1Scope, containerID("uid-web-1", "app", 1), containerID("uid-web-1", "app", 0)},
		"previous workload source": {Scope{Sources: []ScopeSource{workload}}, containerID("uid-web-1", "app", 1), containerID("uid-web-1", "app", 0)},
		"waiting container":        {Scope{Sources: bothSources("crash", false).Sources[:1]}, "", containerID("uid-crash", "app", 0)},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := resolveOf(t, f, c.scope)

			require.NoError(t, err)
			require.NotEmpty(t, got.streams)
			for _, st := range got.streams {
				assert.Equal(t, c.current, st.current)
				assert.Equal(t, c.last, st.last)
			}
		})
	}
}

// A waiting container's current and previous logs are one instance, handed out once
// and served by a plain request: each source keeps its state, whichever comes first.
func TestAnInstanceTwoSourcesLeadToIsHandedOutOnce(t *testing.T) {
	t.Parallel()
	f := newMirror(t, waiting(pod("crash", "uid-crash", "node-a", nil, container{name: "app", restarted: true})))
	for _, previousFirst := range []bool{false, true} {
		got, err := resolveOf(t, f, bothSources("crash", previousFirst))

		require.NoError(t, err)
		require.Len(t, got.streams, 1)
		assert.False(t, got.streams[0].lineKey().Previous)
		assert.Equal(t, []SourceState{Reading, Reading}, statesOf(t, f, bothSources("crash", previousFirst)))
	}
}

// A container two sources lead to through one instance counts once toward MaxStreams.
func TestAnInstanceCountsOnceTowardTheMostStreams(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	for i := range MaxStreams {
		name := "crash-" + strconv.Itoa(i)
		f.store.Apply(t, waiting(pod(name, "uid-"+name, "node-a", controller("apps/v1", "ReplicaSet", "crash", "rs-crash"), container{name: "app", restarted: true})))
	}
	f.store.Apply(t, workload("apps/v1", "ReplicaSet", "crash", "rs-crash", nil))
	current := ScopeSource{Namespace: "prod", Kind: SourceReplicaSet, Name: "crash"}
	previous := current
	previous.Previous = true

	got, err := resolveOf(t, f, Scope{Sources: []ScopeSource{current, previous}})

	require.NoError(t, err)
	assert.Len(t, got.streams, MaxStreams)
}

// The request that serves an instance follows from its container's two ids.
func TestTheAskFollowsFromTheContainersIDs(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		current, last, state string
		want                 ask
		finished             bool
	}{
		"running":                {current: "a", last: "z", state: stateRunning, want: askPlain},
		"terminated":             {current: "a", state: stateTerminated, want: askPlain, finished: true},
		"last while it waits":    {last: "a", state: stateWaiting, want: askPlain, finished: true},
		"last, another running":  {current: "b", last: "a", state: stateRunning, want: askPrevious, finished: true},
		"last, another finished": {current: "b", last: "a", state: stateTerminated, want: askPrevious, finished: true},
		"neither":                {current: "c", last: "b", state: stateRunning, want: askNone, finished: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := stream{gen: generation{instance: "a", state: c.state}, current: c.current, last: c.last}

			assert.Equal(t, c.want, st.ask())
			assert.Equal(t, c.finished, st.finished())
			assert.Equal(t, c.want == askPrevious, st.log().Previous)
		})
	}
}

// A syncer finds its instance in the mirror: the log that serves it now, and none for
// an instance no request serves or a pod recreated under its name.
func TestLocateFindsAnInstancesLog(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	locate := svc.locate("7", "")
	inst := logsync.Instance{Namespace: "prod", PodName: "web-1", PodUID: "uid-web-1", ContainerName: "app", ContainerID: containerID("uid-web-1", "app", 0)}

	log, ok, err := locate(t.Context(), inst)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}, log.Key)
	assert.False(t, log.Previous)
	assert.Equal(t, inst.ContainerID, log.Instance)

	f.store.Apply(t, web1At(1))
	log, ok, err = locate(t.Context(), inst)
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, log.Previous, "a restart serves the instance as the previous log")

	for name, other := range map[string]logsync.Instance{
		"an instance before the previous": {Namespace: "prod", PodName: "web-1", PodUID: "uid-web-1", ContainerName: "app", ContainerID: containerID("uid-web-1", "app", 9)},
		"another pod of its name":         {Namespace: "prod", PodName: "web-1", PodUID: "uid-other", ContainerName: "app", ContainerID: inst.ContainerID},
	} {
		_, ok, err := locate(t.Context(), other)
		require.NoError(t, err, name)
		assert.False(t, ok, name)
	}
}

// A locate the mirror cannot answer is an error.
func TestLocateOfAMirrorThatCannotAnswerIsAnError(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())

	_, _, err := svc.locate("7", "another-server")(t.Context(), logsync.Instance{Namespace: "prod", PodName: "web-1", PodUID: "uid-web-1", ContainerName: "app"})
	assert.Error(t, err)
}

// A write's check answers as locate's log compared with the read's does, for each
// instance of the pod and of another under its name, read as the current log and as
// the previous: through a restart, a second, a wait to start again, the pod's delete
// and a pod created under its name (G20). The last two are misses, which a whole
// locate answers.
func TestServesAnswersAsLocateDoes(t *testing.T) {
	t.Parallel()
	f := webMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())
	serves, byLocate := svc.serves("7", ""), servesBy(svc.locate("7", ""))
	// An instance without an id is none a resolve hands out.
	insts := []logsync.Instance{{Namespace: "prod", PodName: "web-1", PodUID: "uid-web-1", ContainerName: "app"}}
	for _, uid := range []string{"uid-web-1", "uid-other"} {
		for n := range 3 {
			insts = append(insts, logsync.Instance{Namespace: "prod", PodName: "web-1", PodUID: uid, ContainerName: "app", ContainerID: containerID(uid, "app", n)})
		}
	}
	key := logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}
	previous := key
	previous.Previous = true
	reads := []kubelet.Log{{Key: key}, {Key: previous, Previous: true}}
	finished := 0

	for _, c := range []struct {
		name string
		// change is what the mirror sees, and served how many of the answers are true
		// after it: the two checks agreeing on none would pin nothing.
		change func()
		served int
	}{
		{"running", func() {}, 1},
		{"restarted", func() { f.store.Apply(t, web1At(1)) }, 2},
		{"restarted, the last instance finished", func() {
			body := web1At(1)
			appStatus(body)["lastState"].(map[string]any)["terminated"].(map[string]any)["finishedAt"] = "2026-10-08T10:00:05Z"
			f.store.Apply(t, body)
		}, 2},
		{"terminated", func() {
			body := web1At(1)
			appStatus(body)["state"] = map[string]any{"terminated": map[string]any{"startedAt": "2026-10-08T10:00:06Z", "finishedAt": "2026-10-08T10:00:09Z"}}
			f.store.Apply(t, body)
		}, 2},
		{"restarted twice", func() { f.store.Apply(t, web1At(2)) }, 2},
		{"waiting to start again", func() { f.store.Apply(t, waiting(web1At(2))) }, 1},
		{"waiting with no log", func() { f.store.Apply(t, waiting(web1At(0))) }, 0},
		{"deleted", func() { f.store.Delete(t, web1At(0)) }, 0},
		{"created again", func() {
			f.store.Apply(t, pod("web-1", "uid-other", "node-a", webReplicaSet(), container{name: "app"}))
		}, 1},
	} {
		c.change()
		served := 0
		for _, inst := range insts {
			for _, read := range reads {
				finishedAt, got, err := serves(t.Context(), inst, read)
				require.NoError(t, err, c.name)
				wantFinishedAt, want, err := byLocate(t.Context(), inst, read)
				require.NoError(t, err, c.name)
				assert.Equal(t, want, got, "%s: %q read as previous %v", c.name, inst.ContainerID, read.Previous)
				assert.Equal(t, wantFinishedAt, finishedAt, "%s: %q read as previous %v", c.name, inst.ContainerID, read.Previous)
				if got {
					served++
				}
				if finishedAt != 0 {
					finished++
				}
			}
		}
		assert.Equal(t, c.served, served, c.name)
	}
	// The two agreeing on no finish time would pin nothing of it.
	assert.Positive(t, finished)
}

// A write's check of a mirror that holds no pods is refused as a locate is, so the try
// fails and is retried rather than ending as moved.
func TestServesOfAMirrorWithoutPodsIsRefusedAsLocateIs(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, newMirror(t, workload("apps/v1", "Deployment", "web", "dep-web", nil)), newLogServer())
	inst := logsync.Instance{Namespace: "prod", PodName: "web-1", PodUID: "uid-web-1", ContainerName: "app", ContainerID: containerID("uid-web-1", "app", 0)}
	read := kubelet.Log{Key: logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}}

	_, _, want := servesBy(svc.locate("7", ""))(t.Context(), inst, read)
	_, served, err := svc.serves("7", "")(t.Context(), inst, read)
	_, unmirrored := errors.AsType[refusal.Unmirrored](err)
	assert.True(t, unmirrored)
	assert.Equal(t, want, err)
	assert.False(t, served)
}

// A write's check the mirror cannot answer is an error.
func TestServesOfAMirrorThatCannotAnswerIsAnError(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())

	_, _, err := svc.serves("7", "another-server")(t.Context(), logsync.Instance{Namespace: "prod", PodName: "web-1", PodUID: "uid-web-1", ContainerName: "app"}, kubelet.Log{})
	assert.Error(t, err)
}

// Streams order as G11 breaks a tie: by namespace, pod and container, then a
// container's earlier instance first. One no request serves is older than both the
// mirror names, and two of those go by their ids.
func TestStreamsOrderAsG11BreaksATie(t *testing.T) {
	t.Parallel()
	of := func(namespace, pod, container, instance string) stream {
		return stream{
			key: logline.StreamKey{Namespace: namespace, PodName: pod, ContainerName: container},
			gen: generation{instance: instance}, current: "c2", last: "c1",
		}
	}
	want := []stream{
		of("default", "web-2", "app", "c2"),
		of("prod", "web-1", "app", "b9"),
		of("prod", "web-1", "app", "c0"),
		of("prod", "web-1", "app", "c1"),
		of("prod", "web-1", "app", "c2"),
		of("prod", "web-1", "sidecar", "c2"),
		of("prod", "web-2", "app", "c2"),
	}
	got := slices.Clone(want)
	slices.Reverse(got)
	slices.SortFunc(got, compareStreams)
	assert.Equal(t, want, got)
}

// A tail's resolve says which sources can give no new line: a pod once its phase is
// Succeeded or Failed, and a Job once it is Complete or Failed with its pods finished.
// A stopped container in a running pod is not, nor a CronJob or a Deployment, which
// can get new pods, nor a source the mirror does not hold (G42).
func TestATailsResolveSaysWhichSourcesAreFinished(t *testing.T) {
	t.Parallel()
	pod1 := func(body map[string]any) []map[string]any { return []map[string]any{body} }
	web1 := webPod("web-1", "node-a", container{name: "app"})
	jobScope := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceJob, Name: "batch"}}}
	cron := workload("batch/v1", "CronJob", "nightly", "cron-nightly", nil)
	for _, tc := range []struct {
		name    string
		objects []map[string]any
		scope   Scope
		want    bool
	}{
		{"a running pod", pod1(web1), web1Scope, false},
		{"a pod that succeeded", pod1(inPhase(webPod("web-1", "node-a", container{name: "app"}), "Succeeded")), web1Scope, true},
		{"a pod that failed", pod1(inPhase(webPod("web-1", "node-a", container{name: "app"}), "Failed")), web1Scope, true},
		{"a stopped container in a running pod", pod1(finished(webPod("web-1", "node-a", container{name: "app"}))), web1Scope, false},
		// Another pod, so the mirror holds pods.
		{"a pod the mirror does not hold", pod1(webObjects()[4]), web1Scope, false},
		{"a complete Job whose pods finished", []map[string]any{batchJob("batch", "job-batch", nil, "Complete"), inPhase(batchPod("batch-1", "batch", "job-batch"), "Succeeded")}, jobScope, true},
		{"a failed Job whose pods finished", []map[string]any{batchJob("batch", "job-batch", nil, "Failed"), inPhase(batchPod("batch-1", "batch", "job-batch"), "Failed")}, jobScope, true},
		{"a complete Job with no pod left", []map[string]any{batchJob("batch", "job-batch", nil, "Complete"), webObjects()[4]}, jobScope, true},
		{"a complete Job with a pod running", []map[string]any{batchJob("batch", "job-batch", nil, "Complete"), batchPod("batch-1", "batch", "job-batch")}, jobScope, false},
		{"a Job not complete", []map[string]any{batchJob("batch", "job-batch", nil, ""), inPhase(batchPod("batch-1", "batch", "job-batch"), "Succeeded")}, jobScope, false},
		{"a CronJob whose Job completed", []map[string]any{cron, batchJob("nightly-1", "job-nightly-1", controller("batch/v1", "CronJob", "nightly", "cron-nightly"), "Complete"), inPhase(batchPod("nightly-1-a", "nightly-1", "job-nightly-1"), "Succeeded")}, Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourceCronJob, Name: "nightly"}}}, false},
		{"a Deployment whose pods succeeded", append(webObjects()[:2], inPhase(webPod("web-1", "node-a", container{name: "app"}), "Succeeded")), webScope, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newMirror(t, tc.objects...)

			resolved, err := resolveWith(t.Context(), f, "7", "", tc.scope, true, nil)

			require.NoError(t, err)
			assert.Equal(t, []bool{tc.want}, resolved.finished)
		})
	}
}

// A page's resolve does not ask which sources are finished.
func TestAPagesResolveDoesNotAskWhichSourcesAreFinished(t *testing.T) {
	t.Parallel()
	resolved, err := resolveOf(t, sharedMirror(t), web1Scope)

	require.NoError(t, err)
	assert.Nil(t, resolved.finished)
}

// A tail's resolve says, by source, which leads to a container with no log yet: a
// previous instance never starts (G42).
func TestATailsResolveSaysWhichSourcesHaveAContainerStarting(t *testing.T) {
	t.Parallel()
	f := newMirror(t, webPod("web-1", "node-a", container{name: "app"}), waiting(pod("creating", "uid-creating", "node-a", nil, container{name: "app"})))
	creating := ScopeSource{Namespace: "prod", Kind: SourcePod, Name: "creating"}
	previous := creating
	previous.Previous = true
	scope := Scope{Sources: []ScopeSource{web1Scope.Sources[0], creating, previous}}

	resolved, err := resolveWith(t.Context(), f, "7", "", scope, true, nil)

	require.NoError(t, err)
	assert.Equal(t, []bool{false, true, false}, resolved.starting)
}
