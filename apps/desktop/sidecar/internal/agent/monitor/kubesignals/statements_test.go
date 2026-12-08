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

package kubesignals

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/monitor"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster"
)

const webKey = "apps/Deployment/default/web"

// A Deployment with three crash-looping pods holds one crash loop on the
// Deployment, its detail naming the first pod by name, its container, node,
// image and restarts, and a pods of 3; its attributes name the Deployment.
func TestACrashLoopIsTheTopControllers(t *testing.T) {
	objects := webDeployment(3, 0)
	for _, name := range []string{"web-c", "web-a", "web-b"} {
		objects = append(objects, pod("uid-"+name, name, underWeb(), "Running", running("sidecar"), crashing("app")))
	}

	got := observed(readingOf(t, newFake(t, objects...)), SignalCrashLoop)

	require.Len(t, got, 1)
	o := got[webKey]
	assert.Equal(t, "Deployment default/web", o.Subject.Label)
	assert.Equal(t, map[string]string{"apiGroup": "apps", "kind": "Deployment", "namespace": "default", "name": "web"}, o.Subject.Attributes)
	assert.Equal(t, map[string]string{
		"pod": "web-a", "container": "app", "node": "node-1", "image": "app:1",
		"restarts": "7", "lastReason": "Error", "lastExitCode": "1", "pods": "3",
	}, o.Detail)
}

// A crash loop beside a container still being created is the pod's status in either order
// of its containers, so it holds a crash loop.
func TestACrashLoopBesideAContainerBeingCreatedIsACrashLoop(t *testing.T) {
	creating := ctr{name: "proxy", image: "proxy:1", waiting: "ContainerCreating"}
	for _, containers := range [][]ctr{{creating, crashing("api")}, {crashing("api"), creating}} {
		f := newFake(t, pod("uid-1", "web-7d9f", nil, "Running", containers...))
		require.Equal(t, [][]any{{"CrashLoopBackOff", "failing"}}, f.store.Query(t, `SELECT status_label, status_verdict FROM objects`))

		got := observed(readingOf(t, f), SignalCrashLoop)

		require.Contains(t, got, "/Pod/default/web-7d9f")
		assert.Equal(t, "api", got["/Pod/default/web-7d9f"].Detail["container"])
	}
}

