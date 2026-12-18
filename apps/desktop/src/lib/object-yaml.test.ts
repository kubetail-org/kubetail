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

import { act, renderHook } from '@testing-library/react';
import { createElement } from 'react';
import type { ReactNode } from 'react';
import { Client, Provider } from 'urql';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { flushSubscriptionsSynchronously, mockTauriCore } from '@/test-utils';

// The hook's watch is a stand-in, but for the test that runs the real one over the real
// exchange, on a mocked Tauri channel.
const { useObjectsMock } = vi.hoisted(() => ({ useObjectsMock: vi.fn() }));
vi.mock('@/lib/cluster-cached-data-objects', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/cluster-cached-data-objects')>()),
  useClusterCachedDataObjects: useObjectsMock,
}));
const { invokeMock, channels, liveChannel, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());
vi.mock('@/lib/error-bus', () => ({ reportError: () => {}, errorMessage: (err: unknown) => String(err) }));
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => ({ clusterID: 'k1', cacheID: 'c1', active: true }),
}));

const { objectYaml, useObjectYaml } = await import('./object-yaml');
const actual = await vi.importActual<typeof import('@/lib/cluster-cached-data-objects')>(
  '@/lib/cluster-cached-data-objects',
);
const { tauriSubscriptionExchange } = await import('@/lib/graphql/subscribe-exchange');

describe('objectYaml', () => {
  it('leads with kubectl’s keys, the rest in the body’s order', () => {
    const body = { status: { phase: 'Running' }, extra: 1, metadata: { name: 'web' }, kind: 'Pod', apiVersion: 'v1' };
    expect(objectYaml(body)).toBe(
      'apiVersion: v1\nkind: Pod\nmetadata:\n  name: web\nstatus:\n  phase: Running\nextra: 1\n',
    );
  });

  it('keeps a long value on its line', () => {
    const long = 'x '.repeat(100).trim();
    expect(objectYaml({ data: { note: long } })).toBe(`data:\n  note: ${long}\n`);
  });

  it('prints a body that is not an object as it is', () => {
    expect(objectYaml(null)).toBe('null\n');
    expect(objectYaml(undefined)).toBe('null\n');
    expect(objectYaml(['a'])).toBe('- a\n');
  });
});

describe('useObjectYaml', () => {
  const POD = { apiVersion: 'v1', resource: 'pods', kind: 'Pod', uid: 'u1', namespace: 'shop', name: 'web-1' };
  const row = (phase: string, uid = 'u1') => ({ uid, name: 'web-1', rawJSON: { status: { phase } } });
  // `followed` is the fold's last body for the object, which the hook reads once `objects` lacks it.
  // A live watch lacking an object says it is absent, as one that holds a row for every object
  // it names does.
  const watch = (objects: { uid: string }[], phase = 'live', followed?: unknown, active = true) =>
    useObjectsMock.mockReturnValue({
      objects,
      absent: (uid: string) => phase === 'live' && !objects.some((o) => o.uid === uid),
      active,
      phase,
      followed,
    });
  const RUNNING = 'status:\n  phase: Running\n';

  it('follows the object’s uid on a connection of its own', () => {
    watch([]);
    renderHook(() => useObjectYaml(POD));
    expect(useObjectsMock).toHaveBeenCalledWith(POD, { unshared: true, follow: 'u1' });
  });

  it('follows the body live as it changes', () => {
    watch([row('Pending')]);
    const { result, rerender } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'live', yaml: 'status:\n  phase: Pending\n' });
    watch([row('Running')]);
    rerender();
    expect(result.current).toEqual({ state: 'live', yaml: RUNNING });
  });

  it('shows the fold’s last body through a reconnect, and marks it deleted once the live watch lacks it', () => {
    watch([], 'reconnecting', row('Running'));
    const { result, rerender } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'reconnecting', yaml: RUNNING });
    watch([row('Running', 'other')], 'live', row('Running'));
    rerender();
    expect(result.current).toEqual({ state: 'deleted', yaml: RUNNING });
  });

  it('shows no body when the watch’s replay is refused', () => {
    watch([], 'failed');
    const { result } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'failed', yaml: undefined });
  });

  it('waits for the snapshot, then says the object is missing from it', () => {
    watch([], 'connecting');
    const { result, rerender } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'loading', yaml: undefined });
    watch([row('Running', 'other')]);
    rerender();
    expect(result.current).toEqual({ state: 'missing', yaml: undefined });
  });

  it('waits while the live watch names the object but could not read it', () => {
    useObjectsMock.mockReturnValue({
      objects: [],
      absent: () => false,
      active: true,
      phase: 'live',
      followed: undefined,
    });
    const { result, rerender } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'loading', yaml: undefined });
    watch([row('Running')]);
    rerender();
    expect(result.current).toEqual({ state: 'live', yaml: RUNNING });
  });

  it('says there is no cache without an active one', () => {
    watch([row('Running')], 'live', row('Running'), false);
    const { result } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'no-cache', yaml: undefined });
  });
});

