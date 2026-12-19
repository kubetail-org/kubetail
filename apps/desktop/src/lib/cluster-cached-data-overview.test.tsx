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

const { useFoldedSubscriptionMock, activeCluster } = vi.hoisted(() => {
  const cluster: { clusterID?: string; cacheID?: string; active: boolean } = {
    clusterID: '1',
    cacheID: 'c1',
    active: true,
  };
  return { useFoldedSubscriptionMock: vi.fn(), activeCluster: cluster };
});
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
vi.mock('@/lib/active-cluster', () => ({ useActiveCluster: () => activeCluster }));

const { useClusterCachedDataOverviewStateWatch } = await import('./cluster-cached-data-overview');

// The urql accumulator's stand-in: folds each pushed frame through the reducer the hook passed.
let acc: unknown;
let lastArgs: { variables?: Record<string, string>; pause?: boolean } | undefined;
let lastReducer: ((prev: unknown, frames: unknown[]) => unknown) | undefined;

function push(value: Record<string, unknown>) {
  acc = lastReducer!(acc, [{ clusterCachedDataOverviewStateWatch: value }]);
}

const value = (over: Record<string, unknown> = {}) => ({ exists: true, cacheID: 'c1', namespace: '', ...over });

let livePhase = 'live';

beforeEach(() => {
  vi.clearAllMocks();
  acc = undefined;
  livePhase = 'live';
  Object.assign(activeCluster, { clusterID: '1', cacheID: 'c1', active: true });
  useFoldedSubscriptionMock.mockImplementation((args: typeof lastArgs, reducer: typeof lastReducer) => {
    lastArgs = args;
    lastReducer = reducer;
    return { data: acc, connected: true, phase: livePhase };
  });
});

describe('useClusterCachedDataOverviewStateWatch', () => {
  it('subscribes to the active cache in the namespace it is given', () => {
    renderHook(() => useClusterCachedDataOverviewStateWatch('shop'));
    expect(lastArgs).toMatchObject({ variables: { id: '1', cacheID: 'c1', namespace: 'shop' }, pause: false });
  });

  it('is paused while the cluster has no active cache', () => {
    Object.assign(activeCluster, { clusterID: undefined, cacheID: undefined, active: false });
    const { result } = renderHook(() => useClusterCachedDataOverviewStateWatch(''));
    expect(lastArgs).toMatchObject({ variables: { id: '', cacheID: '' }, pause: true });
    expect(result.current.overview).toBeUndefined();
  });

  it('gives each value whole, the latest replacing the last', () => {
    const { result, rerender } = renderHook(() => useClusterCachedDataOverviewStateWatch(''));
    push(value({ warningCount: 1 }));
    push(value({ warningCount: 2 }));
    rerender();
    expect(result.current.overview).toMatchObject({ exists: true, warningCount: 2 });
  });

  it('says whether the value is the live reading or one held through a replay', () => {
    const { result, rerender } = renderHook(() => useClusterCachedDataOverviewStateWatch(''));
    push(value());
    rerender();
    expect(result.current.overview?.live).toBe(true);
    expect(result.current.phase).toBe('live');
    livePhase = 'reconnecting';
    rerender();
    expect(result.current.overview).toMatchObject({ exists: true, live: false });
    expect(result.current.phase).toBe('reconnecting');
  });

  // A straggler from the subscription before a cache swap or a namespace switch.
  it('drops a value read for another cache or namespace', () => {
    const { result, rerender } = renderHook(({ ns }) => useClusterCachedDataOverviewStateWatch(ns), {
      initialProps: { ns: 'shop' },
    });
    push(value({ namespace: '' }));
    rerender({ ns: 'shop' });
    expect(result.current.overview).toBeUndefined();
    push(value({ cacheID: 'c0', namespace: 'shop' }));
    rerender({ ns: 'shop' });
    expect(result.current.overview).toBeUndefined();
    push(value({ namespace: 'shop' }));
    rerender({ ns: 'shop' });
    expect(result.current.overview).toMatchObject({ namespace: 'shop' });
  });
});
