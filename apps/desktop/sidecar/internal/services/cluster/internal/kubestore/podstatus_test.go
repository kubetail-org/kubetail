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
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// podBody builds a Pod from its status, and its spec and metadata where a case needs them.
func podBody(status map[string]any, extra ...map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Pod", "status": status}}
	for _, e := range extra {
		maps.Copy(u.Object, e)
	}
	return u
}

func ready(status string) map[string]any { return map[string]any{"type": "Ready", "status": status} }

func waiting(name, reason string) map[string]any {
	return map[string]any{"name": name, "state": map[string]any{"waiting": map[string]any{"reason": reason}}}
}

func terminated(name string, fields map[string]any) map[string]any {
	return map[string]any{"name": name, "state": map[string]any{"terminated": fields}}
}

func runningReady(name string) map[string]any {
	return map[string]any{"name": name, "ready": true, "state": map[string]any{"running": map[string]any{}}}
}

// The cases every reader of a pod's status agrees on: the Pods table, the Overview's tiles
// and its Needs attention rows all draw what this returns.
func TestPodStatusReadsAPodAsKubectlDoes(t *testing.T) {
	t.Parallel()

	twoInits := map[string]any{"spec": map[string]any{"initContainers": []any{
		map[string]any{"name": "a"}, map[string]any{"name": "b"},
	}}}
	sidecarInit := map[string]any{"spec": map[string]any{"initContainers": []any{
		map[string]any{"name": "proxy", "restartPolicy": "Always"},
	}}}
	deleting := map[string]any{"metadata": map[string]any{"deletionTimestamp": "2024-01-01T00:00:00Z"}}

	cases := []struct {
		name  string
		pod   *unstructured.Unstructured
		label string
		tone  string
	}{
		{"a ready running pod", podBody(map[string]any{"phase": "Running", "conditions": []any{ready("True")}}), "Running", "ok"},
		{"a running pod not yet ready", podBody(map[string]any{"phase": "Running", "conditions": []any{ready("False")}}), "Running", "pending"},
		{"a pending pod", podBody(map[string]any{"phase": "Pending"}), "Pending", "pending"},
		{"a finished pod", podBody(map[string]any{"phase": "Succeeded"}), "Succeeded", "ok"},
		{"a pod in phase Failed, whatever its reason", podBody(map[string]any{"phase": "Failed", "reason": "DeadlineExceeded"}), "DeadlineExceeded", "failing"},
		{"an evicted pod", podBody(map[string]any{"phase": "Failed", "reason": "Evicted"}), "Evicted", "failing"},
		{"a crash-looping container", podBody(map[string]any{
			"phase": "Running", "containerStatuses": []any{waiting("app", "CrashLoopBackOff")},
		}), "CrashLoopBackOff", "failing"},
		{"an image that will not pull", podBody(map[string]any{
			"phase": "Pending", "containerStatuses": []any{waiting("app", "ImagePullBackOff")},
		}), "ImagePullBackOff", "failing"},
		{"a container being created", podBody(map[string]any{
			"phase": "Pending", "containerStatuses": []any{waiting("app", "ContainerCreating")},
		}), "ContainerCreating", "pending"},
		{"a container killed by a signal", podBody(map[string]any{
			"phase": "Running", "containerStatuses": []any{terminated("app", map[string]any{"signal": int64(9)})},
		}), "Signal:9", "failing"},
		{"a container that exited non-zero", podBody(map[string]any{
			"phase": "Running", "containerStatuses": []any{terminated("app", map[string]any{"exitCode": int64(2)})},
		}), "ExitCode:2", "failing"},
		{"the last container's reason wins", podBody(map[string]any{
			"phase": "Running", "containerStatuses": []any{waiting("a", "CrashLoopBackOff"), waiting("b", "ContainerCreating")},
		}), "CrashLoopBackOff", "failing"},
		{"an OOM-killed container", podBody(map[string]any{
			"phase": "Running", "containerStatuses": []any{terminated("app", map[string]any{"reason": "OOMKilled", "exitCode": int64(137)})},
		}), "OOMKilled", "failing"},
		{"the first init container still running", podBody(map[string]any{
			"phase": "Pending", "initContainerStatuses": []any{runningReady("a"), map[string]any{"name": "b"}},
		}, twoInits), "Init:0/2", "pending"},
		{"the second init container waiting to start", podBody(map[string]any{
			"phase": "Pending", "initContainerStatuses": []any{
				terminated("a", map[string]any{"exitCode": int64(0), "reason": "Completed"}),
				waiting("b", "PodInitializing"),
			},
		}, twoInits), "Init:1/2", "pending"},
		{"an init container that failed", podBody(map[string]any{
			"phase": "Pending", "initContainerStatuses": []any{terminated("a", map[string]any{"reason": "Error", "exitCode": int64(1)})},
		}, twoInits), "Init:Error", "failing"},
		{"an init container killed by a signal", podBody(map[string]any{
			"phase": "Pending", "initContainerStatuses": []any{terminated("a", map[string]any{"signal": int64(9), "exitCode": int64(137)})},
		}, twoInits), "Init:Signal:9", "failing"},
		{"an init container that exited non-zero", podBody(map[string]any{
			"phase": "Pending", "initContainerStatuses": []any{terminated("a", map[string]any{"exitCode": int64(3)})},
		}, twoInits), "Init:ExitCode:3", "failing"},
		{"an init container that cannot pull", podBody(map[string]any{
			"phase": "Pending", "initContainerStatuses": []any{waiting("a", "ErrImagePull")},
		}, twoInits), "Init:ErrImagePull", "failing"},
		{"a native sidecar that started does not hold the pod in init", podBody(map[string]any{
			"phase": "Running", "conditions": []any{ready("True")},
			"initContainerStatuses": []any{map[string]any{"name": "proxy", "started": true, "state": map[string]any{"running": map[string]any{}}}},
			"containerStatuses":     []any{runningReady("app")},
		}, sidecarInit), "Running", "ok"},
		{"a native sidecar not yet started holds the pod in init", podBody(map[string]any{
			"phase":                 "Pending",
			"initContainerStatuses": []any{map[string]any{"name": "proxy", "started": false, "state": map[string]any{"running": map[string]any{}}}},
		}, sidecarInit), "Init:0/1", "pending"},
		{"an init container that started, and is no native sidecar, holds the pod in init", podBody(map[string]any{
			"phase":                 "Pending",
			"initContainerStatuses": []any{map[string]any{"name": "a", "started": true, "state": map[string]any{"running": map[string]any{}}}},
		}, twoInits), "Init:0/2", "pending"},
		{"a stale Completed under a recovered ready pod", podBody(map[string]any{
			"phase": "Running", "conditions": []any{ready("True")},
			"containerStatuses": []any{runningReady("app"), terminated("job", map[string]any{"reason": "Completed", "exitCode": int64(0)})},
		}), "Running", "ok"},
		{"a stale Completed under a recovered pod not ready", podBody(map[string]any{
			"phase": "Running", "conditions": []any{ready("False")},
			"containerStatuses": []any{runningReady("app"), terminated("job", map[string]any{"reason": "Completed", "exitCode": int64(0)})},
		}), "NotReady", "pending"},
		{"a pod being deleted", podBody(map[string]any{"phase": "Running", "conditions": []any{ready("True")}}, deleting), "Terminating", "pending"},
		{"a pod on a lost node", podBody(map[string]any{"phase": "Running", "reason": "NodeLost"}, deleting), "Unknown", "pending"},
		{"a finished pod being deleted keeps its phase", podBody(map[string]any{"phase": "Succeeded"}, deleting), "Succeeded", "ok"},
		{"an init container that ended with no code", podBody(map[string]any{
			"phase": "Pending", "initContainerStatuses": []any{terminated("a", map[string]any{})},
		}, twoInits), "Init:ExitCode:0", "failing"},
		{"init containers counted off their statuses when the spec lists none", podBody(map[string]any{
			"phase": "Pending", "initContainerStatuses": []any{map[string]any{"name": "setup", "state": map[string]any{}}},
		}), "Init:0/1", "pending"},
		{"a container that ended with no code", podBody(map[string]any{
			"phase": "Running", "containerStatuses": []any{terminated("app", map[string]any{})},
		}), "ExitCode:0", "failing"},
		{"a body with no status", podBody(map[string]any{}), "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			label, tone := podStatus(c.pod)
			assert.Equal(t, c.label, label)
			assert.Equal(t, c.tone, tone)
		})
	}
}

// A tone is read off the label, an init container's included.
func TestPodStatusToneReadsTheLabel(t *testing.T) {
	t.Parallel()

	for label, tone := range map[string]string{
		"Running": "ok", "Completed": "ok", "Succeeded": "ok",
		"CrashLoopBackOff": "failing", "ImagePullBackOff": "failing", "Init:Error": "failing",
		"Init:Signal:9": "failing", "ExitCode:2": "failing", "Evicted": "failing",
		"Pending": "pending", "ContainerCreating": "pending", "Init:0/2": "pending",
		"Terminating": "pending", "NotReady": "pending", "Unknown": "pending",
	} {
		assert.Equal(t, tone, labelTone(label), label)
	}
}
