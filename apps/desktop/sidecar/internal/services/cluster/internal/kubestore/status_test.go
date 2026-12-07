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
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func obj(m map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: m}
}

func TestStatusPodCountsItsContainers(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"spec": map[string]any{"nodeName": "node-a"},
		"status": map[string]any{
			"phase": "Running",
			"containerStatuses": []any{
				map[string]any{"ready": false, "restartCount": int64(7)},
				map[string]any{"ready": true},
			},
		},
	})

	got := statusOf(u)

	assert.Equal(t, int64(1), got.ReadyCount.Int64)
	assert.Equal(t, int64(2), got.TotalCount.Int64)
	assert.Equal(t, int64(7), got.RestartCount.Int64)
	assert.Equal(t, "node-a", got.NodeName)
}

// The phase is status.phase as the object has it, for any kind; a kind without one, or
// with one that is not a string, has none.
func TestStatusReadsThePhaseOfEveryKind(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		apiVersion, kind string
		phase            any
		want             string
	}{
		{"v1", "Pod", "Running", "Running"},
		{"v1", "PersistentVolume", "Released", "Released"},
		{"v1", "PersistentVolumeClaim", "Bound", "Bound"},
		{"v1", "Namespace", "Terminating", "Terminating"},
		{"example.com/v1", "Backup", "Completed", "Completed"},
		{"apps/v1", "Deployment", nil, ""},
		{"example.com/v1", "Backup", map[string]any{"name": "Completed"}, ""},
	} {
		status := map[string]any{}
		if tc.phase != nil {
			status["phase"] = tc.phase
		}
		u := obj(map[string]any{"apiVersion": tc.apiVersion, "kind": tc.kind, "status": status})

		assert.Equal(t, tc.want, statusOf(u).Phase, tc.kind)
	}
}

// spec.replicas, not status.replicas: the observed count lags a scale-up, and a
// desired-3 workload must not read as scaled to zero.
func TestStatusDeploymentCountsAgainstTheDesiredReplicas(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"spec":   map[string]any{"replicas": int64(3)},
		"status": map[string]any{"readyReplicas": int64(1), "replicas": int64(1)},
	})

	got := statusOf(u)

	assert.Equal(t, int64(1), got.ReadyCount.Int64)
	assert.Equal(t, int64(3), got.TotalCount.Int64)
}

// An omitted spec.replicas is 1, the API's own default — not 0, which would read as
// scaled to zero for every workload that never set the field.
func TestStatusReplicaControllerDefaultsToOneReplica(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "apps/v1", "kind": "ReplicaSet",
		"status": map[string]any{"readyReplicas": int64(1)},
	})

	assert.Equal(t, int64(1), statusOf(u).TotalCount.Int64)
}

// Readers key on api GROUP and Kind, never Kind alone: a CRD named Pod in its own group is
// that user's kind, which has no counts.
func TestStatusReadersKeyOnTheGroupToo(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "example.com/v1", "kind": "Pod",
		"status": map[string]any{"phase": "Running", "containerStatuses": []any{map[string]any{"ready": true}}},
	})

	got := statusOf(u)

	assert.False(t, got.TotalCount.Valid)
	assert.Equal(t, "Running", got.Phase)
}

// Restarts are the sum across the app and init containers: an init container that keeps
// dying is the churn the number exists to show. Ready and total count the app's alone.
func TestStatusPodSumsTheRestartsOfItsInitContainers(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"status": map[string]any{
			"containerStatuses":     []any{map[string]any{"ready": true, "restartCount": int64(1)}},
			"initContainerStatuses": []any{map[string]any{"ready": false, "restartCount": int64(2)}},
		},
	})

	got := statusOf(u)

	assert.Equal(t, int64(1), got.ReadyCount.Int64)
	assert.Equal(t, int64(1), got.TotalCount.Int64)
	assert.Equal(t, int64(3), got.RestartCount.Int64)
}

