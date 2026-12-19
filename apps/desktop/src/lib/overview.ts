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

// What Dashboard → Overview shows, from the one value Local-Server reads for it. Every number
// comes from here, so a tile and the card behind it cannot disagree.
import { useMemo } from 'react';

import { useActiveCluster } from '@/lib/active-cluster';
import { statusVerdict } from '@/lib/cluster-cached-data-objects';
import type { ObjectStatus } from '@/lib/cluster-cached-data-objects';
import { useClusterCachedDataOverviewStateWatch } from '@/lib/cluster-cached-data-overview';
import type { ClusterCachedDataOverview } from '@/lib/cluster-cached-data-overview';
import { cacheCatchingUp } from '@/lib/cluster-health';
import { snapshotState } from '@/lib/graphql/use-folded-subscription';
import { useNamespaceScope } from '@/lib/namespace-scope';

export type NodeCounts = ClusterCachedDataOverview['nodes'];

// Pods in scope with a status, Succeeded ones left out: a finished Job's pod is not "not running".
export type PodCounts = ClusterCachedDataOverview['pods'];

// A failing or pending pod, with when its problem began.
export type ProblemPod = {
  uid: string;
  name: string;
  namespace: string;
  // The workload that owns the pod, empty for none.
  ownerKind: string;
  ownerName: string;
  status: ObjectStatus;
  // The earlier of the cluster's time on the reading and the cache's first sight of it; NaN
  // for a pod with neither. sinceSeen says it is the first sight, which the problem may predate.
  sinceMs: number;
  sinceSeen: boolean;
};

export type NamespaceRow = ClusterCachedDataOverview['namespaces'][number];

export type Warning = ClusterCachedDataOverview['warnings'][number];

// Each section's data, or undefined until the first value. A list holds the first few rows, and
// its count is the total beside it.
export type Overview = {
  // Whether the cluster has a synced cache to read.
  active: boolean;
  // Whether that cache is still catching up with the cluster, so the sections may be short.
  syncing: boolean;
  // Whether the sections are current, not a reading held through a replay.
  live: boolean;
  // Whether the watch was refused before its first value: the sections are not coming.
  failed: boolean;
  nodes?: NodeCounts;
  pods?: PodCounts;
  // The first few failing and pending pods, and how many there are.
  problems?: { count: number; rows: ProblemPod[] };
  // The namespaces in scope, the busiest first, and the workloads in all of them.
  namespaces?: { count: number; workloads: number; rows: NamespaceRow[] };
  // Warnings in scope seen in the last hour, newest first.
  warnings?: { count: number; rows: Warning[] };
};

const WORKLOAD_KINDS = new Set(['Deployment', 'ReplicaSet', 'StatefulSet', 'DaemonSet', 'Job', 'CronJob']);

// "Pod · Deployment worker" for a workload; an owner of another kind as the Pods table writes it
// ("Pod · node/kind-control-plane"); "Pod" with none.
export function podOwnerLine({ ownerKind, ownerName }: ProblemPod): string {
  if (!ownerKind) return 'Pod';
  return WORKLOAD_KINDS.has(ownerKind)
    ? `Pod · ${ownerKind} ${ownerName}`
    : `Pod · ${ownerKind.toLowerCase()}/${ownerName}`;
}

// When a problem began, as the dashboard dates it: the cluster's time when it is the earlier.
function since(
  status: ClusterCachedDataOverview['problemPods'][number]['status'],
): Pick<ProblemPod, 'sinceMs' | 'sinceSeen'> {
  const cluster = status.clusterAt ? Date.parse(status.clusterAt) : Number.NaN;
  const seen = status.firstSeenAt ? Date.parse(status.firstSeenAt) : Number.NaN;
  if (!Number.isNaN(cluster) && (Number.isNaN(seen) || cluster < seen)) return { sinceMs: cluster, sinceSeen: false };
  return { sinceMs: seen, sinceSeen: true };
}

function problemPod(p: ClusterCachedDataOverview['problemPods'][number]): ProblemPod {
  return {
    uid: p.uid,
    name: p.name,
    namespace: p.namespace,
    ownerKind: p.ownerKind,
    ownerName: p.ownerName,
    status: { label: p.status.label, verdict: statusVerdict(p.status.verdict) },
    ...since(p.status),
  };
}

// The Overview's sections under the namespace scope.
export function useOverview(): Overview {
  const { namespace } = useNamespaceScope();
  const { cluster, active: cacheActive } = useActiveCluster();
  const { overview: value, phase } = useClusterCachedDataOverviewStateWatch(namespace ?? '');

  const active = cacheActive && value?.exists !== false;
  const syncing = active && cluster !== undefined && cacheCatchingUp(cluster);
  const sections = useMemo(() => {
    if (!value?.exists) return {};
    const problemCount = value.pods.failing + value.pods.pending;
    // A held reading can miss what began during the outage, so an empty section waits for the
    // live one rather than claim an all-clear.
    const held = !value.live;
    return {
      nodes: value.nodes,
      pods: value.pods,
      problems:
        held && problemCount === 0 ? undefined : { count: problemCount, rows: value.problemPods.map(problemPod) },
      namespaces: { count: value.namespaceCount, workloads: value.workloadCount, rows: value.namespaces },
      warnings: held && value.warningCount === 0 ? undefined : { count: value.warningCount, rows: value.warnings },
    };
  }, [value]);
  const failed = active && value === undefined && snapshotState(phase) === 'failed';
  return { active, syncing, live: value?.live === true, failed, ...sections };
}
