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

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

// kubeContainerStatusList is a pod body's status.containerStatuses or
// status.initContainerStatuses, read in one pass: each entry by the name of the container it
// describes, and the list's counts.
type kubeContainerStatusList struct {
	byName       map[string]map[string]any
	ready        int64
	total        int64
	restartCount int64
}

// kubeContainerStatuses are a pod body's two containerStatuses lists. A write reads each once,
// and its facts, its containers rows and its containers' statuses all come from
// that read.
type kubeContainerStatuses struct {
	inits, regulars kubeContainerStatusList
}

// readKubeContainerStatuses reads a pod body's status.initContainerStatuses and
// status.containerStatuses.
func readKubeContainerStatuses(pod map[string]any) kubeContainerStatuses {
	return kubeContainerStatuses{
		inits:    readKubeContainerStatusList(nestedSlice(pod, "status", "initContainerStatuses")),
		regulars: readKubeContainerStatusList(nestedSlice(pod, "status", "containerStatuses")),
	}
}

// readKubeContainerStatusList reads one containerStatuses-shaped list. An entry with no name
// counts, but no container finds it.
func readKubeContainerStatusList(list []any) kubeContainerStatusList {
	out := kubeContainerStatusList{byName: make(map[string]map[string]any, len(list)), total: int64(len(list))}
	for _, s := range list {
		m, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if name, _, _ := unstructured.NestedString(m, "name"); name != "" {
			out.byName[name] = m
		}
		if r, _, _ := unstructured.NestedBool(m, "ready"); r {
			out.ready++
		}
		if n, _, _ := unstructured.NestedInt64(m, "restartCount"); n > 0 {
			out.restartCount += n
		}
	}
	return out
}