// A server that sends something other than an object in the list must not take the
// reading down with it — the rest of the containers still count.
func TestStatusPodSkipsAContainerEntryThatIsNotAnObject(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"status": map[string]any{
			"phase":             "Running",
			"containerStatuses": []any{"not-an-object", map[string]any{"ready": true}},
		},
	})

	got := statusOf(u)

	assert.Equal(t, int64(1), got.ReadyCount.Int64)
	// The bad entry is still one of the containers the server reported.
	assert.Equal(t, int64(2), got.TotalCount.Int64)
}

// A DaemonSet counts against what the scheduler wants, not a replica count it has none of.
func TestStatusDaemonSetCountsAgainstTheDesiredNodes(t *testing.T) {
	t.Parallel()

	u := obj(map[string]any{
		"apiVersion": "apps/v1", "kind": "DaemonSet",
		"status": map[string]any{"desiredNumberScheduled": int64(3), "numberReady": int64(1)},
	})

	got := statusOf(u)

	assert.Equal(t, int64(1), got.ReadyCount.Int64)
	assert.Equal(t, int64(3), got.TotalCount.Int64)
}

// A Node counts 1 of 1 when Ready is True, so one "not ready" query spans nodes and the
// workload kinds alike.
func TestStatusNodeCountsAReadyNode(t *testing.T) {
	t.Parallel()

	node := func(ready string) *unstructured.Unstructured {
		return obj(map[string]any{
			"apiVersion": "v1", "kind": "Node",
			"status": map[string]any{"conditions": []any{
				"not-an-object",
				map[string]any{"type": "DiskPressure", "status": "True"},
				map[string]any{"type": "Ready", "status": ready},
			}},
		})
	}

	ready := statusOf(node("True"))
	assert.Equal(t, int64(1), ready.ReadyCount.Int64)
	assert.Equal(t, int64(1), ready.TotalCount.Int64)
	assert.Equal(t, int64(0), statusOf(node("False")).ReadyCount.Int64)
}

// A kind with no reader has no counts: the columns stay NULL rather than storing a zero
// that reads as "none ready".
func TestStatusAKindWithNoReaderHasNoCounts(t *testing.T) {
	t.Parallel()

	got := statusOf(obj(map[string]any{
		"apiVersion": "v1", "kind": "Namespace",
		"status": map[string]any{"phase": "Terminating"},
	}))

	assert.False(t, got.ReadyCount.Valid)
	assert.False(t, got.TotalCount.Valid)
}

// A PVC is ready exactly when it is Bound; anything else is a claim nothing is serving.
func TestStatusPVCIsReadyOnlyWhenBound(t *testing.T) {
	t.Parallel()

	claim := func(phase string) *unstructured.Unstructured {
		return obj(map[string]any{
			"apiVersion": "v1", "kind": "PersistentVolumeClaim",
			"status": map[string]any{"phase": phase},
		})
	}

	assert.Equal(t, int64(1), statusOf(claim("Bound")).ReadyCount.Int64)
	assert.Equal(t, int64(0), statusOf(claim("Pending")).ReadyCount.Int64)
}

// A Job is ready once its Complete condition is True; a failed or running one is not.
func TestStatusJobIsReadyOnceComplete(t *testing.T) {
	t.Parallel()

	job := func(conditions ...any) *unstructured.Unstructured {
		return obj(map[string]any{"apiVersion": "batch/v1", "kind": "Job",
			"status": map[string]any{"conditions": conditions}})
	}

	assert.Equal(t, int64(1), statusOf(job(map[string]any{"type": "Complete", "status": "True"})).ReadyCount.Int64)
	assert.Equal(t, int64(0), statusOf(job(map[string]any{"type": "Failed", "status": "True"})).ReadyCount.Int64)
	assert.Equal(t, int64(0), statusOf(job(map[string]any{"type": "Complete", "status": "False"})).ReadyCount.Int64)
}

// statusOf is u's reading over its own conditions, as projectObject reads it.
func statusOf(u *unstructured.Unstructured) statusReading {
	return extractStatus(u, conditionsOf(u))
}
