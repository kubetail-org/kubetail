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

// What Dashboard → Overview shows, from the one value the sidecar counts. Every number comes
// from that value, so a tile and the card behind it cannot disagree. `useOverview` is the
// one hook the page reads.
import { useMemo } from 'react';

import { useActiveCluster } from '@/lib/active-cluster';
import { objectStatus } from '@/lib/cluster-cached-data-objects';
import { useClusterCachedDataOverviewStateWatch } from '@/lib/cluster-cached-data-overview';
import type { ClusterCachedDataOverview } from '@/lib/cluster-cached-data-overview';
import { cacheCatchingUp } from '@/lib/cluster-health';
import type { StatusTone } from '@/lib/cluster-health';

export const PODS = { apiVersion: 'v1', resource: 'pods' };

export type NodeCounts = { ready: number; total: number };

// Pods in scope, Succeeded ones left out: a finished Job's pod is not "not running".
export type PodCounts = { running: number; failing: number; pending: number; total: number };

// A failing or pending pod, with when its problem began (NaN when it carries no time).
export type ProblemPod = {
  uid: string;
  name: string;
  namespace: string;
  ownerKind: string;
  ownerName: string;
  status: { label: string; tone: StatusTone };
  sinceMs: number;
};

export type PodSummary = { counts: PodCounts; problems: ProblemPod[] };

export type NamespaceRow = { name: string; workloads: number; pods: number };

export type Warning = ClusterCachedDataOverview['warnings'][number];

// The warnings in scope seen in the last hour: how many, and the newest of them.
export type Warnings = { count: number; rows: Warning[] };

// Each section's data, or undefined until the value lands.
export type Overview = {
  // Whether the cluster has a synced cache to read.
  active: boolean;
  // Whether that cache is still catching up with the cluster, so the sections may be short.
  syncing: boolean;
  nodes?: NodeCounts;
  pods?: PodSummary;
  namespaces?: NamespaceRow[];
  warnings?: Warnings;
};

// "Pod · Deployment worker", or "Pod" for a pod no workload owns.
export function podOwnerLine(ownerKind: string, ownerName: string): string {
  return ownerKind ? `Pod · ${ownerKind} ${ownerName}` : 'Pod';
}

function problemPod({ status, since, ...pod }: ClusterCachedDataOverview['problemPods'][number]): ProblemPod {
  return {
    ...pod,
    // A problem pod always carries a status.
    status: objectStatus(status)!,
    sinceMs: since ? Date.parse(since) : Number.NaN,
  };
}

// The Overview's sections under the namespace scope.
export function useOverview(): Overview {
  const { cluster } = useActiveCluster();
  const { active, overview } = useClusterCachedDataOverviewStateWatch();
  return useMemo(() => {
    const syncing = active && cluster !== undefined && cacheCatchingUp(cluster);
    if (!overview) return { active, syncing };
    return {
      active,
      syncing,
      nodes: overview.nodes,
      pods: { counts: overview.pods, problems: overview.problemPods.map(problemPod) },
      namespaces: overview.namespaces,
      warnings: { count: overview.warningCount, rows: overview.warnings },
    };
  }, [active, cluster, overview]);
}
