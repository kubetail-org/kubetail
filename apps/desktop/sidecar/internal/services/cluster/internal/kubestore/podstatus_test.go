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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
)

func TestAPodsStatusIsReadAsKubectlPrintsIt(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "v1", "Pod", []statusCase{
		{"running and ready", `{"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}}`, "Running", verdictOK, ""},
		{"running but not ready", `{"status":{"phase":"Running","conditions":[{"type":"Ready","status":"False"}]}}`, "NotReady", verdictPending, ""},
		{"failed whatever its reason", `{"status":{"phase":"Failed","reason":"DeadlineExceeded"}}`, "DeadlineExceeded", verdictFailing, ""},
		{"evicted", `{"status":{"phase":"Failed","reason":"Evicted"}}`, "Evicted", verdictFailing, ""},
		{"succeeded", `{"status":{"phase":"Succeeded"}}`, "Succeeded", verdictOK, ""},
		{"pending", `{"status":{"phase":"Pending"}}`, "Pending", verdictPending, ""},
		{"crash looping", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`, "CrashLoopBackOff", verdictFailing, ""},
		{"pulling an image that is not there", `{"status":{"phase":"Pending","containerStatuses":[
			{"name":"web","state":{"waiting":{"reason":"ImagePullBackOff"}}}]}}`, "ImagePullBackOff", verdictFailing, ""},
		{"creating a container", `{"status":{"phase":"Pending","containerStatuses":[
			{"name":"web","state":{"waiting":{"reason":"ContainerCreating"}}}]}}`, "ContainerCreating", verdictPending, ""},
		{"a container exited with a code", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"terminated":{"exitCode":2}}}]}}`, "ExitCode:2", verdictFailing, ""},
		{"a container killed by a signal", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"terminated":{"exitCode":137,"signal":9}}}]}}`, "Signal:9", verdictFailing, ""},
		{"the worst container wins", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"a","state":{"waiting":{"reason":"ContainerCreating"}}},
			{"name":"b","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`, "CrashLoopBackOff", verdictFailing, ""},
		{"initializing", `{"spec":{"initContainers":[{"name":"a"},{"name":"b"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":0}}},
			{"name":"b","state":{"running":{}}}]}}`, "Init:1/2", verdictPending, ""},
		{"an init container failing", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":1,"reason":"Error"}}}]}}`, "Init:Error", verdictFailing, ""},
		{"an init container killed by a signal", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":137,"signal":9}}}]}}`, "Init:Signal:9", verdictFailing, ""},
		{"an init container failed with a reason of success", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":1,"reason":"Succeeded"}}}]}}`, "Init:Succeeded", verdictFailing, ""},
		{"an init container waiting", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"waiting":{"reason":"ErrImagePull"}}}]}}`, "Init:ErrImagePull", verdictFailing, ""},
		{"a started native sidecar does not hold the pod", `{"spec":{"initContainers":[{"name":"proxy","restartPolicy":"Always"}]},
			"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"},{"type":"Initialized","status":"True"}],
			"initContainerStatuses":[{"name":"proxy","started":true,"state":{"running":{}}}],
			"containerStatuses":[{"name":"web","ready":true,"state":{"running":{}}}]}}`, "Running", verdictOK, ""},
		{"a stale Completed under a recovered container", `{"status":{"phase":"Running",
			"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[
			{"name":"a","ready":true,"state":{"running":{}}},
			{"name":"b","state":{"terminated":{"exitCode":0,"reason":"Completed"}}}]}}`, "Running", verdictOK, ""},
		{"a stale Completed that is not ready", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"a","ready":true,"state":{"running":{}}},
			{"name":"b","state":{"terminated":{"exitCode":0,"reason":"Completed"}}}]}}`, "NotReady", verdictPending, ""},
		{"terminating", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{"phase":"Running"}}`, "Terminating", verdictPending, deleting},
		{"a finished pod being deleted keeps its phase", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{"phase":"Succeeded"}}`, "Succeeded", verdictOK, ""},
		// Its node is gone: the pod is not on its way anywhere.
		{"on a lost node", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{"phase":"Running","reason":"NodeLost"}}`, "Unknown", verdictFailing, deleting},
		{"on a lost node not yet being deleted", `{"status":{"phase":"Running","reason":"NodeLost"}}`, "NodeLost", verdictFailing, ""},
		{"in phase Unknown", `{"status":{"phase":"Unknown"}}`, "Unknown", verdictFailing, ""},
		{"a container that cannot run", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"terminated":{"reason":"ContainerCannotRun","exitCode":128}}}]}}`, "ContainerCannotRun", verdictFailing, ""},
		{"a container that failed to start", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"terminated":{"reason":"StartError","exitCode":128}}}]}}`, "StartError", verdictFailing, ""},
		{"an image that may not be pulled", `{"status":{"phase":"Pending","containerStatuses":[
			{"name":"web","state":{"waiting":{"reason":"ErrImageNeverPull"}}}]}}`, "ErrImageNeverPull", verdictFailing, ""},
		{"a failed hook", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"waiting":{"reason":"PostStartHookError"}}}]}}`, "PostStartHookError", verdictFailing, ""},
		{"a container waiting for its main containers' init", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"conditions":[{"type":"Initialized","status":"True"}],"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":0}}}],
			"containerStatuses":[{"name":"web","state":{"waiting":{"reason":"PodInitializing"}}}]}}`, "PodInitializing", verdictPending, ""},
		{"an init container failing to start", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":128,"reason":"StartError"}}}]}}`, "Init:StartError", verdictFailing, ""},
		{"an init container being created", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"waiting":{"reason":"ContainerCreating"}}}]}}`, "Init:ContainerCreating", verdictPending, ""},
		{"held by a scheduling gate", `{"status":{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False",
			"reason":"SchedulingGated","lastTransitionTime":"` + transitioned + `"}]}}`, "SchedulingGated", verdictPending, transitioned},
		{"unschedulable", `{"status":{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False",
			"reason":"Unschedulable"}]}}`, "Pending", verdictPending, ""},
		// As in kubectl, a container's state overrides a gate.
		{"a container's state over a scheduling gate", `{"status":{"phase":"Pending","conditions":[{"type":"PodScheduled",
			"status":"False","reason":"SchedulingGated"}],"containerStatuses":[
			{"name":"web","state":{"waiting":{"reason":"ContainerCreating"}}}]}}`, "ContainerCreating", verdictPending, ""},
		{"init statuses out of the spec's order", `{"spec":{"initContainers":[{"name":"migrate"},{"name":"seed"}]},
			"status":{"phase":"Pending","initContainerStatuses":[
			{"name":"seed","state":{"waiting":{"reason":"PodInitializing"}}},
			{"name":"migrate","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`, "Init:CrashLoopBackOff", verdictFailing, ""},
		{"an init container's place by its spec when one has no status", `{"spec":{"initContainers":[{"name":"a"},{"name":"b"}]},
			"status":{"phase":"Pending","initContainerStatuses":[{"name":"b","state":{"running":{}}}]}}`, "Init:1/2", verdictPending, ""},
		// As its containers row is written, the last entry under a name is the container's.
		{"two statuses under one name", `{"spec":{"containers":[{"name":"api"}]},"status":{"phase":"Running",
			"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[
			{"name":"api","state":{"waiting":{"reason":"CrashLoopBackOff"}}},
			{"name":"api","ready":true,"state":{"running":{}}}]}}`, "Running", verdictOK, ""},
		{"a status the spec does not list", `{"spec":{"containers":[{"name":"api"}]},"status":{"phase":"Running",
			"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[
			{"name":"api","ready":true,"state":{"running":{}}},
			{"name":"ghost","ready":true,"restartCount":3,"state":{"running":{"startedAt":"` + created + `"}},
				"lastState":{"terminated":{"reason":"Error","exitCode":1}}}]}}`, "Running", verdictOK, ""},
		{"an init container ended with no code", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{}}}]}}`, "Init:ExitCode:0", verdictFailing, ""},
		{"a container ended with no code", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"terminated":{}}}]}}`, "ExitCode:0", verdictFailing, ""},
		{"a container out of memory", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"terminated":{"reason":"OOMKilled","exitCode":137}}}]}}`, "OOMKilled", verdictFailing, ""},
		{"no phase", `{}`, "", "", ""},
	})
}

// A status is pending only when it names a pod on its way up; any other that is not ok fails,
// so a reason no list names reads as a failure.
func TestAPodsVerdictIsFailingUnlessItsStatusIsOnItsWayUp(t *testing.T) {
	t.Parallel()

	for _, label := range []string{"Running", "Completed", "Succeeded"} {
		assert.Equal(t, verdictOK, podStatusVerdict(label), label)
	}
	for _, label := range []string{
		"CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "ErrImageNeverPull", "RegistryUnavailable",
		"ImageInspectError", "InvalidImageName", "CreateContainerConfigError", "CreateContainerError",
		"RunContainerError", "PreCreateHookError", "PreStartHookError", "PostStartHookError", "ContainerStatusUnknown",
		"StartError", "ContainerCannotRun", "OOMKilled", "Error", "DeadlineExceeded", "Evicted", "NodeLost", "Unknown",
		"Failed", "Signal:9", "ExitCode:2", "SomeReasonNoListNames",
	} {
		assert.Equal(t, verdictFailing, podStatusVerdict(label), label)
	}
	for _, label := range []string{
		"Pending", "SchedulingGated", "ContainerCreating", "PodInitializing", "Unallocated", "RestartingAllContainers",
		"NotReady", "Terminating",
	} {
		assert.Equal(t, verdictPending, podStatusVerdict(label), label)
	}
}

// A pod's time is the one on the fact its reading came from: a container's termination, its
// deletion, else its Ready condition. Its start and its creation date no reading.
func TestAPodsClusterAtIsTheTimeOnItsReading(t *testing.T) {
	t.Parallel()

	const finished = "2026-11-30T05:00:00Z"
	ready := `"conditions":[` + conditionAt("Ready", "False") + `]`
	tests := []struct {
		name string
		body string
		want string
	}{
		{"a container's termination", `{"status":{"phase":"Running",` + ready + `,"containerStatuses":[
			{"name":"web","state":{"terminated":{"exitCode":2,"finishedAt":"` + finished + `"}}}]}}`, finished},
		{"an init container's termination", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",` + ready + `,
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":1,"reason":"Error","finishedAt":"` + finished + `"}}}]}}`,
			finished},
		// The timestamp is the deletion's deadline: the request came a grace period before it.
		{"its deletion", `{"metadata":{"deletionTimestamp":"` + deleting + `","deletionGracePeriodSeconds":3600},
			"status":{"phase":"Running",` + ready + `}}`, transitioned},
		{"a deletion whose timestamp does not parse", `{"metadata":{"deletionTimestamp":"soon"},
			"status":{"phase":"Running",` + ready + `}}`, ""},
		{"a not-ready pod's Ready condition", `{"status":{"phase":"Running",` + ready + `,"containerStatuses":[
			{"name":"web","state":{"running":{"startedAt":"` + created + `"}}}]}}`, transitioned},
		// A retry keeps the time the pod stopped being ready.
		{"a retry of a pod not ready since before it", `{"status":{"phase":"Running",` + ready + `,"containerStatuses":[
			{"name":"web","state":{"running":{"startedAt":"` + finished + `"}}}]}}`, transitioned},
		// The pod may have been unready long before the crash: a waiting state carries no time.
		{"a waiting container", `{"status":{"phase":"Running",` + ready + `,"containerStatuses":[
			{"name":"web","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`, ""},
		{"a recovered container's stale termination is not its reading", `{"status":{"phase":"Running",
			"conditions":[` + conditionAt("Ready", "True") + `],"containerStatuses":[
			{"name":"a","ready":true,"state":{"running":{}}},
			{"name":"b","state":{"terminated":{"exitCode":0,"reason":"Completed","finishedAt":"` + finished + `"}}}]}}`, transitioned},
		{"no Ready condition", `{"metadata":{"creationTimestamp":"` + created + `"},"status":{"phase":"Pending","startTime":"` + created + `"}}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u := podBody(t, tt.body)
			want := int64(0)
			if tt.want != "" {
				want = ms(t, tt.want)
			}
			assert.Equal(t, want, podStatus(u.Object, conditionsOf(u)).ClusterAt)
		})
	}
}

// A relist gives a pod an older build stored its status. Its body has not moved, so only the
// position tells a watch past the row to read it again.
func TestARelistThatGivesAnOlderBuildsPodItsStatusMovesItsPosition(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	body := func() *unstructured.Unstructured {
		return podBody(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"1"},
			"status":{"phase":"Running","containerStatuses":[{"name":"web","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`)
	}
	applyAll(t, s, podKind, body())
	seq, changed := writeSeq(t, s, "p"), changedAt(t, s, "p")
	_, err := db(t, s).ExecContext(context.Background(),
		`UPDATE objects SET writer_version = 0, status_label = NULL, status_verdict = NULL`)
	require.NoError(t, err)

	relist(t, s, podKind, body())

	assert.Equal(t, [][]any{{"CrashLoopBackOff", verdictFailing}}, rowsOf(t, s, `SELECT status_label, status_verdict FROM objects`))
	assert.Greater(t, writeSeq(t, s, "p"), seq)
	assert.Equal(t, changed, changedAt(t, s, "p"), "the pod itself has not changed")
}

