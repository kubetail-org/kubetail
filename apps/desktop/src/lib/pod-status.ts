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

// A pod's body, as the pod's columns and its detail read it. Its status the sidecar reads
// when it stores the pod (`ClusterCachedDataObject.status`).
type ContainerState = {
  waiting?: { reason?: string };
  terminated?: { reason?: string; exitCode?: number; signal?: number; finishedAt?: string };
  running?: unknown;
};

export type ContainerStatus = {
  name?: string;
  ready?: boolean;
  started?: boolean;
  restartCount?: number;
  state?: ContainerState;
  lastState?: ContainerState;
};

type Resources = { requests?: { cpu?: string; memory?: string }; limits?: { cpu?: string; memory?: string } };

export type ContainerSpec = { name?: string; image?: string; resources?: Resources };

export type PodBody = {
  metadata?: { deletionTimestamp?: string };
  spec?: {
    nodeName?: string;
    serviceAccountName?: string;
    priorityClassName?: string;
    containers?: ContainerSpec[];
    initContainers?: (ContainerSpec & { restartPolicy?: string })[];
  };
  status?: {
    phase?: string;
    reason?: string;
    podIP?: string;
    hostIP?: string;
    qosClass?: string;
    startTime?: string;
    conditions?: { type?: string; status?: string; lastTransitionTime?: string }[];
    containerStatuses?: ContainerStatus[];
    initContainerStatuses?: ContainerStatus[];
  };
};
