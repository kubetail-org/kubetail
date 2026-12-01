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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/watch"
)

// podBody decodes a body written as JSON, as client-go decodes one: its numbers are int64.
func podBody(t testing.TB, body string) *unstructured.Unstructured {
	t.Helper()
	var obj map[string]any
	require.NoError(t, utiljson.Unmarshal([]byte(body), &obj))
	return &unstructured.Unstructured{Object: obj}
}

func TestAPodsStatusIsReadAsKubectlPrintsIt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		body  string
		label string
		tone  string
	}{
		{"running and ready", `{"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}}`, "Running", verdictOK},
		{"running but not ready", `{"status":{"phase":"Running","conditions":[{"type":"Ready","status":"False"}]}}`, "Running", verdictPending},
		{"failed whatever its reason", `{"status":{"phase":"Failed","reason":"DeadlineExceeded"}}`, "DeadlineExceeded", verdictFailing},
		{"evicted", `{"status":{"phase":"Failed","reason":"Evicted"}}`, "Evicted", verdictFailing},
		{"succeeded", `{"status":{"phase":"Succeeded"}}`, "Succeeded", verdictOK},
		{"pending", `{"status":{"phase":"Pending"}}`, "Pending", verdictPending},
		{"crash looping", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`, "CrashLoopBackOff", verdictFailing},
		{"pulling an image that is not there", `{"status":{"phase":"Pending","containerStatuses":[
			{"name":"web","state":{"waiting":{"reason":"ImagePullBackOff"}}}]}}`, "ImagePullBackOff", verdictFailing},
		{"creating a container", `{"status":{"phase":"Pending","containerStatuses":[
			{"name":"web","state":{"waiting":{"reason":"ContainerCreating"}}}]}}`, "ContainerCreating", verdictPending},
		{"a container exited with a code", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"terminated":{"exitCode":2}}}]}}`, "ExitCode:2", verdictFailing},
		{"a container killed by a signal", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"terminated":{"exitCode":137,"signal":9}}}]}}`, "Signal:9", verdictFailing},
		{"the last container wins", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"a","state":{"waiting":{"reason":"ContainerCreating"}}},
			{"name":"b","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`, "ContainerCreating", verdictPending},
		{"initializing", `{"spec":{"initContainers":[{"name":"a"},{"name":"b"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":0}}},
			{"name":"b","state":{"running":{}}}]}}`, "Init:1/2", verdictPending},
		{"an init container failing", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":1,"reason":"Error"}}}]}}`, "Init:Error", verdictFailing},
		{"an init container killed by a signal", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":137,"signal":9}}}]}}`, "Init:Signal:9", verdictFailing},
		{"an init container waiting", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"waiting":{"reason":"ErrImagePull"}}}]}}`, "Init:ErrImagePull", verdictFailing},
		{"a started native sidecar does not hold the pod", `{"spec":{"initContainers":[{"name":"proxy","restartPolicy":"Always"}]},
			"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"},{"type":"Initialized","status":"True"}],
			"initContainerStatuses":[{"name":"proxy","started":true,"state":{"running":{}}}],
			"containerStatuses":[{"name":"web","ready":true,"state":{"running":{}}}]}}`, "Running", verdictOK},
		{"a stale Completed under a recovered container", `{"status":{"phase":"Running",
			"conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[
			{"name":"a","ready":true,"state":{"running":{}}},
			{"name":"b","state":{"terminated":{"exitCode":0,"reason":"Completed"}}}]}}`, "Running", verdictOK},
		{"a stale Completed that is not ready", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"a","ready":true,"state":{"running":{}}},
			{"name":"b","state":{"terminated":{"exitCode":0,"reason":"Completed"}}}]}}`, "NotReady", verdictPending},
		{"terminating", `{"metadata":{"deletionTimestamp":"2026-11-30T00:00:00Z"},"status":{"phase":"Running"}}`, "Terminating", verdictPending},
		{"a finished pod being deleted keeps its phase", `{"metadata":{"deletionTimestamp":"2026-11-30T00:00:00Z"},"status":{"phase":"Succeeded"}}`, "Succeeded", verdictOK},
		{"on a lost node", `{"metadata":{"deletionTimestamp":"2026-11-30T00:00:00Z"},"status":{"phase":"Running","reason":"NodeLost"}}`, "Unknown", verdictPending},
		{"init containers counted off their statuses when the spec lists none", `{"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"setup","state":{}}]}}`, "Init:0/1", verdictPending},
		{"an init container ended with no code", `{"spec":{"initContainers":[{"name":"a"}]},"status":{"phase":"Pending",
			"initContainerStatuses":[{"name":"a","state":{"terminated":{}}}]}}`, "Init:ExitCode:0", verdictFailing},
		{"a container ended with no code", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"terminated":{}}}]}}`, "ExitCode:0", verdictFailing},
		{"a container out of memory", `{"status":{"phase":"Running","containerStatuses":[
			{"name":"web","state":{"terminated":{"reason":"OOMKilled","exitCode":137}}}]}}`, "OOMKilled", verdictFailing},
		{"no phase", `{}`, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u := podBody(t, tt.body)
			label, tone := readPodStatus(u.Object, conditionsOf(u))
			assert.Equal(t, tt.label, label)
			assert.Equal(t, tt.tone, tone)
		})
	}
}

func TestAPodsToneIsItsStatusTone(t *testing.T) {
	t.Parallel()

	for _, label := range []string{"Running", "Completed", "Succeeded"} {
		assert.Equal(t, verdictOK, podStatusVerdict(label), label)
	}
	for _, label := range []string{"CrashLoopBackOff", "ImagePullBackOff", "Init:Error", "Init:Signal:9", "ExitCode:2", "Evicted"} {
		assert.Equal(t, verdictFailing, podStatusVerdict(label), label)
	}
	for _, label := range []string{"Pending", "ContainerCreating", "Init:0/2", "Terminating", "NotReady", "Unknown"} {
		assert.Equal(t, verdictPending, podStatusVerdict(label), label)
	}
}

func TestAPodsStatusChangedAtIsItsReadyConditionsThenItsStartThenItsCreation(t *testing.T) {
	t.Parallel()

	ms := func(s string) int64 {
		at, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return at.UnixMilli()
	}
	tests := []struct {
		name string
		body string
		want int64
	}{
		{"the Ready condition's transition", `{"metadata":{"creationTimestamp":"2026-11-30T01:00:00Z"},
			"status":{"startTime":"2026-11-30T02:00:00Z","conditions":[{"type":"Ready","status":"False","lastTransitionTime":"2026-11-30T03:00:00Z"}]}}`,
			ms("2026-11-30T03:00:00Z")},
		{"the start", `{"metadata":{"creationTimestamp":"2026-11-30T01:00:00Z"},"status":{"startTime":"2026-11-30T02:00:00Z"}}`,
			ms("2026-11-30T02:00:00Z")},
		{"the creation", `{"metadata":{"creationTimestamp":"2026-11-30T01:00:00Z"}}`, ms("2026-11-30T01:00:00Z")},
		{"no time at all", `{}`, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u := podBody(t, tt.body)
			assert.Equal(t, tt.want, statusChangedAt(u, conditionsOf(u)))
		})
	}
}

func TestAStoredPodCarriesItsStatusAndNoOtherKindDoes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	crashing := podBody(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"1"},
		"status":{"phase":"Running","startTime":"2026-11-30T02:00:00Z","containerStatuses":[{"name":"web","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, crashing))
	require.NoError(t, s.ApplyChange(ctx, deploymentKind, watch.Added, podBody(t,
		`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"uid":"d","name":"web","namespace":"shop","resourceVersion":"1"},"status":{}}`)))

	rows := rowsOf(t, s, `SELECT uid, status_reason, status_verdict, status_changed_at FROM objects ORDER BY uid`)
	assert.Equal(t, [][]any{
		{"d", nil, nil, nil},
		{"p", "CrashLoopBackOff", verdictFailing, time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC).UnixMilli()},
	}, rows)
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
		`UPDATE objects SET writer_version = 0, status_reason = NULL, status_verdict = NULL`)
	require.NoError(t, err)

	relist(t, s, podKind, body())

	assert.Equal(t, [][]any{{"CrashLoopBackOff", verdictFailing}}, rowsOf(t, s, `SELECT status_reason, status_verdict FROM objects`))
	assert.Greater(t, writeSeq(t, s, "p"), seq)
	assert.Equal(t, changed, changedAt(t, s, "p"), "the pod itself has not changed")
}

func TestAPodWithNoStatusYetStoresNone(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Added, podBody(t,
		`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"1",
			"creationTimestamp":"2026-11-30T01:00:00Z"}}`)))

	assert.Equal(t, [][]any{{nil, nil, nil}}, rowsOf(t, s, `SELECT status_reason, status_verdict, status_changed_at FROM objects`))
}

func TestAPodUpdatedWithNoTimeKeepsItsCreationAsItsStatusChangedAt(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, podBody(t,
		`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"1",
			"creationTimestamp":"2026-11-30T01:00:00Z"},"status":{"phase":"Pending"}}`)))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, podBody(t,
		`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"2"},
			"status":{"phase":"Pending","reason":"Unschedulable"}}`)))

	assert.Equal(t, [][]any{{"Unschedulable", time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC).UnixMilli()}},
		rowsOf(t, s, `SELECT status_reason, status_changed_at FROM objects`))

	// A pod whose status goes away keeps no time, whatever its creation.
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, podBody(t,
		`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"3"}}`)))

	assert.Equal(t, [][]any{{nil, nil}}, rowsOf(t, s, `SELECT status_reason, status_changed_at FROM objects`))
}

func TestAnOwnerRefCarriesTheOwnersKind(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Added,
		podWith("uid-1", []any{owner("o-1", true)}, nil)))

	assert.Equal(t, [][]any{{"o-1", "ReplicaSet"}}, rowsOf(t, s, `SELECT owner_uid, owner_kind FROM owner_refs`))
}
