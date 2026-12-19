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

// The window's cluster. Source of truth is the `cluster` URL search param on `_app`, the
// record's `ClusterID` (per-window, deep-linkable; see
// docs/adr/2026-08-09-url-params-as-window-state.md). With no param the window reads the
// default, which `useFixWindowCluster` then writes. Frontend view-scope only: never
// rewrites the kubeconfig's current-context.
import { useNavigate, useSearch } from '@tanstack/react-router';
import { useEffect, useMemo } from 'react';

import { useClusterWrites } from '@/lib/cluster-writes';
import { useClusters } from '@/lib/clusters';
import type { Cluster } from '@/lib/clusters';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import { isSwitchable, switchStanding, useKubeConfig } from '@/lib/kube-config';

// What the window waits on, or that it is ready. Each view switches on it, so no state
// waits without saying so.
export type ClusterStanding =
  | 'connecting'
  | 'ready'
  | 'disabled'
  | 'not-from-kubeconfig'
  | 'context-gone'
  | 'checking'
  | 'unreadable'
  | 'gone'
  | 'unsettled'
  | 'none-selected'
  | 'no-clusters';

export type ActiveCluster = {
  // The record, once the list holds it; a held row through a reconnect or an unread update.
  cluster: Cluster | undefined;
  // `cluster`'s id: what everything that writes, subscribes or acts reads.
  clusterID: string | undefined;
  // `clusterID`/`cacheID` are stable primitives (safe subscription keys); `active` is true
  // only when both resolve: a never-synced or paused cluster has no active cache, so its
  // data watches stay paused.
  cacheID: string | undefined;
  active: boolean;
  // The param, else `clusterID`: the ID before its record arrives, for views that only
  // filter what they show. It may yet prove absent.
  scopeID: string | undefined;
  // Whether `scopeID` can be filtered on: it is set, or a settled list says the window has
  // no cluster. A list that is not settled may hold a stale row of the default.
  known: boolean;
  // The clusters watch's phase.
  phase: SubscriptionPhase;
  standing: ClusterStanding;
  // What a turn waits on: the record is ready on a live list. A held row says what the
  // cluster was, not what it is.
  ready: boolean;
  // Writes the param, leaving the rest of the window's scope alone.
  setCluster: (id: string) => void;
};

export function useActiveCluster(): ActiveCluster {
  // `strict: false`: read the merged search of whatever `_app` descendant renders this.
  const { cluster: param } = useSearch({ strict: false });
  const navigate = useNavigate();
  const { clusters, phase, settled, absent, unread } = useClusters();
  const defaultID = useKubeConfig().kubeConfig?.defaultClusterID || undefined;

  const id = param ?? defaultID;
  const cluster = useMemo(() => (id === undefined ? undefined : clusters?.find((c) => c.id === id)), [clusters, id]);

  let standing: ClusterStanding;
  if (clusters === null) standing = 'connecting';
  else if (id === undefined) {
    if (phase !== 'live') standing = 'connecting';
    else if (!settled) standing = 'unsettled';
    else standing = clusters.some(isSwitchable) ? 'none-selected' : 'no-clusters';
  } else if (unread(id)) standing = 'unreadable';
  else if (cluster) standing = switchStanding(cluster);
  else standing = absent(id) ? 'gone' : 'connecting';

  const clusterID = cluster?.id;
  const cacheID = cluster?.activeCache?.id;
  const scopeID = param ?? clusterID;

  // Leaves `chat` alone: the out-of-scope notice's "Switch to it" follows a chat to its
  // cluster through this. The picker, whose switch closes the chat, navigates itself.
  const setCluster = (next: string) => {
    void navigate({ to: '.', search: (prev) => ({ ...prev, cluster: next }) });
  };

  return {
    cluster,
    clusterID,
    cacheID,
    active: !!(clusterID && cacheID),
    scopeID,
    known: scopeID !== undefined || settled,
    phase,
    standing,
    ready: standing === 'ready' && phase === 'live',
    setCluster,
  };
}

// Fixes the window's cluster in the `cluster` param, so a later change to the default moves
// no open window. It writes only from a settled list that shows the window's cluster writes: the default with no param, the
// default in place of an absent param, or no param when there is no default. A param whose
// record is held stays, however that record reads. Replaces the history entry: it is not a
// move the user made, so Back must not undo it. Called once per window, by `AppLayout`.
export function useFixWindowCluster() {
  const { cluster: param } = useSearch({ strict: false });
  const navigate = useNavigate();
  const { settled, absent } = useClusters();
  const writesSettled = useClusterWrites().settled;
  const defaultID = useKubeConfig().kubeConfig?.defaultClusterID || undefined;

  useEffect(() => {
    if (!settled || !writesSettled) return;
    if (param === undefined ? defaultID === undefined : !absent(param)) return;
    void navigate({ to: '.', search: (prev) => ({ ...prev, cluster: defaultID }), replace: true });
  }, [param, defaultID, settled, writesSettled, absent, navigate]);
}
