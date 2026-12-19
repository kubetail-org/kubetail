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

import { renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ClusterCachedDataOverview } from '@/lib/cluster-cached-data-overview';

const { overviewMock, scope, activeCluster } = vi.hoisted(() => {
  const namespace: { namespace?: string } = {};
  // The active cache, its health's reason (`null` is a cache with no rollup yet) and the
  // cluster's `Connected` condition.
  const cluster: { active: boolean; reason: string | null; connected: 'True' | 'False' } = {
    active: true,
    reason: 'Watching',
    connected: 'True',
  };
  return { overviewMock: vi.fn(), scope: namespace, activeCluster: cluster };
});
vi.mock('@/lib/cluster-cached-data-overview', () => ({ useClusterCachedDataOverviewStateWatch: overviewMock }));
vi.mock('@/lib/namespace-scope', () => ({ useNamespaceScope: () => scope }));
vi.mock('@/lib/active-cluster', async () => {
  const { clusterRecord } = await import('@/test-utils');
  return {
    useActiveCluster: () => ({
      active: activeCluster.active,
      cluster: clusterRecord({ context: 'prod', reason: activeCluster.reason, connected: activeCluster.connected }),
    }),
  };
});

const { podOwnerLine, useOverview } = await import('./overview');

const OVERVIEW: ClusterCachedDataOverview = {
  exists: true,
  cacheID: 'c1',
  namespace: '',
  asOf: '2026-11-30T12:00:00Z',
  nodes: { total: 3, ready: 2 },
  pods: { total: 5, running: 3, failing: 1, pending: 1 },
  problemPods: [
    {
      uid: 'p1',
      name: 'etcd-node',
      namespace: 'kube-system',
      ownerKind: '',
      ownerName: '',
      status: {
        verdict: 'Failing',
        label: 'CrashLoopBackOff',
        firstSeenAt: '2026-11-30T11:00:00Z',
        clusterAt: '2026-11-30T10:00:00Z',
      },
    },
    {
      uid: 'p2',
      name: 'web-1',
      namespace: 'shop',
      ownerKind: 'Deployment',
      ownerName: 'web',
      status: {
        verdict: 'Pending',
        label: 'NotReady',
        firstSeenAt: '2026-11-30T11:30:00Z',
        clusterAt: '2026-11-30T12:00:00Z',
      },
    },
  ],
  namespaceCount: 5,
  workloadCount: 7,
  namespaces: [{ name: 'shop', workloads: 2, pods: 4 }],
  warningCount: 4,
  warnings: [
    {
      uid: 'w1',
      reason: 'BackOff',
      involvedKind: 'Pod',
      involvedNamespace: 'shop',
      involvedName: 'web-1',
      lastSeen: '2026-11-30T11:59:00Z',
    },
  ],
};

// What the watch gives: its value, or none, and its phase.
function reads(overview: (ClusterCachedDataOverview & { live: boolean }) | undefined, phase = 'live') {
  overviewMock.mockReturnValue({ overview, phase });
}

beforeEach(() => {
  vi.clearAllMocks();
  scope.namespace = undefined;
  Object.assign(activeCluster, { active: true, reason: 'Watching', connected: 'True' });
  reads({ ...OVERVIEW, live: true });
});