// A native sidecar crash looping beside a container that runs ready holds a crash
// loop: an initialized pod reads its sidecar's status.
func TestACrashLoopingNativeSidecarIsACrashLoop(t *testing.T) {
	p := pod("uid-1", "web-7d9f", nil, "Running", running("api"))
	p["spec"].(map[string]any)["initContainers"] = []any{map[string]any{"name": "proxy", "image": "proxy:1", "restartPolicy": "Always"}}
	status := p["status"].(map[string]any)
	status["conditions"] = []any{map[string]any{"type": "Initialized", "status": "True"}, map[string]any{"type": "Ready", "status": "False"}}
	status["initContainerStatuses"] = []any{map[string]any{"name": "proxy", "image": "proxy:1", "restartCount": int64(7), "ready": false,
		"started": false, "state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}}}
	f := newFake(t, p)
	require.Equal(t, [][]any{{"CrashLoopBackOff", "failing"}}, f.store.Query(t, `SELECT status_label, status_verdict FROM objects`))

	got := observed(readingOf(t, f), SignalCrashLoop)

	require.Contains(t, got, "/Pod/default/web-7d9f")
	assert.Equal(t, "proxy", got["/Pod/default/web-7d9f"].Detail["container"])
}

// An image pull failing names its reason; a pod with no controller is its own
// subject.
func TestAnImagePullNamesItsReason(t *testing.T) {
	f := newFake(t, pod("uid-1", "solo", nil, "Pending", ctr{name: "app", image: "app:9", waiting: "ErrImagePull"}))

	got := observed(readingOf(t, f), SignalImagePull)

	assert.Equal(t, map[string]string{"pod": "solo", "container": "app", "node": "node-1", "image": "app:9", "reason": "ErrImagePull", "pods": "1"},
		got["/Pod/default/solo"].Detail)
	assert.Empty(t, observed(readingOf(t, f), SignalPodPending), "a pod held by another pod signal is not pending")
}

// A container statement searches the verdict's index by it, so it visits only
// the failing Pods, not every Pod of the cache.
func TestTheContainerStatementsReadOnlyFailingPods(t *testing.T) {
	f := newFake(t)
	for _, st := range []string{stmtCrashLoop, stmtImagePull} {
		plan := strings.Join(f.store.Plan(t, st), "\n")
		assert.Contains(t, plan, "USING INDEX objects_kind_verdict (api_version=? AND kind=? AND status_verdict=?)")
	}
}

// The container signals read no body for their detail.
func TestTheContainerStatementsDecompressNoBody(t *testing.T) {
	assert.NotContains(t, stmtCrashLoop, "body(")
	assert.NotContains(t, stmtImagePull, "body(")
}

// A Pending Pod whose summary reads ContainerCreating is detected, and so is an
// unscheduled Pod with no container statuses, which carries its PodScheduled
// condition's reason and message and no node.
func TestAPendingPodIsDetected(t *testing.T) {
	creating := pod("uid-1", "creating", nil, "Pending", ctr{name: "app", image: "app:1", waiting: "ContainerCreating"})
	unscheduled := map[string]any{
		"apiVersion": "v1", "kind": "Pod", "metadata": meta("uid-2", "unscheduled", nil),
		"spec": map[string]any{"containers": []any{map[string]any{"name": "app", "image": "app:1"}}},
		"status": map[string]any{"phase": "Pending", "conditions": []any{map[string]any{
			"type": "PodScheduled", "status": "False", "reason": "Unschedulable", "message": "0/3 nodes are available",
		}}},
	}

	got := observed(readingOf(t, newFake(t, creating, unscheduled)), SignalPodPending)

	assert.Equal(t, map[string]string{"pod": "creating", "node": "node-1", "reason": "ContainerCreating", "pods": "1"}, got["/Pod/default/creating"].Detail)
	assert.Equal(t, map[string]string{"pod": "unscheduled", "reason": "Unschedulable", "message": "0/3 nodes are available", "pods": "1"},
		got["/Pod/default/unscheduled"].Detail)
}

// The pending statement decompresses no body of a Running Pod or of one another
// pod signal holds: each body below says Pending, and neither is read.
func TestThePendingStatementSkipsTheBodiesItNeedsNot(t *testing.T) {
	f := newFake(t,
		pod("uid-1", "runs", nil, "Running", running("app")),
		pod("uid-2", "crashes", nil, "Pending", crashing("app")),
	)
	pendingBody := map[string]any{"status": map[string]any{"phase": "Pending"}}
	f.store.SetBody(t, "uid-1", pendingBody)
	f.store.SetBody(t, "uid-2", pendingBody)

	assert.Empty(t, observed(readingOf(t, f), SignalPodPending))
}

// A Node whose Ready condition is not True holds node_not_ready with its
// condition's status, reason and message; a value the cluster does not give is
// left out.
func TestANodeNotReadyCarriesItsReadyCondition(t *testing.T) {
	f := newFake(t,
		node("worker-1", "False", "KubeletNotReady", "PLEG is not healthy"),
		node("worker-2", "Unknown", "", ""),
		node("worker-3", "True", "", ""),
	)

	got := observed(readingOf(t, f), SignalNodeNotReady)

	require.Len(t, got, 2)
	assert.Equal(t, "Node worker-1", got["/Node//worker-1"].Subject.Label)
	assert.Equal(t, map[string]string{"status": "False", "reason": "KubeletNotReady", "message": "PLEG is not healthy"}, got["/Node//worker-1"].Detail)
	assert.Equal(t, map[string]string{"status": "Unknown"}, got["/Node//worker-2"].Detail)
}

// workload is a short workload's one observation: its signal and detail.
func workload(t *testing.T, objects ...map[string]any) (string, map[string]string) {
	t.Helper()
	r := readingOf(t, newFake(t, objects...))
	var held []monitor.Observation
	for _, o := range r.Observations {
		if o.Signal == SignalReplicasUnavailable || o.Signal == SignalRolloutStalled {
			held = append(held, o)
		}
	}
	if len(held) == 0 {
		return "", nil
	}
	require.Len(t, held, 1)
	return held[0].Signal, held[0].Detail
}

// A Deployment that wants three replicas and holds two, all of its current
// revision, is short and not rolling.
func TestAShortWorkloadOfItsCurrentRevisionIsUnavailable(t *testing.T) {
	signal, detail := workload(t, webDeployment(3, 2)...)

	assert.Equal(t, SignalReplicasUnavailable, signal)
	assert.Equal(t, map[string]string{"ready": "2", "desired": "3"}, detail)
}

// The rolling predicates: pods of an earlier revision remain, or the counts
// describe an earlier spec.
func TestAWorkloadIsRollingWhilePodsOfAnEarlierRevisionRemain(t *testing.T) {
	statefulSet := func(spec, status map[string]any) map[string]any {
		return map[string]any{"apiVersion": "apps/v1", "kind": "StatefulSet", "metadata": meta("sts-db", "db", nil), "spec": spec, "status": status}
	}
	daemonSet := func(spec, status map[string]any) map[string]any {
		return map[string]any{"apiVersion": "apps/v1", "kind": "DaemonSet", "metadata": meta("ds-agent", "agent", nil), "spec": spec, "status": status}
	}
	deployment := webDeployment(3, 1)[0]
	rollingDeployment := maps.Clone(deployment)
	rollingDeployment["status"] = map[string]any{"observedGeneration": int64(1), "replicas": int64(4), "updatedReplicas": int64(2), "readyReplicas": int64(1)}
	unobserved := maps.Clone(deployment)
	unobserved["status"] = map[string]any{"observedGeneration": int64(0), "replicas": int64(3), "updatedReplicas": int64(3), "readyReplicas": int64(1)}

	for name, c := range map[string]struct {
		object map[string]any
		want   string
	}{
		"a Deployment of one revision":          {deployment, SignalReplicasUnavailable},
		"a Deployment with an earlier revision": {rollingDeployment, SignalRolloutStalled},
		"a workload whose generation is unseen": {unobserved, SignalRolloutStalled},
		"a StatefulSet updating": {statefulSet(map[string]any{"replicas": int64(3)},
			map[string]any{"observedGeneration": int64(1), "readyReplicas": int64(2), "updatedReplicas": int64(1), "currentRevision": "a", "updateRevision": "b"}), SignalRolloutStalled},
		"a StatefulSet all updated and not ready": {statefulSet(map[string]any{"replicas": int64(3)},
			map[string]any{"observedGeneration": int64(1), "readyReplicas": int64(0), "updatedReplicas": int64(3), "currentRevision": "a", "updateRevision": "b"}), SignalReplicasUnavailable},
		"a StatefulSet updated as far as its partition": {statefulSet(
			map[string]any{"replicas": int64(3), "updateStrategy": map[string]any{"type": "RollingUpdate", "rollingUpdate": map[string]any{"partition": int64(2)}}},
			map[string]any{"observedGeneration": int64(1), "readyReplicas": int64(2), "updatedReplicas": int64(1), "currentRevision": "a", "updateRevision": "b"}), SignalReplicasUnavailable},
		"an OnDelete StatefulSet": {statefulSet(map[string]any{"replicas": int64(3), "updateStrategy": map[string]any{"type": "OnDelete"}},
			map[string]any{"observedGeneration": int64(1), "readyReplicas": int64(2), "updatedReplicas": int64(1), "currentRevision": "a", "updateRevision": "b"}), SignalReplicasUnavailable},
		"a DaemonSet updating": {daemonSet(map[string]any{},
			map[string]any{"observedGeneration": int64(1), "desiredNumberScheduled": int64(3), "numberReady": int64(2), "currentNumberScheduled": int64(3), "updatedNumberScheduled": int64(1)}), SignalRolloutStalled},
		"a DaemonSet short of scheduled pods": {daemonSet(map[string]any{},
			map[string]any{"observedGeneration": int64(1), "desiredNumberScheduled": int64(3), "numberReady": int64(2), "currentNumberScheduled": int64(2), "updatedNumberScheduled": int64(2)}), SignalReplicasUnavailable},
		"an OnDelete DaemonSet": {daemonSet(map[string]any{"updateStrategy": map[string]any{"type": "OnDelete"}},
			map[string]any{"observedGeneration": int64(1), "desiredNumberScheduled": int64(3), "numberReady": int64(2), "currentNumberScheduled": int64(3), "updatedNumberScheduled": int64(1)}), SignalReplicasUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			signal, _ := workload(t, c.object)
			assert.Equal(t, c.want, signal)
		})
	}
}

// A rolling workload's detail counts its updated pods.
func TestARolloutStalledCountsItsUpdatedPods(t *testing.T) {
	objects := webDeployment(3, 1)
	objects[0]["status"] = map[string]any{"observedGeneration": int64(1), "replicas": int64(4), "updatedReplicas": int64(2), "readyReplicas": int64(1)}

	_, detail := workload(t, objects...)

	assert.Equal(t, map[string]string{"ready": "1", "desired": "3", "updated": "2"}, detail)
}

// replicas_unavailable stays quiet for a Deployment whose pod crash-loops or is
// Pending, which holds its pod signal instead.
func TestAWorkloadWhosePodHoldsAPodSignalIsQuiet(t *testing.T) {
	crashLoop := append(webDeployment(3, 2), pod("uid-1", "web-a", underWeb(), "Running", crashing("app")))
	r := readingOf(t, newFake(t, crashLoop...))
	assert.Empty(t, observed(r, SignalReplicasUnavailable))
	assert.Contains(t, observed(r, SignalCrashLoop), webKey)

	pending := append(webDeployment(3, 2), pod("uid-2", "web-b", underWeb(), "Pending"))
	r = readingOf(t, newFake(t, pending...))
	assert.Empty(t, observed(r, SignalReplicasUnavailable))
	assert.Contains(t, observed(r, SignalPodPending), webKey)
}

// A workload a custom resource controls is not the top of its Pod's owner walk,
// and is still quiet while the Pod holds a Pod signal, which names the resource.
func TestAWorkloadUnderAControllerIsQuietWhileItsPodHoldsAPodSignal(t *testing.T) {
	objects := webDeployment(3, 2)
	objects[0]["metadata"] = meta("dep-web", "web", controller("example.io/v1", "App", "shop", "app-1"))
	objects = append(objects,
		map[string]any{"apiVersion": "example.io/v1", "kind": "App", "metadata": meta("app-1", "shop", nil)},
		pod("uid-1", "web-a", underWeb(), "Running", crashing("app")))

	r := readingOf(t, newFake(t, objects...))

	assert.Equal(t, []string{"example.io/App/default/shop"}, slices.Collect(maps.Keys(observed(r, SignalCrashLoop))))
	assert.Empty(t, observed(r, SignalReplicasUnavailable))
	assert.Empty(t, observed(r, SignalFailing))
}

// A Pod running a crash loop's retry its probe has yet to pass reads
// `Recovering · Starting`, failing, with no container waiting in
// CrashLoopBackOff. An init container's retry keeps its Pod Pending, reading
// `Init:Recovering · Starting`, then, proven, `Init:Recovering · Running`,
// pending. Each, after a back-off, is the crash loop's, a recovery of it that
// keeps its incident open: neither pod_pending, the failing signal nor its
// Deployment's replicas_unavailable reports it.
func TestARecoveringPodIsTheCrashLoops(t *testing.T) {
	now := time.Now()
	f := newFake(t, append(webDeployment(3, 0),
		retryingPod(now, "uid-1", "web-a", underWeb()), retryingPod(now, "uid-2", "solo", nil),
		initRetryingPod(now, "uid-3", "web-b", underWeb(), 5*time.Second), initRetryingPod(now, "uid-4", "web-c", underWeb(), 2*time.Minute),
		initRetryingPod(now, "uid-5", "solo-init-starting", nil, 5*time.Second), initRetryingPod(now, "uid-6", "solo-init-running", nil, 2*time.Minute))...)
	rows := f.store.Query(t, `SELECT name, status_label, status_verdict FROM objects WHERE kind = 'Pod' ORDER BY name`)
	require.Equal(t, [][]any{
		{"solo", "Recovering · Starting", "failing"},
		{"solo-init-running", "Init:Recovering · Running", "pending"},
		{"solo-init-starting", "Init:Recovering · Starting", "failing"},
		{"web-a", "Recovering · Starting", "failing"},
		{"web-b", "Init:Recovering · Starting", "failing"},
		{"web-c", "Init:Recovering · Running", "pending"},
	}, rows)

	r := readingOf(t, f)

	assert.Empty(t, r.Observations)
	assert.Empty(t, readingAt(t, f, now.Add(pendingFor)).Observations, "nor the pending signal, however long it reads")
	assert.Equal(t, []monitor.Recovery{
		{Signal: SignalCrashLoop, SubjectKey: webKey},
		{Signal: SignalCrashLoop, SubjectKey: "/Pod/default/solo"},
		{Signal: SignalCrashLoop, SubjectKey: "/Pod/default/solo-init-running"},
		{Signal: SignalCrashLoop, SubjectKey: "/Pod/default/solo-init-starting"},
	}, r.Recovering, "each recovering Pod's subject, once, so its open crash loop does not resolve")
}

// A Pod whose crash loop's retry is proven reads `Recovering · Running`,
// pending and ready. It is a recovery of the crash loop until it recovers, but
// holds nothing: its short Deployment still reports replicas_unavailable, and no
// other signal takes the Pod.
func TestAProvenRetryIsARecoveryAndHoldsNothing(t *testing.T) {
	now := time.Now()
	f := newFake(t, append(webDeployment(2, 1),
		provenRetryPod(now, "uid-1", "web-a", underWeb()), provenRetryPod(now, "uid-2", "solo", nil))...)
	require.Equal(t, [][]any{
		{"solo", "Recovering · Running", "pending"},
		{"web-a", "Recovering · Running", "pending"},
	}, f.store.Query(t, `SELECT name, status_label, status_verdict FROM objects WHERE kind = 'Pod' ORDER BY name`))

	r := readingOf(t, f)

	assert.Equal(t, []monitor.Recovery{
		{Signal: SignalCrashLoop, SubjectKey: webKey},
		{Signal: SignalCrashLoop, SubjectKey: "/Pod/default/solo"},
	}, r.Recovering)
	assert.Equal(t, []string{webKey}, slices.Collect(maps.Keys(observed(r, SignalReplicasUnavailable))))
	assert.Empty(t, observed(r, SignalCrashLoop))
	assert.Empty(t, observed(r, SignalFailing))
	assert.Empty(t, observed(readingAt(t, f, now.Add(pendingFor)), SignalPending), "however long it reads")
}

// A Pod with one container on a crash loop's retry and another failing for its
// own reason reads that failure, not the retry: it is no recovery of the crash
// loop and no Pod signal holds it, so the failing signal still reports it.
func TestAFailureBesideARetryStaysVisible(t *testing.T) {
	now := time.Now()
	p := provenRetryPod(now, "uid-1", "solo", nil)
	p["spec"].(map[string]any)["containers"] = append(p["spec"].(map[string]any)["containers"].([]any), map[string]any{"name": "worker", "image": "worker:1"})
	status := p["status"].(map[string]any)
	status["containerStatuses"] = append(status["containerStatuses"].([]any), map[string]any{"name": "worker", "image": "worker:1", "ready": false,
		"state": map[string]any{"waiting": map[string]any{"reason": "CreateContainerConfigError"}}})
	f := newFake(t, p)
	require.Equal(t, [][]any{{"CreateContainerConfigError", "failing"}}, f.store.Query(t, `SELECT status_label, status_verdict FROM objects`))

	r := readingOf(t, f)

	assert.Empty(t, r.Recovering)
	assert.Equal(t, []string{"/Pod/default/solo"}, slices.Collect(maps.Keys(observed(r, SignalFailing))))
}

// provenRetryPod is a Pod whose container app runs a retry started five seconds
// before now that its readiness probe has passed.
func provenRetryPod(now time.Time, uid, name string, owner map[string]any) map[string]any {
	p := retryingPod(now, uid, name, owner)
	retriesOf(p)[0]["ready"] = true
	return p
}

// A subject with one Pod in back-off and another recovering is seen, its
// detail and count from the Pod in back-off alone.
func TestACrashLoopSeenBesideARecoveringPodIsSeen(t *testing.T) {
	now := time.Now()
	f := newFake(t, append(webDeployment(2, 0),
		pod("uid-1", "web-a", underWeb(), "Running", crashing("app")), retryingPod(now, "uid-2", "web-b", underWeb()))...)

	r := readingOf(t, f)

	got := observed(r, SignalCrashLoop)
	require.Contains(t, got, webKey)
	assert.Equal(t, "web-a", got[webKey].Detail["pod"])
	assert.Equal(t, "1", got[webKey].Detail["pods"])
}

// A Pod whose container restarted once, at once as the kubelet restarts a first
// crash, and is not ready is any Pod that is not ready: its Deployment reports
// replicas_unavailable, and a Pod held Pending by its init container's retry
// reports pod_pending, each for as long as its window. Neither is a crash loop.
func TestAPodThatRestartedOnceIsNoCrashLoops(t *testing.T) {
	now := time.Now()
	f := newFake(t, append(webDeployment(1, 0),
		atRestartCount(retryingPod(now, "uid-1", "web-a", underWeb()), 1),
		atRestartCount(initRetryingPod(now, "uid-2", "solo-init", nil, 5*time.Second), 1))...)
	require.Equal(t, [][]any{{"solo-init", "Init:Recovering · Starting"}, {"web-a", "Recovering · Starting"}},
		f.store.Query(t, `SELECT name, status_label FROM objects WHERE kind = 'Pod' ORDER BY name`))

	for _, at := range []time.Time{now, now.Add(5 * time.Minute)} {
		r := readingAt(t, f, at)

		assert.Equal(t, []string{webKey}, slices.Collect(maps.Keys(observed(r, SignalReplicasUnavailable))))
		assert.Equal(t, []string{"/Pod/default/solo-init"}, slices.Collect(maps.Keys(observed(r, SignalPodPending))))
		assert.Empty(t, observed(r, SignalCrashLoop))
		assert.Empty(t, observed(r, SignalFailing))
	}
}

// A retry is the crash loop's only when its container runs and reads as recovering, has
// restarted at least twice, and ran less than crashLoopRun the run before. Any
// other retry's Pod is one that is not ready: its Deployment reports
// replicas_unavailable.
func TestARetryIsTheCrashLoopsOnlyAfterAShortRestartedRun(t *testing.T) {
	now := time.Now()
	ended := now.Add(-time.Minute)
	lasting := func(run time.Duration) func(map[string]any) {
		return func(st map[string]any) { st["lastState"] = lastRunOf(ended.Add(-run), ended) }
	}
	without := func(field string) func(map[string]any) {
		return func(st map[string]any) {
			delete(st["lastState"].(map[string]any)["terminated"].(map[string]any), field)
		}
	}
	for _, tt := range []struct {
		name string
		edit func(map[string]any)
		held bool
	}{
		{"a run just under the bound", lasting(crashLoopRun - time.Second), true},
		{"a restart count of 1", func(st map[string]any) { st["restartCount"] = int64(1) }, false},
		{"a run of the bound", lasting(crashLoopRun), false},
		{"a run past the bound", lasting(crashLoopRun + time.Minute), false},
		{"no start", without("startedAt"), false},
		{"no finish", without("finishedAt"), false},
		{"a waiting reason that reads as recovering", func(st map[string]any) {
			st["state"] = map[string]any{"waiting": map[string]any{"reason": "Recovering · Starting"}}
		}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := retryingPod(now, "uid-1", "web-a", underWeb())
			tt.edit(retriesOf(p)[0])
			r := readingOf(t, newFake(t, append(webDeployment(1, 0), p)...))

			if tt.held {
				assert.Equal(t, []monitor.Recovery{{Signal: SignalCrashLoop, SubjectKey: webKey}}, r.Recovering)
				assert.Empty(t, r.Observations)
				return
			}
			assert.Empty(t, r.Recovering)
			assert.Equal(t, []string{webKey}, slices.Collect(maps.Keys(observed(r, SignalReplicasUnavailable))))
		})
	}
}

