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

// The mode a chat's actions run under, the word on the composer's button, and
// the mode a send names so Local-Server can refuse one it no longer makes.
import type { PermissionMode } from '@/gql/graphql';
import { stricter } from '@/lib/permission-modes';
import { usePermissionModes } from '@/lib/permission-settings';

/**
 * The mode in effect: the stricter of the chat's own mode and its cluster's,
 * the cluster's alone while the chat follows it (`own` null). Local-Server
 * works it out the same way (`modeInEffect` in `agent/chat`).
 */
export const modeInEffect = (own: PermissionMode | null, cluster: PermissionMode) =>
  own === null ? cluster : stricter(own, cluster);

/**
 * The mode a send names: the mode in effect while its turn would run in the
 * sandbox, null outside it, where the button names no mode, and undefined
 * until what it depends on is known, which Send waits for.
 */
export function sentModeInEffect(
  sandboxAvailable: boolean | undefined,
  sandboxDisabled: boolean | undefined,
  own: PermissionMode | null | undefined,
  cluster: PermissionMode | undefined,
): PermissionMode | null | undefined {
  if (sandboxAvailable === undefined || sandboxDisabled === undefined) return undefined;
  if (!sandboxAvailable || sandboxDisabled) return null;
  if (own === undefined || cluster === undefined) return undefined;
  return modeInEffect(own, cluster);
}

export type ClusterMode = {
  /**
   * The mode Settings › Permissions gives the cluster: undefined until the
   * Local Server says, and while its watch reconnects, since a change made
   * meanwhile in any window would not be drawn.
   */
  clusterMode: PermissionMode | undefined;
  /** Why the settings could not be read, while they cannot. */
  readError: string | null;
  retry: () => void;
};

/** The cluster's mode: its own entry, else its target's default. */
export function useClusterMode(clusterID: string | undefined): ClusterMode {
  const { targets, readError, retry } = usePermissionModes();
  const kube = targets?.find((t) => t.target === 'Kubernetes');
  const clusterMode =
    !kube || clusterID === undefined
      ? undefined
      : (kube.accounts.find((a) => a.clusterID === clusterID)?.mode ?? kube.defaultMode);
  return { clusterMode, readError, retry };
}

/** The mode a send into a chat on clusterID names (`sentModeInEffect`), its cluster's mode read here. */
export function useSentModeInEffect(
  clusterID: string | undefined,
  sandboxAvailable: boolean | undefined,
  sandboxDisabled: boolean | undefined,
  own: PermissionMode | null | undefined,
): PermissionMode | null | undefined {
  const { clusterMode } = useClusterMode(clusterID);
  return sentModeInEffect(sandboxAvailable, sandboxDisabled, own, clusterMode);
}
