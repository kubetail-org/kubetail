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
	"k8s.io/apimachinery/pkg/watch"
)

// containerStatuses is each container's status in a pod body, as label/verdict by name.
func containerStatuses(t *testing.T, body string) map[string][2]string {
	t.Helper()
	u := podBody(t, body)
	out := map[string][2]string{}
	for _, c := range readPod(u.Object, conditionsOf(u)).containers() {
		out[c.name] = [2]string{c.status.Label, c.status.Verdict}
	}
	return out
}

// Each container reads the words a pod's status uses, with no Init: prefix.
func TestEachContainerReadsItsOwnStatus(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name, status, label, verdict string
	}{
		{"running and ready", `{"name":"c","ready":true,"state":{"running":{}}}`, "Running", verdictOK},
		{"running, not ready", `{"name":"c","ready":false,"state":{"running":{}}}`, "NotReady", verdictPending},
		{"being created", `{"name":"c","state":{"waiting":{"reason":"ContainerCreating"}}}`, "ContainerCreating", verdictPending},
		{"waiting on its pod's init", `{"name":"c","state":{"waiting":{"reason":"PodInitializing"}}}`, "PodInitializing", verdictPending},
		{"crash looping", `{"name":"c","state":{"waiting":{"reason":"CrashLoopBackOff"}}}`, "CrashLoopBackOff", verdictFailing},
		{"an image that will not pull", `{"name":"c","state":{"waiting":{"reason":"ImagePullBackOff"}}}`, "ImagePullBackOff", verdictFailing},
		{"ended cleanly", `{"name":"c","state":{"terminated":{"reason":"Completed","exitCode":0}}}`, "Completed", verdictOK},
		{"ended badly", `{"name":"c","state":{"terminated":{"reason":"Error","exitCode":1}}}`, "Error", verdictFailing},
		{"out of memory", `{"name":"c","state":{"terminated":{"reason":"OOMKilled","exitCode":137}}}`, "OOMKilled", verdictFailing},
		{"ended cleanly with no reason", `{"name":"c","state":{"terminated":{"exitCode":0}}}`, "Completed", verdictOK},
		{"ended with a code", `{"name":"c","state":{"terminated":{"exitCode":3}}}`, "ExitCode:3", verdictFailing},
		{"killed by a signal", `{"name":"c","state":{"terminated":{"exitCode":137,"signal":9}}}`, "Signal:9", verdictFailing},
		{"no state yet", `{"name":"c","state":{}}`, "", ""},
		{"waiting for no reason", `{"name":"c","state":{"waiting":{}}}`, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := containerStatuses(t, `{"spec":{"containers":[{"name":"c"}]},"status":{"phase":"Running","containerStatuses":[`+c.status+`]}}`)
			assert.Equal(t, [2]string{c.label, c.verdict}, got["c"])
		})
	}
}

// An init container reads as a regular one does. One that ran to the end reads Completed,
// and one that runs reads Running, since only a native sidecar can be ready.
func TestAnInitContainerReadsItsOwnStatus(t *testing.T) {
	t.Parallel()

	got := containerStatuses(t, `{"spec":{"initContainers":[{"name":"migrate"},{"name":"seed"},{"name":"wait"},
		{"name":"proxy","restartPolicy":"Always"},{"name":"mesh","restartPolicy":"Always"}]},
		"status":{"phase":"Pending","initContainerStatuses":[
		{"name":"migrate","state":{"terminated":{"exitCode":0}}},
		{"name":"seed","state":{"terminated":{"reason":"Error","exitCode":1}}},
		{"name":"wait","ready":false,"state":{"running":{}}},
		{"name":"proxy","ready":false,"started":true,"state":{"running":{}}},
		{"name":"mesh","ready":true,"started":true,"state":{"running":{}}}]}}`)

	assert.Equal(t, map[string][2]string{
		"migrate": {"Completed", verdictOK},
		"seed":    {"Error", verdictFailing},
		"wait":    {"Running", verdictOK},
		"proxy":   {"NotReady", verdictPending},
		"mesh":    {"Running", verdictOK},
	}, got)
}

// Each container row stores its status; a container the body has no status for stores none.
func TestEachContainerRowStoresItsStatus(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	require.NoError(t, s.ApplyChange(context.Background(), podKind, watch.Added, jsonBody(t,
		`{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"1"},
		"spec":{"containers":[{"name":"proxy"},{"name":"api"},{"name":"log"}]},"status":{"phase":"Pending","containerStatuses":[
		{"name":"proxy","state":{"waiting":{"reason":"ContainerCreating"}}},
		{"name":"api","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`)))

	assert.Equal(t, [][]any{
		{"proxy", "ContainerCreating", verdictPending, nil},
		{"api", "CrashLoopBackOff", verdictFailing, nil},
		{"log", nil, nil, nil},
	}, rowsOf(t, s, `SELECT name, status_label, status_verdict, status_expires_at FROM containers ORDER BY position`))
}