// A container that ran briefly before its last restart but has run long since
// reads Running, not recovering: it holds no Pod for the crash loop, though
// another container's first restart has the Pod read as recovering.
func TestAShortRestartedRunOnASettledContainerIsNoCrashLoops(t *testing.T) {
	now := time.Now()
	p := atRestartCount(retryingPod(now, "uid-1", "web-a", underWeb()), 1)
	p["spec"].(map[string]any)["containers"] = append(p["spec"].(map[string]any)["containers"].([]any), map[string]any{"name": "worker", "image": "worker:1"})
	status := p["status"].(map[string]any)
	status["containerStatuses"] = append(status["containerStatuses"].([]any), map[string]any{"name": "worker", "image": "worker:1",
		"ready": true, "restartCount": int64(7),
		"state":     map[string]any{"running": map[string]any{"startedAt": now.Add(-time.Hour).UTC().Format(time.RFC3339)}},
		"lastState": lastRun(now.Add(-time.Hour))})
	f := newFake(t, append(webDeployment(1, 0), p)...)
	require.Equal(t, [][]any{{"app", "Recovering · Starting"}, {"worker", "Running"}},
		f.store.Query(t, `SELECT name, status_label FROM containers ORDER BY name`))

	r := readingOf(t, f)

	assert.Empty(t, r.Recovering)
	assert.Equal(t, []string{webKey}, slices.Collect(maps.Keys(observed(r, SignalReplicasUnavailable))))
}

// An established crash loop is one crash_loop across its retries, a regular and
// an init container's: each reading reports crash_loop while the container waits
// out its back-off, and nothing while it retries, from a cache's first sight of
// the Pod mid-retry on. No other signal starts a window beside the crash loop's.
func TestACrashLoopIsOneIncidentAcrossItsRetries(t *testing.T) {
	now := time.Now()
	signals := func(r monitor.Reading) []string {
		var out []string
		for _, o := range r.Observations {
			out = append(out, o.Signal+" "+o.Subject.Key)
		}
		return out
	}
	for _, tt := range []struct {
		name  string
		retry func() map[string]any
	}{
		{"regular", func() map[string]any { return retryingPod(now, "uid-1", "web-a", underWeb()) }},
		{"init", func() map[string]any { return initRetryingPod(now, "uid-1", "web-a", underWeb(), 5*time.Second) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, append(webDeployment(1, 0), atRestartCount(tt.retry(), 3))...)
			assert.Empty(t, signals(readingOf(t, f)), "first seen mid-retry")

			for _, count := range []int64{4, 5} {
				f.store.Apply(t, backedOff(atRestartCount(tt.retry(), count)))
				assert.Equal(t, []string{SignalCrashLoop + " " + webKey}, signals(readingOf(t, f)), "waiting out a back-off")

				f.store.Apply(t, atRestartCount(tt.retry(), count))
				assert.Empty(t, signals(readingOf(t, f)), "retrying")
			}
		})
	}
}

