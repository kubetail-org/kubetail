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
		{"the last container wins", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"a","state":{"waiting":{"reason":"ContainerCreating"}}},
			{"name":"b","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`, "ContainerCreating", verdictPending, ""},
		{"initializing", `{"spec":{"initContainers":[{"name":"a"},{"name":"b"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":0}}},
			{"name":"b","state":{"running":{}}}]}}`, "Init:1/2", verdictPending, ""},
		{"an init container failing", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":1,"reason":"Error"}}}]}}`, "Init:Error", verdictFailing, ""},
		{"an init container killed by a signal", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":137,"signal":9}}}]}}`, "Init:Signal:9", verdictFailing, ""},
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
		{"init containers counted off their statuses when the spec lists none", `{"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"setup","state":{}}]}}`, "Init:0/1", verdictPending, ""},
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
		"Failed", "Init:Error", "Init:StartError", "Init:CrashLoopBackOff", "Init:Signal:9", "Init:ExitCode:1",
		"Signal:9", "ExitCode:2", "Init:", "Init:1/", "Init:a/2", "SomeReasonNoListNames",
	} {
		assert.Equal(t, verdictFailing, podStatusVerdict(label), label)
	}
	for _, label := range []string{
		"Pending", "SchedulingGated", "ContainerCreating", "PodInitializing", "Unallocated", "RestartingAllContainers",
		"NotReady", "Terminating", "Init:0/2", "Init:ContainerCreating", "Init:PodInitializing",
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
			u := jsonBody(t, tt.body)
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
		return jsonBody(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"1"},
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