describe('useOverview', () => {
  it('reads the overview in the namespace scope, and every namespace without one', () => {
    renderHook(() => useOverview());
    expect(overviewMock).toHaveBeenLastCalledWith('');
    scope.namespace = 'shop';
    renderHook(() => useOverview());
    expect(overviewMock).toHaveBeenLastCalledWith('shop');
  });

  it('gives each section its part of the value, the totals beside the rows', () => {
    const { result } = renderHook(() => useOverview());
    expect(result.current).toEqual({
      active: true,
      syncing: false,
      live: true,
      failed: false,
      nodes: { total: 3, ready: 2 },
      pods: { total: 5, running: 3, failing: 1, pending: 1 },
      problems: {
        count: 2,
        rows: [
          {
            uid: 'p1',
            name: 'etcd-node',
            namespace: 'kube-system',
            ownerKind: '',
            ownerName: '',
            status: { label: 'CrashLoopBackOff', verdict: 'failing' },
            // The cluster's time is the earlier.
            sinceMs: Date.parse('2026-11-30T10:00:00Z'),
            sinceSeen: false,
          },
          {
            uid: 'p2',
            name: 'web-1',
            namespace: 'shop',
            ownerKind: 'Deployment',
            ownerName: 'web',
            status: { label: 'NotReady', verdict: 'pending' },
            // The cache saw the verdict before the time the cluster put on it.
            sinceMs: Date.parse('2026-11-30T11:30:00Z'),
            sinceSeen: true,
          },
        ],
      },
      namespaces: { count: 5, workloads: 7, rows: [{ name: 'shop', workloads: 2, pods: 4 }] },
      warnings: { count: 4, rows: OVERVIEW.warnings },
    });
  });

  it.each([
    ['the cluster gave none', null, '2026-11-30T11:00:00Z', Date.parse('2026-11-30T11:00:00Z'), true],
    ['the cache saw none', '2026-11-30T10:00:00Z', null, Date.parse('2026-11-30T10:00:00Z'), false],
    ['neither has one', null, null, Number.NaN, true],
  ])('dates a problem by the time it has when %s', (_, clusterAt, firstSeenAt, sinceMs, sinceSeen) => {
    const [pod] = OVERVIEW.problemPods;
    reads({
      ...OVERVIEW,
      problemPods: [{ ...pod, status: { ...pod.status, clusterAt, firstSeenAt } }],
      live: true,
    });
    const [row] = renderHook(() => useOverview()).result.current.problems!.rows;
    expect(row).toMatchObject({ sinceMs, sinceSeen });
  });

  it('claims no all-clear from a reading held through a replay, and keeps what it found', () => {
    const quiet = {
      ...OVERVIEW,
      pods: { ...OVERVIEW.pods, failing: 0, pending: 0 },
      problemPods: [],
      warningCount: 0,
      warnings: [],
    };
    reads({ ...quiet, live: false });
    const held = renderHook(() => useOverview()).result.current;
    expect(held.problems).toBeUndefined();
    expect(held.warnings).toBeUndefined();
    expect(held.nodes).toEqual(OVERVIEW.nodes);
    expect(held.live).toBe(false);

    reads({ ...OVERVIEW, live: false });
    const found = renderHook(() => useOverview()).result.current;
    expect(found.problems?.count).toBe(2);
    expect(found.warnings?.count).toBe(4);

    reads({ ...quiet, live: true });
    const live = renderHook(() => useOverview()).result.current;
    expect(live.problems).toEqual({ count: 0, rows: [] });
    expect(live.warnings).toEqual({ count: 0, rows: [] });
    expect(live.live).toBe(true);
  });

  it('gives no section before the first value', () => {
    reads(undefined, 'connecting');
    const { result } = renderHook(() => useOverview());
    expect(result.current).toEqual({ active: true, syncing: false, live: false, failed: false });
  });

  it('says the watch failed when it was refused before its first value', () => {
    reads(undefined, 'failed');
    expect(renderHook(() => useOverview()).result.current).toEqual({
      active: true,
      syncing: false,
      live: false,
      failed: true,
    });
  });

  it('reads as no cache without an active cache, or on a value saying there is none', () => {
    activeCluster.active = false;
    reads(undefined, 'connecting');
    expect(renderHook(() => useOverview()).result.current).toEqual({
      active: false,
      syncing: false,
      live: false,
      failed: false,
    });

    activeCluster.active = true;
    reads({ ...OVERVIEW, exists: false, live: false });
    expect(renderHook(() => useOverview()).result.current).toEqual({
      active: false,
      syncing: false,
      live: false,
      failed: false,
    });
  });

  it.each([
    [null, true],
    ['Connecting', true],
    ['Syncing', true],
    ['Resyncing', true],
    ['Resuming', true],
    ['Watching', false],
    ['Stale', false],
  ])('reads a cache whose health is %s as syncing: %s', (reason, syncing) => {
    activeCluster.reason = reason;
    const { result } = renderHook(() => useOverview());
    expect(result.current.syncing).toBe(syncing);
  });

  it('reads a disconnected cluster’s catching-up cache as stalled, not syncing', () => {
    Object.assign(activeCluster, { reason: 'Resuming', connected: 'False' });
    expect(renderHook(() => useOverview()).result.current.syncing).toBe(false);
  });
});

describe('podOwnerLine', () => {
  it('names the workload that owns the pod, or none', () => {
    const [etcd, web] = renderHook(() => useOverview()).result.current.problems!.rows;
    expect(podOwnerLine(web)).toBe('Pod · Deployment web');
    expect(podOwnerLine(etcd)).toBe('Pod');
  });

  it('writes an owner of another kind as the Pods table does', () => {
    const [, web] = renderHook(() => useOverview()).result.current.problems!.rows;
    expect(podOwnerLine({ ...web, ownerKind: 'Node', ownerName: 'kind-control-plane' })).toBe(
      'Pod · node/kind-control-plane',
    );
    expect(podOwnerLine({ ...web, ownerKind: 'Rollout', ownerName: 'canary' })).toBe('Pod · rollout/canary');
  });
});