// retryingPod is a Pod whose container app runs a retry started five seconds
// before now that its readiness probe has yet to pass.
func retryingPod(now time.Time, uid, name string, owner map[string]any) map[string]any {
	p := pod(uid, name, owner, "Running", ctr{name: "app", image: "app:1", restarts: 7})
	p["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)["readinessProbe"] = map[string]any{}
	st := p["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)
	st["ready"] = false
	st["state"] = map[string]any{"running": map[string]any{"startedAt": now.Add(-5 * time.Second).UTC().Format(time.RFC3339)}}
	st["lastState"] = lastRun(now.Add(-time.Minute))
	return p
}

// lastRun is the lastState of a container whose last run lasted a minute and
// ended at ended, in an error.
func lastRun(ended time.Time) map[string]any {
	return lastRunOf(ended.Add(-time.Minute), ended)
}

// lastRunOf is the lastState of a container whose last run started at started
// and ended at ended, in an error.
func lastRunOf(started, ended time.Time) map[string]any {
	return map[string]any{"terminated": map[string]any{"reason": "Error", "exitCode": int64(1),
		"startedAt":  started.UTC().Format(time.RFC3339),
		"finishedAt": ended.UTC().Format(time.RFC3339)}}
}

// initRetryingPod is a Pending Pod whose init container migrate runs a retry
// started startedAgo before now.
func initRetryingPod(now time.Time, uid, name string, owner map[string]any, startedAgo time.Duration) map[string]any {
	return withInits(pod(uid, name, owner, "Pending", ctr{name: "app", image: "app:1", waiting: "PodInitializing"}),
		map[string]any{"name": "migrate", "image": "init:1", "restartCount": int64(7), "ready": false,
			"state":     map[string]any{"running": map[string]any{"startedAt": now.Add(-startedAgo).UTC().Format(time.RFC3339)}},
			"lastState": lastRun(now.Add(-startedAgo - time.Minute))})
}

// backedOff is p with each container running a retry waiting out a back-off
// instead, a restart count earlier, as before the retry. p is changed.
func backedOff(p map[string]any) map[string]any {
	for _, st := range retriesOf(p) {
		st["state"] = map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}
		st["restartCount"] = st["restartCount"].(int64) - 1
	}
	return p
}

// atRestartCount is p with each container running a retry at restart count
// restarts. p is changed.
func atRestartCount(p map[string]any, restarts int64) map[string]any {
	for _, st := range retriesOf(p) {
		st["restartCount"] = restarts
	}
	return p
}

// retriesOf is the statuses of p's containers running a retry.
func retriesOf(p map[string]any) []map[string]any {
	var out []map[string]any
	status := p["status"].(map[string]any)
	for _, list := range []string{"containerStatuses", "initContainerStatuses"} {
		statuses, _ := status[list].([]any)
		for _, item := range statuses {
			st := item.(map[string]any)
			if _, retrying := st["lastState"]; retrying && st["state"].(map[string]any)["running"] != nil {
				out = append(out, st)
			}
		}
	}
	return out
}

// The walk climbs to the last owner the cache holds: a Job whose CronJob is not
// in the cache, as when CronJobs are forbidden, is its pods' subject.
func TestTheSubjectIsTheLastOwnerTheCacheHolds(t *testing.T) {
	job := map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": meta("job-1", "nightly-1", controller("batch/v1", "CronJob", "nightly", "cron-1"))}
	f := newFake(t, job, pod("uid-1", "nightly-1-x", controller("batch/v1", "Job", "nightly-1", "job-1"), "Running", crashing("task")))

	got := observed(readingOf(t, f), SignalCrashLoop)

	assert.Equal(t, []string{"batch/Job/default/nightly-1"}, slices.Collect(maps.Keys(got)))
}

// A Deployment and a StatefulSet of one name in one namespace are two subjects.
func TestTwoKindsOfOneNameAreTwoSubjects(t *testing.T) {
	sts := map[string]any{"apiVersion": "apps/v1", "kind": "StatefulSet", "metadata": meta("sts-web", "web", nil)}
	f := newFake(t, append(webDeployment(1, 0),
		sts,
		pod("uid-1", "web-a", underWeb(), "Running", crashing("app")),
		pod("uid-2", "web-0", controller("apps/v1", "StatefulSet", "web", "sts-web"), "Running", crashing("app")),
	)...)

	got := observed(readingOf(t, f), SignalCrashLoop)

	assert.ElementsMatch(t, []string{webKey, "apps/StatefulSet/default/web"}, slices.Collect(maps.Keys(got)))
}

// A subject name of 10,000 bytes, or one of control characters, is cut to fit
// the monitor's bounds, so its observation passes the check.
func TestALongOrControlNameIsCutToFit(t *testing.T) {
	for name, n := range map[string]string{"long": strings.Repeat("a", 10_000), "control": strings.Repeat("\x01", 10_000)} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, pod("uid-1", n, nil, "Running", crashing("app")))

			r := readingOf(t, f)

			require.Len(t, r.Observations, 1)
			o := r.Observations[0]
			assert.LessOrEqual(t, len(o.Subject.Label), monitor.MaxLabelBytes)
			assert.LessOrEqual(t, jsonLen(o.Subject.Attributes["name"]), maxAttributeJSON)
			assert.LessOrEqual(t, jsonLen(o.Detail["pod"]), maxDetailJSON)
		})
	}
}

// Each read of objects by kind searches the index it names by its kind: SQLite
// takes a full scan of a named index too, so the plan is what pins it. The plan
// is of the text without body(), which only the store's own connections hold and
// which plans as the column it reads.
func TestEachKindReadSearchesItsIndex(t *testing.T) {
	f := newFake(t)
	for _, st := range statements {
		var args []any
		if st.bind != nil {
			args, _, _ = st.bind(watching(), time.Now(), prior{})
		}
		plan := strings.Join(f.store.Plan(t, strings.ReplaceAll(st.sql, "body(", "("), args...), "\n")
		for _, index := range indexesNamed(st.sql) {
			assert.Regexp(t, `SEARCH \S+ USING (COVERING )?INDEX `+index+` \(api_version=\? AND kind=\?`, plan, st.signals[0])
		}
	}
}

// indexesNamed is every index sql names with INDEXED BY.
func indexesNamed(sql string) []string {
	var out []string
	for _, part := range strings.Split(sql, "INDEXED BY ")[1:] {
		out = append(out, strings.Fields(part)[0])
	}
	return out
}

// A Pending Pod with no PodScheduled reason names its first container reason in the
// spec's order, init containers first and prefixed Init:, and a Completed exit is none.
// The status lists below are in the other order.
func TestAPendingPodsReasonIsItsFirstContainerReasonInSpecOrder(t *testing.T) {
	mixed := pod("uid-1", "mixed", nil, "Pending",
		ctr{name: "app", image: "app:1", waiting: "ContainerCreating"},
		ctr{name: "proxy", image: "proxy:1", waiting: "PodInitializing"})
	slices.Reverse(mixed["status"].(map[string]any)["containerStatuses"].([]any))
	initFailed := withInits(pod("uid-2", "init-failed", nil, "Pending", ctr{name: "app", image: "app:1", waiting: "PodInitializing"}),
		map[string]any{"name": "fetch", "state": map[string]any{"terminated": map[string]any{"reason": "Completed", "exitCode": int64(0)}}},
		map[string]any{"name": "migrate", "state": map[string]any{"terminated": map[string]any{"reason": "Error", "exitCode": int64(1)}}})
	initDone := withInits(pod("uid-3", "init-done", nil, "Pending"),
		map[string]any{"name": "fetch", "state": map[string]any{"terminated": map[string]any{"reason": "Completed", "exitCode": int64(0)}}})

	got := observed(readingOf(t, newFake(t, mixed, initFailed, initDone)), SignalPodPending)

	assert.Equal(t, "ContainerCreating", got["/Pod/default/mixed"].Detail["reason"])
	assert.Equal(t, "Init:Error", got["/Pod/default/init-failed"].Detail["reason"])
	assert.Equal(t, "Pending", got["/Pod/default/init-done"].Detail["reason"])
}

// withInits gives p one init container per status, named by it, its statuses listed in
// the reverse of the spec's order.
func withInits(p map[string]any, statuses ...map[string]any) map[string]any {
	var spec, listed []any
	for _, st := range statuses {
		spec = append(spec, map[string]any{"name": st["name"], "image": "init:1"})
		listed = append([]any{st}, listed...)
	}
	p["spec"].(map[string]any)["initContainers"] = spec
	p["status"].(map[string]any)["initContainerStatuses"] = listed
	return p
}

// verdictsOf is each signal's verdicts: those under which it reports the object it
// checks, as the ADR's table names them.
var verdictsOf = map[string][]string{
	SignalCrashLoop:           {"failing"},
	SignalImagePull:           {"failing"},
	SignalPodPending:          {"pending", "failing"},
	SignalNodeNotReady:        {"failing"},
	SignalReplicasUnavailable: {"failing", "pending"},
	SignalRolloutStalled:      {"failing", "pending"},
	SignalFailing:             {"failing"},
	SignalPending:             {"pending"},
}

// Every object a signal reports holds one of its verdicts. Beside an object each
// signal reports are objects its own predicate matches under another verdict: a
// crash-looping, an image-pulling and a Pending Pod being deleted, and a paused
// Deployment short of replicas and one rolling. A Pending Pod whose init container failed is
// judged failing, and still reports as pending. A Lost claim is failing. The
// three Pods being deleted are pending, and the pending signal's once the cache
// has seen them so for pendingFor.
func TestASignalReportsAnObjectOnlyUnderItsVerdicts(t *testing.T) {
	rolling := map[string]any{"apiVersion": "apps/v1", "kind": "StatefulSet", "metadata": meta("sts-db", "db", nil),
		"spec":   map[string]any{"replicas": int64(3)},
		"status": map[string]any{"observedGeneration": int64(1), "readyReplicas": int64(2), "updatedReplicas": int64(1), "currentRevision": "a", "updateRevision": "b"}}
	pausedRolling := paused(webDeployment(3, 1)[0], "dep-paused-rolling", "paused-rolling")
	pausedRolling["status"] = map[string]any{"observedGeneration": int64(1), "replicas": int64(4), "updatedReplicas": int64(2), "readyReplicas": int64(1)}
	initFailed := withInits(pod("uid-7", "init-failed", nil, "Pending", ctr{name: "app", image: "app:1", waiting: "PodInitializing"}),
		map[string]any{"name": "migrate", "state": map[string]any{"terminated": map[string]any{"reason": "Error", "exitCode": int64(1)}}})
	objects := append(webDeployment(3, 2),
		rolling,
		pod("uid-1", "crashes", nil, "Running", crashing("app")),
		pod("uid-2", "pulls", nil, "Pending", ctr{name: "app", image: "app:9", waiting: "ImagePullBackOff"}),
		pod("uid-3", "creating", nil, "Pending", ctr{name: "app", image: "app:1", waiting: "ContainerCreating"}),
		node("worker-1", "False", "KubeletNotReady", ""),
		deleting(pod("uid-5", "crashes-deleted", nil, "Running", crashing("app"))),
		deleting(pod("uid-6", "pulls-deleted", nil, "Pending", ctr{name: "app", image: "app:9", waiting: "ImagePullBackOff"})),
		deleting(pod("uid-8", "creating-deleted", nil, "Pending", ctr{name: "app", image: "app:1", waiting: "ContainerCreating"})),
		initFailed,
		paused(webDeployment(3, 2)[0], "dep-paused", "paused"),
		pausedRolling,
		lostClaim("data-db-0"),
	)
	f := newFake(t, objects...)

	r := readingAt(t, f, time.Now().Add(pendingFor))

	reported := map[string][]string{}
	for _, o := range r.Observations {
		verdict := checkedVerdict(t, f, o)
		assert.Contains(t, verdictsOf[o.Signal], verdict, "%s reports %s", o.Signal, o.Subject.Key)
		reported[o.Signal] = append(reported[o.Signal], o.Subject.Key)
	}
	assert.Equal(t, map[string][]string{
		SignalCrashLoop:           {"/Pod/default/crashes"},
		SignalImagePull:           {"/Pod/default/pulls"},
		SignalPodPending:          {"/Pod/default/creating", "/Pod/default/init-failed"},
		SignalNodeNotReady:        {"/Node//worker-1"},
		SignalReplicasUnavailable: {webKey},
		SignalRolloutStalled:      {"apps/StatefulSet/default/db"},
		SignalFailing:             {"/PersistentVolumeClaim/default/data-db-0"},
		SignalPending:             {"/Pod/default/crashes-deleted", "/Pod/default/creating-deleted", "/Pod/default/pulls-deleted"},
	}, reported)
}