func TestAPodWithNoStatusYetStoresNone(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Added, jsonBody(t,
		`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"1",
			"creationTimestamp":"2026-11-30T01:00:00Z"}}`)))

	assert.Equal(t, [][]any{{nil, nil, nil, nil}},
		rowsOf(t, s, `SELECT status_label, status_verdict, status_first_seen_at, status_cluster_at FROM objects`))
}

// The worst container decides a pod's status in any order of its containers, the first in the
// list among equals.
func TestTheWorstContainerDecidesAPod(t *testing.T) {
	t.Parallel()

	creating := `{"name":"proxy","state":{"waiting":{"reason":"ContainerCreating"}}}`
	crashing := `{"name":"api","state":{"waiting":{"reason":"CrashLoopBackOff"}}}`
	pulling := `{"name":"worker","state":{"waiting":{"reason":"ImagePullBackOff"}}}`
	initializing := `{"name":"log","state":{"waiting":{"reason":"PodInitializing"}}}`
	notReady := `{"name":"cache","ready":false,"state":{"running":{}}}`
	running := `{"name":"web","ready":true,"state":{"running":{}}}`
	pod := func(ready string, statuses ...string) string {
		return `{"status":{"phase":"Running","conditions":[` + conditionAt("Ready", ready) + `],"containerStatuses":[` +
			strings.Join(statuses, ",") + `]}}`
	}
	assertStatuses(t, "v1", "Pod", []statusCase{
		{"a crash loop behind a container being created", pod("False", creating, crashing), "CrashLoopBackOff", verdictFailing, ""},
		{"a crash loop before a container being created", pod("False", crashing, creating), "CrashLoopBackOff", verdictFailing, ""},
		{"two failing, the first with a reason", pod("False", pulling, crashing), "ImagePullBackOff", verdictFailing, ""},
		{"two failing the other way", pod("False", crashing, pulling), "CrashLoopBackOff", verdictFailing, ""},
		{"two pending, the first with a reason", pod("False", creating, initializing), "ContainerCreating", verdictPending, ""},
		{"a container not ready beside one running", pod("False", running, notReady), "NotReady", verdictPending, transitioned},
		{"a container being created beside one not ready", pod("False", notReady, creating), "ContainerCreating", verdictPending, ""},
		{"a finished container beside one running", pod("True", `{"name":"job","state":{"terminated":{"reason":"Completed","exitCode":0}}}`, running),
			"Running", verdictOK, transitioned},
		{"a crash loop beside a container not ready", pod("False", notReady, crashing), "CrashLoopBackOff", verdictFailing, ""},
		// A readiness gate holds the pod though every container runs ready.
		{"every container running and the pod not ready", pod("False", running), "NotReady", verdictPending, transitioned},
		{"every container running and the pod ready", pod("True", running), "Running", verdictOK, transitioned},
	})
}

