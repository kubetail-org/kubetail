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

const { useFoldedSubscriptionMock, active, scope } = vi.hoisted(() => ({
  useFoldedSubscriptionMock: vi.fn(),
  active: { clusterID: '1', cacheID: 'c1' } as { clusterID?: string; cacheID?: string },
  scope: {} as { namespace?: string },
}));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => ({ ...active, active: !!(active.clusterID && active.cacheID) }),
}));
vi.mock('@/lib/namespace-scope', () => ({ useNamespaceScope: () => scope }));

const { useClusterCachedDataOverviewStateWatch } = await import('./cluster-cached-data-overview');

type Args = { variables: { id: string; cacheID: string; namespace: string }; pause: boolean };
let lastArgs: Args | undefined;
let lastReducer: ((prev: unknown, frames: unknown[]) => unknown) | undefined;
let held: unknown;

// A value as the sidecar sends it, for the pair given.
function value(cacheID: string, namespace: string, exists = true) {
  return { exists, cacheID, namespace, warningCount: 2 };
}

function push(v: unknown) {
  held = lastReducer!(held, [{ clusterCachedDataOverviewStateWatch: v }]);
}

beforeEach(() => {
  vi.clearAllMocks();
  held = undefined;
  active.clusterID = '1';
  active.cacheID = 'c1';
  scope.namespace = undefined;
  useFoldedSubscriptionMock.mockImplementation((args: Args, reducer: typeof lastReducer) => {
    lastArgs = args;
    lastReducer = reducer;
    return { data: held, connected: true };
  });
});

describe('useClusterCachedDataOverviewStateWatch', () => {
  it('mounts no subscription while the window is on no cluster or one with no active cache', () => {
    active.clusterID = undefined;
    active.cacheID = undefined;
    const { result } = renderHook(() => useClusterCachedDataOverviewStateWatch());
    expect(lastArgs?.pause).toBe(true);
    expect(result.current).toEqual({ active: false, overview: undefined });
  });

  it('subscribes for the active cache and the namespace scope, and holds the newest value', () => {
    scope.namespace = 'shop';
    const { result, rerender } = renderHook(() => useClusterCachedDataOverviewStateWatch());
    expect(lastArgs).toMatchObject({ variables: { id: '1', cacheID: 'c1', namespace: 'shop' }, pause: false });
    expect(result.current).toEqual({ active: true, overview: undefined });

    push(value('c1', 'shop'));
    push({ ...value('c1', 'shop'), warningCount: 5 });
    rerender();
    expect(result.current.overview?.warningCount).toBe(5);
  });

  it('drops a value read for another cache or namespace', () => {
    const { result, rerender } = renderHook(() => useClusterCachedDataOverviewStateWatch());
    push(value('c0', ''));
    rerender();
    expect(result.current.overview).toBeUndefined();

    push(value('c1', 'shop'));
    rerender();
    expect(result.current.overview).toBeUndefined();
  });

  it('reports no cache on a value that says the pair names none', () => {
    const { result, rerender } = renderHook(() => useClusterCachedDataOverviewStateWatch());
    push(value('c1', '', false));
    rerender();
    expect(result.current).toEqual({ active: false, overview: undefined });
  });
});