// A paused Deployment short of replicas is intended, and holds no signal.
func TestAPausedDeploymentShortOfReplicasIsQuiet(t *testing.T) {
	signal, _ := workload(t, paused(webDeployment(3, 2)[0], "dep-web", "web"))

	assert.Empty(t, signal)
}

// A crash-looping Pod being deleted is ending, and holds no crash loop. Holding no
// Pod signal, it leaves its Deployment short of replicas to report as such.
func TestACrashLoopingPodBeingDeletedHoldsNoCrashLoop(t *testing.T) {
	objects := append(webDeployment(3, 2), deleting(pod("uid-1", "web-a", underWeb(), "Running", crashing("app"))))

	r := readingOf(t, newFake(t, objects...))

	assert.Empty(t, observed(r, SignalCrashLoop))
	assert.Contains(t, observed(r, SignalReplicasUnavailable), webKey)
}

// A Pending Pod being deleted is ending, and holds no pod_pending.
func TestAPendingPodBeingDeletedIsNotPending(t *testing.T) {
	f := newFake(t, deleting(pod("uid-1", "solo", nil, "Pending", ctr{name: "app", image: "app:1", waiting: "ContainerCreating"})))
	require.Equal(t, [][]any{{"Terminating", "pending"}}, f.store.Query(t, `SELECT status_label, status_verdict FROM objects`))

	assert.Empty(t, readingOf(t, f).Observations)
}

// A container in CrashLoopBackOff or ImagePullBackOff is its Pod's status
// whichever container comes before it, so its signal reports the Pod: behind a
// Completed container, behind one that runs, and in a Pending Pod behind one
// still being created, which pod_pending leaves to the container signal.
func TestAContainerSignalReportsAPodWhateverContainerComesFirst(t *testing.T) {
	setup := ctr{name: "setup", image: "setup:1", completed: true}
	cases := []struct {
		name, phase, label, signal, container string
		containers                            []ctr
	}{
		{"behind-completed", "Running", "CrashLoopBackOff", SignalCrashLoop, "app", []ctr{setup, crashing("app")}},
		{"behind-running", "Running", "CrashLoopBackOff", SignalCrashLoop, "app", []ctr{setup, running("web"), crashing("app")}},
		{"behind-creating", "Pending", "ImagePullBackOff", SignalImagePull, "b",
			[]ctr{{name: "a", image: "a:1", waiting: "ContainerCreating"}, {name: "b", image: "b:1", waiting: "ImagePullBackOff"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, pod("uid-1", "solo", nil, c.phase, c.containers...))
			require.Equal(t, [][]any{{c.label, "failing"}}, f.store.Query(t, `SELECT status_label, status_verdict FROM objects`))

			r := readingOf(t, f)

			require.Len(t, r.Observations, 1)
			assert.Equal(t, c.signal, r.Observations[0].Signal)
			assert.Equal(t, "/Pod/default/solo", r.Observations[0].Subject.Key)
			assert.Equal(t, c.container, r.Observations[0].Detail["container"])
		})
	}
}

// checkedVerdict is the stored verdict of the object o's signal checks: the Pod its
// detail names for a Pod signal, the object its detail names for the failing
// signal, else its subject.
func checkedVerdict(t *testing.T, f *fakeService, o monitor.Observation) string {
	t.Helper()
	kind, namespace, name := o.Subject.Attributes["kind"], o.Subject.Attributes["namespace"], o.Subject.Attributes["name"]
	if pod, ok := o.Detail["pod"]; ok {
		kind, name = "Pod", pod
	}
	if o.Signal == SignalFailing || o.Signal == SignalPending {
		kind, namespace, name = o.Detail["kind"], o.Detail["namespace"], o.Detail["name"]
	}
	rows := f.store.Query(t, `SELECT status_verdict FROM objects WHERE kind = ? AND namespace = ? AND name = ?`,
		kind, namespace, name)
	require.Len(t, rows, 1)
	verdict, _ := rows[0][0].(string)
	return verdict
}

// paused is a copy of Deployment d named name, its rollout paused.
func paused(d map[string]any, uid, name string) map[string]any {
	d = maps.Clone(d)
	d["metadata"] = meta(uid, name, nil)
	spec := maps.Clone(d["spec"].(map[string]any))
	spec["paused"] = true
	d["spec"] = spec
	return d
}

// deleting is p with its deletion requested, as a graceful delete marks it.
func deleting(p map[string]any) map[string]any {
	m := p["metadata"].(map[string]any)
	m["deletionTimestamp"] = "2026-12-07T10:00:30Z"
	m["deletionGracePeriodSeconds"] = int64(30)
	return p
}

// firstSeen sets the times the cache first saw uid pending and deleting.
func firstSeen(t *testing.T, f *fakeService, uid string, pending, deleting time.Time) {
	t.Helper()
	f.store.Exec(t, `UPDATE objects SET status_first_seen_at = ?, deletion_first_seen_at = ? WHERE uid = ?`,
		pending.UnixMilli(), deleting.UnixMilli(), uid)
}

// Each failure the failing signal covers is reported, on the object's top owner
// or the object itself, the status label its reason, and each object reported
// holds verdict failing.
func TestTheFailingSignalReportsEachCoveredFailure(t *testing.T) {
	evicted := failedPod("uid-evicted", "evicted", underWeb(), "")
	evicted["status"] = map[string]any{"phase": "Failed", "reason": "Evicted"}
	stalled := webDeployment(3, 3)[0]
	stalled["metadata"] = meta("dep-stalled", "stalled", nil)
	stalled["status"].(map[string]any)["conditions"] = []any{map[string]any{"type": "Progressing", "status": "False", "reason": "ProgressDeadlineExceeded"}}
	for name, c := range map[string]struct {
		objects []map[string]any
		subject string
		detail  map[string]string
	}{
		"a Pod that exited and is not restarted": {
			[]map[string]any{failedPod("uid-1", "once", nil, "Error")},
			"/Pod/default/once", map[string]string{"kind": "Pod", "namespace": "default", "name": "once", "reason": "Error", "objects": "1"},
		},
		"a Pod killed for its memory": {
			[]map[string]any{failedPod("uid-1", "hungry", nil, "OOMKilled")},
			"/Pod/default/hungry", map[string]string{"kind": "Pod", "namespace": "default", "name": "hungry", "reason": "OOMKilled", "objects": "1"},
		},
		"an evicted Pod, on its Deployment": {
			append(webDeployment(3, 3), evicted),
			webKey, map[string]string{"kind": "Pod", "namespace": "default", "name": "evicted", "reason": "Evicted", "objects": "1"},
		},
		"a Job that used up its retries": {
			[]map[string]any{failedJob("job-1", "migrate", nil)},
			"batch/Job/default/migrate", map[string]string{"kind": "Job", "namespace": "default", "name": "migrate", "reason": "Failed", "objects": "1"},
		},
		"a claim whose volume is gone": {
			[]map[string]any{lostClaim("data-db-0")},
			"/PersistentVolumeClaim/default/data-db-0", map[string]string{"kind": "PersistentVolumeClaim", "namespace": "default", "name": "data-db-0", "reason": "Lost", "objects": "1"},
		},
		"a ReplicaSet over its quota": {
			[]map[string]any{failedReplicaSet("rs-1", "batch-5f", nil, 3, 0)},
			"apps/ReplicaSet/default/batch-5f", map[string]string{"kind": "ReplicaSet", "namespace": "default", "name": "batch-5f", "reason": "Failed", "objects": "1"},
		},
		"a Deployment past its progress deadline with every replica ready": {
			[]map[string]any{stalled},
			"apps/Deployment/default/stalled", map[string]string{"kind": "Deployment", "namespace": "default", "name": "stalled", "reason": "Failed", "objects": "1"},
		},
		"a failed volume": {
			[]map[string]any{{"apiVersion": "v1", "kind": "PersistentVolume", "metadata": map[string]any{"uid": "pv-1", "name": "pv-1"}, "status": map[string]any{"phase": "Failed"}}},
			"/PersistentVolume//pv-1", map[string]string{"kind": "PersistentVolume", "name": "pv-1", "reason": "Failed", "objects": "1"},
		},
		"an APIService whose backend is down": {
			[]map[string]any{{"apiVersion": "apiregistration.k8s.io/v1", "kind": "APIService", "metadata": map[string]any{"uid": "api-1", "name": "v1beta1.metrics.k8s.io"},
				"status": map[string]any{"conditions": []any{map[string]any{"type": "Available", "status": "False", "reason": "MissingEndpoints"}}}}},
			"apiregistration.k8s.io/APIService//v1beta1.metrics.k8s.io",
			map[string]string{"kind": "APIService", "name": "v1beta1.metrics.k8s.io", "reason": "Unavailable (MissingEndpoints)", "objects": "1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, c.objects...)

			r := readingOf(t, f)

			got := observed(r, SignalFailing)
			require.Equal(t, []string{c.subject}, slices.Collect(maps.Keys(got)))
			assert.Equal(t, c.detail, got[c.subject].Detail)
			assert.Equal(t, "failing", checkedVerdict(t, f, got[c.subject]))
			assert.Len(t, r.Observations, 1, "no other signal reports it")
		})
	}
}