// A pod-level fact decides a pod outright, whatever its containers read.
func TestAPodLevelFactOutranksItsContainers(t *testing.T) {
	t.Parallel()

	crashing := `"containerStatuses":[{"name":"api","state":{"waiting":{"reason":"CrashLoopBackOff"}}},
		{"name":"proxy","state":{"waiting":{"reason":"ContainerCreating"}}}]`
	assertStatuses(t, "v1", "Pod", []statusCase{
		{"being deleted", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{"phase":"Running",` + crashing + `}}`,
			"Terminating", verdictPending, deleting},
		{"a pod-level reason", `{"status":{"phase":"Running","reason":"NodeLost","containerStatuses":[
			{"name":"api","ready":false,"state":{"running":{}}}]}}`, "NodeLost", verdictFailing, ""},
		{"a pod-level reason over a container's", `{"status":{"phase":"Pending","reason":"NodeLost","containerStatuses":[
			{"name":"api","state":{"waiting":{"reason":"ContainerCreating"}}}]}}`, "NodeLost", verdictFailing, ""},
		{"a pod-level reason over an init container's", `{"spec":{"initContainers":[{"name":"migrate"}]},"status":{"phase":"Pending",
			"reason":"NodeLost","initContainerStatuses":[{"name":"migrate","state":{"running":{}}}]}}`, "NodeLost", verdictFailing, ""},
		{"a native sidecar restarting in an initialized pod", `{"spec":{"initContainers":[{"name":"proxy","restartPolicy":"Always"}]},
			"status":{"phase":"Running","conditions":[{"type":"Initialized","status":"True"},` + conditionAt("Ready", "False") + `],
			"initContainerStatuses":[{"name":"proxy","started":false,"ready":false,"restartCount":1,"state":{"running":{}}}],
			"containerStatuses":[{"name":"api","ready":true,"state":{"running":{}}}]}}`, "NotReady", verdictPending, transitioned},
		{"a native sidecar crash looping in an initialized pod", `{"spec":{"initContainers":[{"name":"proxy","restartPolicy":"Always"}]},
			"status":{"phase":"Running","conditions":[{"type":"Initialized","status":"True"},` + conditionAt("Ready", "False") + `],
			"initContainerStatuses":[{"name":"proxy","started":false,"ready":false,"restartCount":4,
				"state":{"waiting":{"reason":"CrashLoopBackOff"}}}],
			"containerStatuses":[{"name":"api","ready":true,"state":{"running":{}}}]}}`, "CrashLoopBackOff", verdictFailing, ""},
		{"a crashed container before a crash looping native sidecar", `{"spec":{"initContainers":[{"name":"proxy","restartPolicy":"Always"}]},
			"status":{"phase":"Running","conditions":[{"type":"Initialized","status":"True"}],
			"initContainerStatuses":[{"name":"proxy","started":false,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}],
			"containerStatuses":[{"name":"api","state":{"terminated":{"reason":"Error","exitCode":1}}}]}}`, "Error", verdictFailing, ""},
		{"failed, by its failing container", `{"status":{"phase":"Failed","containerStatuses":[
			{"name":"proxy","state":{"terminated":{"reason":"Completed","exitCode":0}}},
			{"name":"api","state":{"terminated":{"reason":"Error","exitCode":1}}}]}}`, "Error", verdictFailing, ""},
		{"failed with no failing container", `{"status":{"phase":"Failed","containerStatuses":[
			{"name":"api","state":{"terminated":{"reason":"Completed","exitCode":0}}}]}}`, "Failed", verdictFailing, ""},
		{"succeeded with no container that completed", `{"status":{"phase":"Succeeded","containerStatuses":[
			{"name":"api","ready":true,"state":{"running":{}}}]}}`, "Succeeded", verdictOK, ""},
		{"in phase Unknown", `{"status":{"phase":"Unknown","containerStatuses":[
			{"name":"api","ready":true,"state":{"running":{}}}]}}`, "Unknown", verdictFailing, ""},
		{"finished with no termination reason", `{"status":{"phase":"Succeeded","containerStatuses":[
			{"name":"api","state":{"terminated":{"exitCode":0}}}]}}`, "Completed", verdictOK, ""},
		{"finished", `{"status":{"phase":"Succeeded","containerStatuses":[
			{"name":"api","state":{"terminated":{"reason":"Completed","exitCode":0}}},
			{"name":"proxy","ready":false,"state":{"running":{}}}]}}`, "Completed", verdictOK, ""},
		{"waiting on an init container", `{"spec":{"initContainers":[{"name":"migrate"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"migrate","state":{"running":{}}}],` + crashing + `}}`, "Init:0/1", verdictPending, ""},
	})
}

// A pod's verdict is never better than its worst regular container's, unless a pod-level fact
// decides it: every pair of the container states a pod reads, in both orders, ready or not.
func TestAPodsVerdictIsNeverBetterThanItsWorstContainers(t *testing.T) {
	t.Parallel()

	states := []string{
		`"ready":true,"state":{"running":{}}`,
		`"ready":false,"state":{"running":{}}`,
		`"state":{"waiting":{"reason":"ContainerCreating"}}`,
		`"state":{"waiting":{"reason":"PodInitializing"}}`,
		`"state":{"waiting":{"reason":"CrashLoopBackOff"}}`,
		`"state":{"waiting":{"reason":"ImagePullBackOff"}}`,
		`"state":{"terminated":{"reason":"Completed","exitCode":0}}`,
		`"state":{"terminated":{"reason":"Error","exitCode":1}}`,
		`"state":{"terminated":{"exitCode":137,"signal":9}}`,
		`"state":{}`,
	}
	severity := map[string]int{verdictFailing: 0, verdictPending: 1, verdictOK: 2, "": 3}
	for _, ready := range []string{"True", "False"} {
		for _, a := range states {
			for _, b := range states {
				body := `{"status":{"phase":"Running","conditions":[{"type":"Ready","status":"` + ready + `"}],"containerStatuses":[
					{"name":"a",` + a + `},{"name":"b",` + b + `}]}}`
				u := podBody(t, body)
				p := readPod(u.Object, conditionsOf(u))
				worst := severity[""]
				for _, c := range p.regulars {
					worst = min(worst, severity[c.status.Verdict])
				}
				assert.LessOrEqual(t, severity[p.status().Verdict], worst, body)
			}
		}
	}
}