describe('useObjectYaml over the real watch', () => {
  const POD = { apiVersion: 'v1', resource: 'pods', kind: 'Pod', uid: 'u1', namespace: 'shop', name: 'web-1' };
  const frame = (type: string, object: unknown, id = (object as { uid: string } | null)?.uid ?? null) =>
    JSON.stringify({
      type: 'next',
      payload: {
        data: {
          clusterCachedDataObjectCollectionWatch: {
            type,
            id,
            cacheID: 'c1',
            apiVersion: 'v1',
            resource: 'pods',
            object,
          },
        },
      },
    });
  const OPEN = JSON.stringify({ type: 'open' });
  const COMPLETE = JSON.stringify({ type: 'complete' });
  const REFUSED = JSON.stringify({
    type: 'next',
    payload: { errors: [{ message: 'forbidden' }], data: null, extensions: { subscriptionFailed: 'stream' } },
  });
  const body = (rawJSON: unknown) => ({ ...POD, creationTimestamp: '', rawJSON, status: null });
  const ADDED = frame('Added', body({ previous: true }));
  const BOOKMARK = frame('Bookmark', null);
  const emit = (raw: string) => liveChannel().onmessage!(raw);

  afterEach(() => {
    vi.useRealTimers();
  });

  function renderOverRealWatch() {
    flushSubscriptionsSynchronously();
    channels.length = 0;
    invokeMock.mockReset();
    invokeMock.mockImplementation(async () => channels.length);
    useObjectsMock.mockImplementation(actual.useClusterCachedDataObjects);
    const client = new Client({ url: 'tauri://graphql', exchanges: [tauriSubscriptionExchange] });
    const wrapper = ({ children }: { children: ReactNode }) => createElement(Provider, { value: client }, children);
    return renderHook(() => useObjectYaml(POD), { wrapper });
  }

  it('shows the modified body as the last version when the change and the deletion land in one batch', async () => {
    const { result } = renderOverRealWatch();
    await vi.waitFor(() => expect(channels).toHaveLength(1));
    await act(async () => [OPEN, ADDED, BOOKMARK].forEach(emit));
    expect(result.current).toEqual({ state: 'live', yaml: 'previous: true\n' });

    await act(async () => [frame('Modified', body({ last: true })), frame('Deleted', body(null))].forEach(emit));
    expect(result.current).toEqual({ state: 'deleted', yaml: 'last: true\n' });
  });

  it('shows no body before the snapshot’s Bookmark', async () => {
    const { result } = renderOverRealWatch();
    await vi.waitFor(() => expect(channels).toHaveLength(1));
    await act(async () => [OPEN, ADDED].forEach(emit));
    expect(result.current).toEqual({ state: 'loading', yaml: undefined });
    await act(async () => emit(BOOKMARK));
    expect(result.current).toEqual({ state: 'live', yaml: 'previous: true\n' });
  });

  it('calls the object missing, not deleted, when its first snapshot is interrupted', async () => {
    vi.useFakeTimers();
    const { result } = renderOverRealWatch();
    await vi.waitFor(() => expect(channels).toHaveLength(1));
    await act(async () => [OPEN, ADDED].forEach(emit));

    // The stream drops before its Bookmark, and the retry lists nothing.
    await act(async () => emit(COMPLETE));
    await vi.advanceTimersByTimeAsync(1_000);
    await vi.waitFor(() => expect(channels).toHaveLength(2));
    await act(async () => [OPEN, BOOKMARK].forEach(emit));
    expect(result.current).toEqual({ state: 'missing', yaml: undefined });
  });

  it('shows no refused body when the refusal and a whole retry land in one batch', async () => {
    vi.useFakeTimers();
    const { result } = renderOverRealWatch();

    await vi.waitFor(() => expect(channels).toHaveLength(1));
    await act(async () => [OPEN, ADDED, BOOKMARK].forEach(emit));
    expect(result.current).toEqual({ state: 'live', yaml: 'previous: true\n' });

    // The stream drops, and its retry opens to replay.
    await act(async () => emit(COMPLETE));
    await vi.advanceTimersByTimeAsync(1_000);
    await vi.waitFor(() => expect(channels).toHaveLength(2));
    await act(async () => emit(OPEN));
    expect(result.current.state).toBe('reconnecting');

    // Local-Server refuses the replay, and the next retry lists nothing, in one batch.
    act(() => {
      emit(REFUSED);
      vi.advanceTimersByTime(2_000);
      expect(channels).toHaveLength(3);
      [OPEN, BOOKMARK].forEach(emit);
    });
    expect(result.current).toEqual({ state: 'missing', yaml: undefined });
  });

  it('waits on an object the snapshot names but could not read', async () => {
    const { result } = renderOverRealWatch();
    await vi.waitFor(() => expect(channels).toHaveLength(1));
    await act(async () => [OPEN, frame('Added', null, 'u1'), BOOKMARK].forEach(emit));
    expect(result.current).toEqual({ state: 'loading', yaml: undefined });
    await act(async () =>
      emit(frame('Modified', { ...POD, creationTimestamp: '', rawJSON: { now: true }, status: null })),
    );
    expect(result.current).toEqual({ state: 'live', yaml: 'now: true\n' });
  });
});