// The failing signal covers a named list of kinds: a failing object of a kind
// left off it, or one not failing, is not reported.
func TestTheFailingSignalCoversANamedListOfKinds(t *testing.T) {
	csr := map[string]any{"apiVersion": "certificates.k8s.io/v1", "kind": "CertificateSigningRequest", "metadata": map[string]any{"uid": "csr-1", "name": "csr-1"},
		"status": map[string]any{"conditions": []any{map[string]any{"type": "Denied", "status": "True"}}}}
	component := map[string]any{"apiVersion": "v1", "kind": "ComponentStatus", "metadata": map[string]any{"uid": "cs-1", "name": "scheduler"},
		"conditions": []any{map[string]any{"type": "Healthy", "status": "False"}}}
	attachment := map[string]any{"apiVersion": "storage.k8s.io/v1", "kind": "VolumeAttachment", "metadata": map[string]any{"uid": "va-1", "name": "va-1"},
		"status": map[string]any{"attachError": map[string]any{"message": "timed out"}}}
	cidr := map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "ServiceCIDR", "metadata": map[string]any{"uid": "cidr-1", "name": "kubernetes"},
		"status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "False"}}}}
	pending := map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": meta("pvc-1", "waiting", nil), "status": map[string]any{"phase": "Pending"}}
	f := newFake(t, csr, component, attachment, cidr, pending, pod("uid-1", "runs", nil, "Running", running("app")))

	rows := f.store.Query(t, `SELECT count(*) FROM objects WHERE status_verdict = 'failing'`)
	require.Equal(t, int64(4), rows[0][0], "each left-out kind's fixture is failing")
	assert.Empty(t, observed(readingOf(t, f), SignalFailing))
}

// No object is reported by two signals: the catch-alls skip every object whose
// owner chain reaches what another signal reports, and the pending signal a Pod
// on a Node not ready. Another signal reports each failing or pending object
// below, an owner of it, its subject or its Node.
func TestNoObjectIsReportedByTwoSignals(t *testing.T) {
	quota := webDeployment(3, 1)
	quota[1] = failedReplicaSet("rs-web", "web-7d9f", controller("apps/v1", "Deployment", "web", "dep-web"), 3, 1)
	initFailed := withInits(pod("uid-init", "init-failed", nil, "Pending", ctr{name: "app", image: "app:1", waiting: "PodInitializing"}),
		map[string]any{"name": "migrate", "state": map[string]any{"terminated": map[string]any{"reason": "Error", "exitCode": int64(1)}}})
	db := map[string]any{"apiVersion": "apps/v1", "kind": "StatefulSet", "metadata": meta("sts-db", "db", nil),
		"spec": map[string]any{"replicas": int64(2)}, "status": map[string]any{"observedGeneration": int64(1), "readyReplicas": int64(1)}}
	objects := append(quota,
		pod("uid-crash", "crashes", nil, "Running", crashing("app")),
		pod("uid-pull", "pulls", nil, "Pending", ctr{name: "app", image: "app:9", waiting: "ErrImagePull"}),
		initFailed,
		// A crash-looping Pod and an evicted one of one StatefulSet: the subject is
		// the crash loop's.
		db,
		pod("uid-db-0", "db-0", controller("apps/v1", "StatefulSet", "db", "sts-db"), "Running", crashing("db")),
		failedPod("uid-db-1", "db-1", controller("apps/v1", "StatefulSet", "db", "sts-db"), "Error"),
		// A static Pod that failed on a Node not ready.
		node("worker-1", "False", "", ""),
		failedPod("uid-static", "etcd-worker-1", controller("v1", "Node", "worker-1", "node-worker-1"), "Error"),
		// Pods stuck being deleted under the crash loop's subject, under the short
		// Deployment and on the Node not ready.
		deleting(pod("uid-db-2", "db-2", controller("apps/v1", "StatefulSet", "db", "sts-db"), "Running", running("db"))),
		deleting(pod("uid-web-old", "web-old", underWeb(), "Running", running("app"))),
		deleting(onNode(pod("uid-stranded", "stranded", nil, "Running", running("app")), "worker-1")),
	)
	f := newFake(t, objects...)

	r := readingAt(t, f, time.Now().Add(pendingFor))

	assert.Empty(t, observed(r, SignalFailing))
	assert.Empty(t, observed(r, SignalPending))
	failing := f.store.Query(t, `SELECT name FROM objects WHERE status_verdict = 'failing' ORDER BY name`)
	assert.Len(t, failing, 8, "every fixture but the two workloads fails")
	reported := map[string]string{}
	for _, o := range r.Observations {
		if s, ok := reported[o.Subject.Key]; ok {
			t.Errorf("%s is reported by %s and %s", o.Subject.Key, s, o.Signal)
		}
		reported[o.Subject.Key] = o.Signal
	}
	assert.Equal(t, map[string]string{
		"/Pod/default/crashes": SignalCrashLoop, "/Pod/default/pulls": SignalImagePull, "/Pod/default/init-failed": SignalPodPending,
		webKey: SignalReplicasUnavailable, "apps/StatefulSet/default/db": SignalCrashLoop, "/Node//worker-1": SignalNodeNotReady,
	}, reported)
}

// A finished failure, a Failed Pod or Job, is reported for an hour after the
// cache first saw it failing; any other failure for as long as it fails.
func TestAFinishedFailureIsReportedForAnHour(t *testing.T) {
	f := newFake(t, failedPod("uid-1", "once", nil, "Error"), failedJob("job-1", "migrate", nil), lostClaim("data-db-0"))
	rows := f.store.Query(t, `SELECT min(status_first_seen_at), max(status_first_seen_at) FROM objects WHERE status_verdict = 'failing'`)
	first, last := time.UnixMilli(rows[0][0].(int64)), time.UnixMilli(rows[0][1].(int64))

	within := observed(readingAt(t, f, first.Add(finishedFor)), SignalFailing)
	after := observed(readingAt(t, f, last.Add(finishedFor+time.Millisecond)), SignalFailing)

	assert.ElementsMatch(t, []string{"/Pod/default/once", "batch/Job/default/migrate", "/PersistentVolumeClaim/default/data-db-0"}, slices.Collect(maps.Keys(within)))
	assert.Equal(t, []string{"/PersistentVolumeClaim/default/data-db-0"}, slices.Collect(maps.Keys(after)))
}

// A failed Job under CronJob nightly-backup is one observation on the CronJob,
// its detail the Job's. Its six Error Pods are the Job's tries, and add none.
func TestAFailedJobAndItsPodsAreOneSubject(t *testing.T) {
	objects := []map[string]any{
		{"apiVersion": "batch/v1", "kind": "CronJob", "metadata": meta("cron-1", "nightly-backup", nil), "spec": map[string]any{"schedule": "0 2 * * *"}},
		failedJob("job-1", "nightly-backup-29001", controller("batch/v1", "CronJob", "nightly-backup", "cron-1")),
	}
	for i := range 6 {
		objects = append(objects, failedPod(fmt.Sprintf("uid-%d", i), fmt.Sprintf("nightly-backup-29001-%d", i),
			controller("batch/v1", "Job", "nightly-backup-29001", "job-1"), "Error"))
	}

	got := observed(readingOf(t, newFake(t, objects...)), SignalFailing)

	require.Len(t, got, 1)
	o := got["batch/CronJob/default/nightly-backup"]
	assert.Equal(t, "CronJob default/nightly-backup", o.Subject.Label)
	assert.Equal(t, map[string]string{"kind": "Job", "namespace": "default", "name": "nightly-backup-29001", "reason": "Failed", "objects": "1"}, o.Detail)
}

// A Job whose first Pod failed and whose retry succeeded is complete: its Failed
// Pod is a try of the Job's, and holds no signal.
func TestAFailedPodOfAJobThatRetriedIsQuiet(t *testing.T) {
	job := map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": meta("job-1", "migrate", nil),
		"status": map[string]any{"conditions": []any{map[string]any{"type": "Complete", "status": "True"}}}}
	tried := failedPod("uid-1", "migrate-a", controller("batch/v1", "Job", "migrate", "job-1"), "Error")

	got := observed(readingOf(t, newFake(t, job, tried)), SignalFailing)

	assert.Empty(t, got)
}

// A status label of 10,000 bytes, the cluster's own text, is cut to fit.
func TestALongFailingLabelIsCutToFit(t *testing.T) {
	p := failedPod("uid-1", "once", nil, "")
	p["status"] = map[string]any{"phase": "Failed", "reason": strings.Repeat("é", 10_000)}

	got := observed(readingOf(t, newFake(t, p)), SignalFailing)

	reason := got["/Pod/default/once"].Detail["reason"]
	assert.LessOrEqual(t, jsonLen(reason), maxDetailJSON)
	assert.True(t, strings.HasPrefix(strings.Repeat("é", 10_000), reason))
}

