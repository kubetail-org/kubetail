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

const { watch, activeCluster } = vi.hoisted(() => {
  const current: { active: boolean; overview?: unknown } = { active: true };
  // The active cluster's cache health; `null` is a cache with no rollup yet.
  const health: { reason: string | null } = { reason: 'Watching' };
  return { watch: { current }, activeCluster: health };
});
vi.mock('@/lib/cluster-cached-data-overview', () => ({
  useClusterCachedDataOverviewStateWatch: () => watch.current,
}));
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => ({
    cluster: { activeCache: { health: activeCluster.reason === null ? null : { reason: activeCluster.reason } } },
  }),
}));

const { podOwnerLine, useOverview } = await import('./overview');

const VALUE: ClusterCachedDataOverview = {
  exists: true,
  cacheID: 'c1',
  namespace: '',
  asOf: '2026-11-28T12:00:00Z',
  nodes: { total: 3, ready: 2 },
  pods: { total: 4, running: 2, failing: 1, pending: 1 },
  problemPods: [
    {
      uid: 'u-a',
      name: 'a',
      namespace: 'shop',
      ownerKind: 'Deployment',
      ownerName: 'web',
      status: { label: 'CrashLoopBackOff', tone: 'Failing' },
      since: '2026-11-28T11:00:00Z',
    },
    {
      uid: 'u-b',
      name: 'b',
      namespace: 'shop',
      ownerKind: '',
      ownerName: '',
      status: { label: 'Pending', tone: 'Pending' },
      since: null,
    },
  ],
  namespaces: [{ name: 'shop', workloads: 1, pods: 4 }],
  warningCount: 7,
  warnings: [
    {
      uid: 'w',
      reason: 'BackOff',
      involvedKind: 'Pod',
      involvedNamespace: 'shop',
      involvedName: 'a',
      lastSeen: '2026-11-28T11:59:00Z',
    },
  ],
};

beforeEach(() => {
  watch.current = { active: true, overview: VALUE };
  activeCluster.reason = 'Watching';
});

describe('podOwnerLine', () => {
  it('names the owner by its kind and name, and none as "Pod"', () => {
    expect(podOwnerLine('Deployment', 'web')).toBe('Pod · Deployment web');
    expect(podOwnerLine('', '')).toBe('Pod');
  });
});

describe('useOverview', () => {
  it('gives each section its part of the sidecar’s value', () => {
    const { result } = renderHook(() => useOverview());
    expect(result.current).toEqual({
      active: true,
      syncing: false,
      nodes: { total: 3, ready: 2 },
      pods: {
        counts: { total: 4, running: 2, failing: 1, pending: 1 },
        problems: [
          {
            uid: 'u-a',
            name: 'a',
            namespace: 'shop',
            ownerKind: 'Deployment',
            ownerName: 'web',
            status: { label: 'CrashLoopBackOff', tone: 'failing' },
            sinceMs: Date.parse('2026-11-28T11:00:00Z'),
          },
          {
            uid: 'u-b',
            name: 'b',
            namespace: 'shop',
            ownerKind: '',
            ownerName: '',
            status: { label: 'Pending', tone: 'pending' },
            sinceMs: Number.NaN,
          },
        ],
      },
      namespaces: [{ name: 'shop', workloads: 1, pods: 4 }],
      warnings: { count: 7, rows: VALUE.warnings },
    });
  });

  it('gives no section until the value lands', () => {
    watch.current = { active: true, overview: undefined };
    const { result } = renderHook(() => useOverview());
    expect(result.current).toEqual({ active: true, syncing: false });
  });

  it('gives nothing without an active cache', () => {
    watch.current = { active: false, overview: undefined };
    const { result } = renderHook(() => useOverview());
    expect(result.current).toEqual({ active: false, syncing: false });
  });

  it.each([
    [null, true],
    ['Syncing', true],
    ['Unknown', true],
    ['Watching', false],
    ['Stale', false],
  ])('reads a cache whose health is %s as syncing: %s', (reason, syncing) => {
    activeCluster.reason = reason;
    const { result } = renderHook(() => useOverview());
    expect(result.current.syncing).toBe(syncing);
  });
});
