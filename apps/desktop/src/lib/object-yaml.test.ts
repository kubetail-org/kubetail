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
const { useObjectMock } = vi.hoisted(() => ({ useObjectMock: vi.fn() }));
vi.mock('@/lib/cluster-cached-data-object', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/cluster-cached-data-object')>()),
  useClusterCachedDataObjectStateWatch: useObjectMock,
}));
const { invokeMock, channels, liveChannel, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());
vi.mock('@/lib/error-bus', () => ({ reportError: () => {}, errorMessage: (err: unknown) => String(err) }));
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => ({ clusterID: 'k1', cacheID: 'c1', active: true }),
}));

const { objectYaml, useObjectYaml } = await import('./object-yaml');
const actual = await vi.importActual<typeof import('@/lib/cluster-cached-data-object')>(
  '@/lib/cluster-cached-data-object',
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
  const body = (phase: string) => ({ uid: 'u1', rawJSON: { status: { phase } } });
  type Body = ReturnType<typeof body>;
  // `object` undefined is a watch with no value yet, null one whose cache lacks the object.
  // `last` is the last object the fold was sent.
  const watch = (object: Body | null | undefined, last: Body | undefined, phase = 'live', active = true) =>
    useObjectMock.mockReturnValue({ object, last, active, phase });
  const RUNNING = 'status:\n  phase: Running\n';

  it('watches the object it is given', () => {
    watch(undefined, undefined, 'connecting');
    renderHook(() => useObjectYaml(POD));
    expect(useObjectMock).toHaveBeenCalledWith(POD);
  });

  it('follows the body live as it changes', () => {
    watch(body('Pending'), body('Pending'));
    const { result, rerender } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'live', yaml: 'status:\n  phase: Pending\n' });
    watch(body('Running'), body('Running'));
    rerender();
    expect(result.current).toEqual({ state: 'live', yaml: RUNNING });
  });

  it('keeps the last body through a reconnect, and marks it deleted once the live watch lacks it', () => {
    const running = body('Running');
    watch(running, running, 'reconnecting');
    const { result, rerender } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'reconnecting', yaml: RUNNING });
    watch(null, running);
    rerender();
    expect(result.current).toEqual({ state: 'deleted', yaml: RUNNING });
  });

  it('keeps a deleted object’s body through a reconnect', () => {
    watch(null, body('Running'), 'reconnecting');
    const { result } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'reconnecting', yaml: RUNNING });
  });

  it('shows no body when the watch is refused', () => {
    watch(undefined, undefined, 'failed');
    const { result } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'failed', yaml: undefined });
  });

  it('waits for the first value, then says the object is missing from it', () => {
    watch(undefined, undefined, 'connecting');
    const { result, rerender } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'loading', yaml: undefined });
    watch(null, undefined);
    rerender();
    expect(result.current).toEqual({ state: 'missing', yaml: undefined });
  });

  it('says there is no cache without an active one', () => {
    watch(undefined, undefined, 'connecting', false);
    const { result } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'no-cache', yaml: undefined });
  });
});

describe('useObjectYaml over the real watch', () => {
  const POD = { apiVersion: 'v1', resource: 'pods', kind: 'Pod', uid: 'u1', namespace: 'shop', name: 'web-1' };
  const frame = (object: unknown, cacheID = 'c1') =>
    JSON.stringify({
      type: 'next',
      payload: {
        data: {
          clusterCachedDataObjectStateWatch: { object, cacheID, apiVersion: 'v1', resource: 'pods', uid: 'u1' },
        },
      },
    });
  const OPEN = JSON.stringify({ type: 'open' });
  const COMPLETE = JSON.stringify({ type: 'complete' });
  const REFUSED = JSON.stringify({
    type: 'next',
    payload: { errors: [{ message: 'forbidden' }], data: null, extensions: { subscriptionFailed: 'stream' } },
  });
  const HELD = frame({ uid: 'u1', rawJSON: { previous: true } });
  const ABSENT = frame(null);
  const STRAGGLER = frame({ uid: 'u1', rawJSON: { other: true } }, 'c0');
  const emit = (raw: string) => liveChannel().onmessage!(raw);

  afterEach(() => {
    vi.useRealTimers();
  });

  // The hook over the real watch, once its first channel is open.
  async function mount() {
    flushSubscriptionsSynchronously();
    vi.useFakeTimers();
    channels.length = 0;
    invokeMock.mockReset();
    invokeMock.mockImplementation(async () => channels.length);
    useObjectMock.mockImplementation(actual.useClusterCachedDataObjectStateWatch);
    const client = new Client({ url: 'tauri://graphql', exchanges: [tauriSubscriptionExchange] });
    const wrapper = ({ children }: { children: ReactNode }) => createElement(Provider, { value: client }, children);
    const { result } = renderHook(() => useObjectYaml(POD), { wrapper });

    await vi.waitFor(() => expect(channels).toHaveLength(1));
    return result;
  }

  it('stays reconnecting through a straggler for another cache', async () => {
    const result = await mount();
    await act(async () => [OPEN, HELD].forEach(emit));
    expect(result.current.state).toBe('live');

    await act(async () => emit(COMPLETE));
    await vi.advanceTimersByTimeAsync(1_000);
    await vi.waitFor(() => expect(channels).toHaveLength(2));
    await act(async () => [OPEN, STRAGGLER].forEach(emit));
    expect(result.current).toEqual({ state: 'reconnecting', yaml: 'previous: true\n' });
  });

  it('shows no refused body when the refusal and a whole retry land in one batch', async () => {
    const result = await mount();
    await act(async () => [OPEN, HELD].forEach(emit));
    expect(result.current).toEqual({ state: 'live', yaml: 'previous: true\n' });

    // The stream drops, and its retry opens to replay.
    await act(async () => emit(COMPLETE));
    await vi.advanceTimersByTimeAsync(1_000);
    await vi.waitFor(() => expect(channels).toHaveLength(2));
    await act(async () => emit(OPEN));
    expect(result.current.state).toBe('reconnecting');

    // Local-Server refuses the replay, and the next retry finds no object, in one batch.
    act(() => {
      emit(REFUSED);
      vi.advanceTimersByTime(2_000);
      expect(channels).toHaveLength(3);
      [OPEN, ABSENT].forEach(emit);
    });
    expect(result.current).toEqual({ state: 'missing', yaml: undefined });
  });
});
