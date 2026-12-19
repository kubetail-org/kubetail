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
    clusterID: 'k1',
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

const { useClusterCachedDataObjectStateWatch } = await import('./cluster-cached-data-object');

type Reducer = ((prev: unknown, frames: unknown[]) => unknown) & {
  restart?: (last: unknown) => unknown;
  delivery?: (result: unknown) => string;
};

// The urql accumulator's stand-in: folds each pushed frame through the reducer the hook passed.
let acc: unknown;
let lastArgs: { variables?: Record<string, string>; pause?: boolean } | undefined;
let lastReducer: Reducer | undefined;
let lastOptions: { unshared?: boolean } | undefined;

function push(...values: Record<string, unknown>[]) {
  acc = lastReducer!(
    acc,
    values.map((v) => ({ clusterCachedDataObjectStateWatch: v })),
  );
}

const POD = { apiVersion: 'v1', resource: 'pods', kind: 'Pod', uid: 'u1', namespace: 'shop', name: 'web-1' };
const body = (phase: string) => ({ uid: 'u1', rawJSON: { status: { phase } } });
const value = (object: unknown, over: Record<string, unknown> = {}) => ({
  object,
  cacheID: 'c1',
  apiVersion: 'v1',
  resource: 'pods',
  uid: 'u1',
  ...over,
});

beforeEach(() => {
  vi.clearAllMocks();
  acc = undefined;
  Object.assign(activeCluster, { clusterID: 'k1', cacheID: 'c1', active: true });
  useFoldedSubscriptionMock.mockImplementation(
    (args: typeof lastArgs, reducer: Reducer, options: typeof lastOptions) => {
      lastArgs = args;
      lastReducer = reducer;
      lastOptions = options;
      return { data: acc, connected: true, phase: 'live' };
    },
  );
});

describe('useClusterCachedDataObjectStateWatch', () => {
  it('subscribes to the one object in the active cache, on a connection of its own', () => {
    renderHook(() => useClusterCachedDataObjectStateWatch(POD));
    expect(lastArgs).toMatchObject({
      variables: { id: 'k1', cacheID: 'c1', apiVersion: 'v1', resource: 'pods', uid: 'u1' },
      pause: false,
    });
    expect(lastOptions).toEqual({ unshared: true });
  });

  it('is paused while the cluster has no active cache', () => {
    Object.assign(activeCluster, { clusterID: undefined, cacheID: undefined, active: false });
    const { result } = renderHook(() => useClusterCachedDataObjectStateWatch(POD));
    expect(lastArgs).toMatchObject({ variables: { id: '', cacheID: '' }, pause: true });
    expect(result.current).toMatchObject({ object: undefined, last: undefined, active: false });
  });

  it('gives the latest object, and keeps it as the last once the object is gone', () => {
    const { result, rerender } = renderHook(() => useClusterCachedDataObjectStateWatch(POD));
    expect(result.current.object).toBeUndefined();
    push(value(body('Pending')), value(body('Running')));
    rerender();
    expect(result.current).toMatchObject({ object: body('Running'), last: body('Running') });
    push(value(null));
    rerender();
    expect(result.current).toMatchObject({ object: null, last: body('Running') });
  });

  it('keeps the last object through a reconnect, as replaying until a value of its own', () => {
    renderHook(() => useClusterCachedDataObjectStateWatch(POD));
    push(value(body('Running')));
    acc = lastReducer!.restart!(acc);
    expect(acc).toMatchObject({ object: body('Running') });
    expect(lastReducer!.delivery!(acc)).toBe('replaying');
    // A straggler is no value of the reconnect's own.
    push(value(body('Pending'), { cacheID: 'c0' }));
    expect(lastReducer!.delivery!(acc)).toBe('replaying');
    push(value(null));
    expect(acc).toMatchObject({ object: null, last: body('Running') });
    expect(lastReducer!.delivery!(acc)).toBe('whole');
  });

  // A refused replay holds nothing, so its retry folds from nothing.
  it('keeps no object a fold from nothing was not sent', () => {
    const { result, rerender } = renderHook(() => useClusterCachedDataObjectStateWatch(POD));
    push(value(body('Running')));
    acc = undefined;
    push(value(null));
    rerender();
    expect(result.current).toMatchObject({ object: null, last: undefined });
  });

  // A straggler from the subscription before a cache swap: neither shown nor kept, nor taken
  // for a first value.
  it('drops a value for another object', () => {
    const { result, rerender } = renderHook(() => useClusterCachedDataObjectStateWatch(POD));
    push(value(body('Running'), { cacheID: 'c0' }));
    rerender();
    expect(result.current).toMatchObject({ object: undefined, last: undefined });
    expect(lastReducer!.delivery!(acc)).toBe('partial');
    push(value(null));
    rerender();
    expect(result.current).toMatchObject({ object: null, last: undefined });
    expect(lastReducer!.delivery!(acc)).toBe('whole');
  });

  it('keeps the object it holds through a straggler, and its body through the deletion after', () => {
    const { result, rerender } = renderHook(() => useClusterCachedDataObjectStateWatch(POD));
    push(value(body('Running')), value(body('Pending'), { uid: 'u0' }));
    rerender();
    expect(result.current).toMatchObject({ object: body('Running'), last: body('Running') });
    push(value(null));
    rerender();
    expect(result.current).toMatchObject({ object: null, last: body('Running') });
  });
});