// The failing signal defers only to the signals this reading judges. With
// DaemonSets paused the workload signals are unknown, so a Deployment short of
// replicas whose ReplicaFailure holds is the failing signal's; with every kind
// watching it is replicas_unavailable's alone.
func TestAShortWorkloadIsFailingWhileTheWorkloadSignalsAreUnknown(t *testing.T) {
	web := webDeployment(2, 1)
	web[0]["status"].(map[string]any)["conditions"] = []any{map[string]any{
		"type": "ReplicaFailure", "status": "True", "reason": "FailedCreate", "message": "exceeded quota",
	}}
	f := newFake(t, web...)

	all := readingOf(t, f)
	f.health.WatchingKindRefs = slices.DeleteFunc(f.health.WatchingKindRefs, func(k cluster.KindRef) bool { return k == kindDaemonSet })
	f.health.PausedKindRefs = []cluster.KindRef{kindDaemonSet}
	paused := readingOf(t, f)

	assert.Equal(t, []string{webKey}, slices.Collect(maps.Keys(observed(all, SignalReplicasUnavailable))))
	assert.Len(t, all.Observations, 1, "no other signal reports it")
	assert.Equal(t, unknownOf(monitor.CodeDisabled, workloadSignals...), paused.Unknown)
	got := observed(paused, SignalFailing)
	require.Equal(t, []string{webKey}, slices.Collect(maps.Keys(got)))
	assert.Equal(t, "Deployment", got[webKey].Detail["kind"])
}

// The workload signals defer only to the Pod signals this reading judges. A
// Pod signal whose answer was cut reports nothing, so a Deployment short of a
// Pod only that signal would hold is replicas_unavailable's, and a Pod stuck
// being deleted under it is still not the pending signal's.
func TestAShortWorkloadIsReportedWhileItsPodSignalIsUnknown(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name, signal, cut string
		held              map[string]any
	}{
		{"crash loop", SignalCrashLoop, "h.last_exit_code", pod("uid-a", "web-a", underWeb(), "Running", crashing("app"))},
		{"recovering", SignalCrashLoop, "h.last_exit_code", retryingPod(now, "uid-a", "web-a", underWeb())},
		{"image pull", SignalImagePull, "h.reason", pod("uid-a", "web-a", underWeb(), "Pending", ctr{name: "app", image: "app:9", waiting: "ErrImagePull"})},
		{"pending", SignalPodPending, "h.scheduled_message", pod("uid-a", "web-a", underWeb(), "Pending")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, append(webDeployment(3, 2), tc.held,
				deleting(pod("uid-old", "web-old", underWeb(), "Running", running("app"))))...)
			firstSeen(t, f, "uid-old", now, now)
			f.cut = tc.cut

			r := readingAt(t, f, now.Add(pendingFor))

			assert.Equal(t, unknownOf(monitor.CodeTruncated, tc.signal), r.Unknown)
			reported := map[string]string{}
			for _, o := range r.Observations {
				if s, ok := reported[o.Subject.Key]; ok {
					t.Errorf("%s is reported by %s and %s", o.Subject.Key, s, o.Signal)
				}
				reported[o.Subject.Key] = o.Signal
			}
			assert.Equal(t, map[string]string{webKey: SignalReplicasUnavailable}, reported)
		})
	}
}

// With a Pod signal's answer cut and the workload signals unknown too, nothing
// reports the short Deployment, so the pending signal reports the Pod stuck
// being deleted under it.
func TestAPodBeingDeletedIsPendingWhileItsWorkloadAndPodSignalsAreUnknown(t *testing.T) {
	f := newFake(t, append(webDeployment(3, 2), pod("uid-a", "web-a", underWeb(), "Pending"),
		deleting(pod("uid-old", "web-old", underWeb(), "Running", running("app"))))...)
	f.cut = "h.scheduled_message"
	f.health.WatchingKindRefs = slices.DeleteFunc(f.health.WatchingKindRefs, func(k cluster.KindRef) bool { return k == kindDaemonSet })
	f.health.PausedKindRefs = []cluster.KindRef{kindDaemonSet}

	r := readingAt(t, f, time.Now().Add(pendingFor))

	want := unknownOf(monitor.CodeDisabled, workloadSignals...)
	want[SignalPodPending] = monitor.CodeTruncated
	assert.Equal(t, want, r.Unknown)
	got := observed(r, SignalPending)
	require.Equal(t, []string{webKey}, slices.Collect(maps.Keys(got)))
	assert.Equal(t, "web-old", got[webKey].Detail["name"])
}

// With Jobs forbidden the cache holds no Job, yet a Failed Pod whose controller
// reference names one is a try of the Job's, and quiet. A standalone Failed Pod
// in the same reading is still failing, and so is one a Job of another group
// controls, which is no try of a batch/v1 Job's.
func TestAFailedPodOfAJobTheCacheLacksIsQuiet(t *testing.T) {
	f := newFake(t,
		failedPod("uid-try", "migrate-a", controller("batch/v1", "Job", "migrate", "job-1"), "Error"),
		failedPod("uid-once", "once", nil, "Error"),
		failedPod("uid-crd", "workflow-a", controller("example.io/v1", "Job", "workflow", "crd-1"), "Error"),
	)
	f.health.WatchingKindRefs = slices.DeleteFunc(f.health.WatchingKindRefs, func(k cluster.KindRef) bool { return k == kindJob })
	f.health.UnhealthyKindRefs = []cluster.UnhealthyKindRef{{KindRef: kindJob, Reason: "SyncFailed", Failure: "Forbidden"}}

	got := observed(readingOf(t, f), SignalFailing)

	assert.ElementsMatch(t, []string{"/Pod/default/once", "/Pod/default/workflow-a"}, slices.Collect(maps.Keys(got)))
}

// Each pending object the pending signal covers is reported, on the object's top
// owner or the object itself, its status label the reason, once the cache has
// seen it pending for pendingFor; each object reported holds verdict pending.
func TestThePendingSignalReportsEachCoveredPendingObject(t *testing.T) {
	namespace := map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"uid": "ns-1", "name": "staging",
		"deletionTimestamp": "2026-12-07T10:00:00Z", "finalizers": []any{"example.io/cleanup"}}, "status": map[string]any{"phase": "Terminating"}}
	job := map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": meta("job-1", "migrate", nil),
		"status": map[string]any{"conditions": []any{map[string]any{"type": "SuccessCriteriaMet", "status": "True"}}}}
	volume := map[string]any{"apiVersion": "v1", "kind": "PersistentVolume", "metadata": map[string]any{"uid": "pv-1", "name": "pv-1"},
		"spec": map[string]any{"persistentVolumeReclaimPolicy": "Delete"}, "status": map[string]any{"phase": "Released"}}
	apiService := map[string]any{"apiVersion": "apiregistration.k8s.io/v1", "kind": "APIService", "metadata": map[string]any{"uid": "api-1", "name": "v1beta1.metrics.k8s.io"},
		"status": map[string]any{"conditions": []any{map[string]any{"type": "Available", "status": "Unknown", "reason": "Pending"}}}}
	for name, c := range map[string]struct {
		objects []map[string]any
		subject string
		detail  map[string]string
	}{
		"a claim being deleted": {
			[]map[string]any{deleting(pendingClaim("data-db-0", "missing"))},
			"/PersistentVolumeClaim/default/data-db-0",
			map[string]string{"kind": "PersistentVolumeClaim", "namespace": "default", "name": "data-db-0", "reason": "Terminating", "objects": "1"},
		},
		"a Namespace held by a finalizer": {
			[]map[string]any{namespace},
			"/Namespace//staging", map[string]string{"kind": "Namespace", "name": "staging", "reason": "Terminating", "objects": "1"},
		},
		"a Pod being deleted on a Node that has gone, on its Deployment": {
			append(webDeployment(3, 3), deleting(onNode(pod("uid-1", "web-old", underWeb(), "Running", running("app")), "gone"))),
			webKey, map[string]string{"kind": "Pod", "namespace": "default", "name": "web-old", "reason": "Terminating", "objects": "1"},
		},
		"a Job winding down its Pods": {
			[]map[string]any{job},
			"batch/Job/default/migrate", map[string]string{"kind": "Job", "namespace": "default", "name": "migrate", "reason": "SuccessCriteriaMet", "objects": "1"},
		},
		"a released volume its controller has yet to reclaim": {
			[]map[string]any{volume},
			"/PersistentVolume//pv-1", map[string]string{"kind": "PersistentVolume", "name": "pv-1", "reason": "Released", "objects": "1"},
		},
		"an APIService no one has judged": {
			[]map[string]any{apiService},
			"apiregistration.k8s.io/APIService//v1beta1.metrics.k8s.io",
			map[string]string{"kind": "APIService", "name": "v1beta1.metrics.k8s.io", "reason": "Unavailable (Pending)", "objects": "1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, c.objects...)

			r := readingAt(t, f, time.Now().Add(pendingFor))

			got := observed(r, SignalPending)
			require.Equal(t, []string{c.subject}, slices.Collect(maps.Keys(got)))
			assert.Equal(t, c.detail, got[c.subject].Detail)
			assert.Equal(t, "pending", checkedVerdict(t, f, got[c.subject]))
			assert.Len(t, r.Observations, 1, "no other signal reports it")
		})
	}
}

// The pending signal covers a named list of kinds, a Pod only while it is being
// deleted, and no Pending claim: a CertificateSigningRequest waiting for
// approval, a rolling Deployment, a claim waiting for its first Pod, a Pending
// Pod and a volume released under Retain are not reported.
func TestThePendingSignalCoversANamedListOfKinds(t *testing.T) {
	csr := map[string]any{"apiVersion": "certificates.k8s.io/v1", "kind": "CertificateSigningRequest", "metadata": map[string]any{"uid": "csr-1", "name": "csr-1"}}
	rolling := webDeployment(3, 3)
	rolling[0]["status"].(map[string]any)["updatedReplicas"] = int64(1)
	retained := map[string]any{"apiVersion": "v1", "kind": "PersistentVolume", "metadata": map[string]any{"uid": "pv-1", "name": "pv-1"},
		"spec": map[string]any{"persistentVolumeReclaimPolicy": "Retain"}, "status": map[string]any{"phase": "Released"}}
	f := newFake(t, append(rolling, csr, retained,
		pendingClaim("scratch", "local-wait"),
		pod("uid-1", "creating", nil, "Pending", ctr{name: "app", image: "app:1", waiting: "ContainerCreating"}),
	)...)
	rows := f.store.Query(t, `SELECT kind, status_label, status_verdict FROM objects WHERE status_verdict <> 'ok' ORDER BY kind`)
	require.Equal(t, [][]any{
		{"CertificateSigningRequest", "Pending", "pending"},
		{"Deployment", "Progressing", "pending"},
		{"PersistentVolume", "Released", "paused"},
		{"PersistentVolumeClaim", "Pending", "pending"},
		{"Pod", "ContainerCreating", "pending"},
	}, rows)

	assert.Empty(t, observed(readingAt(t, f, time.Now().Add(pendingFor)), SignalPending))
}

// An object counts once the cache has seen it pending for pendingFor, so Pods
// that each end their delete within seconds never hold the signal.
func TestAnObjectCountsOncePendingForItsFloor(t *testing.T) {
	f := newFake(t, deleting(pod("uid-1", "solo", nil, "Running", running("app"))))
	rows := f.store.Query(t, `SELECT status_first_seen_at FROM objects`)
	first := time.UnixMilli(rows[0][0].(int64))

	before := observed(readingAt(t, f, first.Add(pendingFor-time.Millisecond)), SignalPending)
	at := observed(readingAt(t, f, first.Add(pendingFor)), SignalPending)

	assert.Empty(t, before)
	assert.Contains(t, at, "/Pod/default/solo")
}

// A Pod Pending past the window and then deleted turns to the pending signal
// once the cache has seen it deleting for pendingFor. pod_pending's time does
// not carry over.
func TestAPendingPodDeletedTurnsToThePendingSignal(t *testing.T) {
	p := pod("uid-1", "solo", nil, "Pending", ctr{name: "app", image: "app:1", waiting: "ContainerCreating"})
	f := newFake(t, p)
	at := time.Now().Add(pendingFor + 5*time.Minute)
	before := readingAt(t, f, at)

	f.store.Apply(t, deleting(p))
	firstSeen(t, f, "uid-1", at.Add(-time.Hour), at.Add(-pendingFor))
	during := readingAt(t, f, at.Add(-time.Millisecond))
	after := readingAt(t, f, at)

	assert.Contains(t, observed(before, SignalPodPending), "/Pod/default/solo")
	assert.Empty(t, observed(before, SignalPending))
	assert.Empty(t, during.Observations, "no signal while the delete is younger than the floor")
	assert.Contains(t, observed(after, SignalPending), "/Pod/default/solo")
}

// A Pod's floor counts from the cache's first sight of its delete, on the
// cache's clock: neither its long first sight as pending nor a deletionTimestamp
// a day old, as a cluster clock behind the cache's gives, lets it count sooner.
func TestAPodsFloorCountsFromItsDeletion(t *testing.T) {
	f := newFake(t, deleting(pod("uid-1", "solo", nil, "Running", running("app"))))
	deleted := time.Now()
	firstSeen(t, f, "uid-1", deleted.Add(-time.Hour), deleted)

	before := observed(readingAt(t, f, deleted.Add(pendingFor-time.Millisecond)), SignalPending)
	at := observed(readingAt(t, f, deleted.Add(pendingFor)), SignalPending)

	assert.Empty(t, before)
	assert.Contains(t, at, "/Pod/default/solo")
}

// Each object waits out pendingFor on its own, so a rollout whose Pods each take
// minutes to delete, one after another under one Deployment, reports nothing
// for the core to add up; a Pod stuck past pendingFor beside them is reported.
func TestPodsDeletedInTurnNeverHoldTheSignal(t *testing.T) {
	f := newFake(t, webDeployment(3, 3)...)
	start := time.Now()
	for i := range 6 {
		at := start.Add(time.Duration(i) * 4 * time.Minute)
		p := deleting(pod(fmt.Sprintf("uid-%d", i), fmt.Sprintf("web-%d", i), underWeb(), "Running", running("app")))
		f.store.Apply(t, p)
		firstSeen(t, f, fmt.Sprintf("uid-%d", i), at.Add(-time.Hour), at.Add(-3*time.Minute))

		assert.Empty(t, observed(readingAt(t, f, at), SignalPending), "reading %d", i)
		f.store.Delete(t, p)
	}

	at := start.Add(24 * time.Minute)
	f.store.Apply(t, deleting(pod("uid-stuck", "web-stuck", underWeb(), "Running", running("app"))))
	f.store.Apply(t, deleting(pod("uid-new", "web-new", underWeb(), "Running", running("app"))))
	firstSeen(t, f, "uid-stuck", at.Add(-time.Hour), at.Add(-pendingFor))
	firstSeen(t, f, "uid-new", at.Add(-time.Hour), at.Add(-3*time.Minute))
	got := observed(readingAt(t, f, at), SignalPending)

	require.Contains(t, got, webKey)
	assert.Equal(t, map[string]string{"kind": "Pod", "namespace": "default", "name": "web-stuck", "reason": "Terminating", "objects": "1"},
		got[webKey].Detail)
}

// An unscheduled Pod being deleted is reported beside a Node not ready, which
// it cannot be on.
func TestAnUnscheduledPodBeingDeletedIsNotANodesBesideANodeNotReady(t *testing.T) {
	p := pod("uid-1", "stuck", nil, "Pending")
	delete(p["spec"].(map[string]any), "nodeName")
	f := newFake(t, node("worker-1", "False", "", ""), deleting(p))

	r := readingAt(t, f, time.Now().Add(pendingFor))

	assert.Contains(t, observed(r, SignalNodeNotReady), "/Node//worker-1")
	assert.Contains(t, observed(r, SignalPending), "/Pod/default/stuck")
}

// A Pending claim a Pod waits for, of a storage class the cluster lacks, is
// pod_pending's, on the Pod.
func TestAPendingClaimAPodWaitsForIsThePodPendingSignals(t *testing.T) {
	f := newFake(t, pendingClaim("data-db-0", "missing"), claiming(pod("uid-1", "db-0", nil, "Pending"), "data-db-0"))

	r := readingAt(t, f, time.Now().Add(pendingFor))

	assert.Empty(t, observed(r, SignalPending))
	assert.Contains(t, observed(r, SignalPodPending), "/Pod/default/db-0")
}

// An object's floor counts from the cache's first sight of its delete, whatever
// its kind: one pending for an hour and then deleted is not reported until it
// has been deleting for pendingFor.
func TestAnObjectsFloorCountsFromItsDeletion(t *testing.T) {
	for name, c := range map[string]struct {
		object  map[string]any
		subject string
		reason  string
	}{
		"a claim no Pod used": {pendingClaim("scratch", "local-wait"), "/PersistentVolumeClaim/default/scratch", "Terminating"},
		"a released volume": {
			map[string]any{"apiVersion": "v1", "kind": "PersistentVolume", "metadata": map[string]any{"uid": "pv-1", "name": "pv-1"},
				"spec": map[string]any{"persistentVolumeReclaimPolicy": "Delete"}, "status": map[string]any{"phase": "Released"}},
			"/PersistentVolume//pv-1", "Terminating",
		},
		"a Job winding down its Pods": {
			map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": meta("job-1", "migrate", nil),
				"status": map[string]any{"conditions": []any{map[string]any{"type": "SuccessCriteriaMet", "status": "True"}}}},
			"batch/Job/default/migrate", "Terminating",
		},
		// An APIService's label never reads its deletion.
		"an APIService no one has judged": {
			map[string]any{"apiVersion": "apiregistration.k8s.io/v1", "kind": "APIService", "metadata": map[string]any{"uid": "api-1", "name": "v1beta1.metrics.k8s.io"},
				"status": map[string]any{"conditions": []any{map[string]any{"type": "Available", "status": "Unknown", "reason": "Pending"}}}},
			"apiregistration.k8s.io/APIService//v1beta1.metrics.k8s.io", "Unavailable (Pending)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, c.object)
			uid := c.object["metadata"].(map[string]any)["uid"].(string)
			f.store.Apply(t, deleting(c.object))
			deleted := time.Now()
			firstSeen(t, f, uid, deleted.Add(-time.Hour), deleted)

			before := observed(readingAt(t, f, deleted.Add(pendingFor-time.Millisecond)), SignalPending)
			at := observed(readingAt(t, f, deleted.Add(pendingFor)), SignalPending)

			assert.Empty(t, before)
			require.Contains(t, at, c.subject)
			assert.Equal(t, c.reason, at[c.subject].Detail["reason"])
		})
	}
}

// An object being deleted that the cache never saw deleting is not reported.
func TestAnObjectBeingDeletedWithNoFirstSightOfItIsQuiet(t *testing.T) {
	f := newFake(t, deleting(pendingClaim("scratch", "local-wait")))
	f.store.Exec(t, `UPDATE objects SET deletion_first_seen_at = NULL`)

	assert.Empty(t, observed(readingAt(t, f, time.Now().Add(pendingFor)), SignalPending))
}
