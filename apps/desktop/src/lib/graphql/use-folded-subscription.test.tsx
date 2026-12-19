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

import { act, renderHook, waitFor } from '@testing-library/react';
import { createElement, useEffect } from 'react';
import type { ReactNode } from 'react';
import { Client, CombinedError, gql, Provider } from 'urql';
import type { Exchange, OperationContext, OperationResult } from 'urql';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { filter, pipe, tap } from 'wonka';
import type { Source } from 'wonka';

import { flushSubscriptionsSynchronously, mockTauriCore } from '@/test-utils';

// End-to-end wiring: a real urql Client running the real subscribe-exchange over
// a mocked Tauri channel, so the hook, the exchange, and the transport-status
// registry all share one module graph. (The exchange's own unit test mocks the
// registry; this test exercises the integration the mock stands in for.)
const { invokeMock, channels, liveChannel, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());
vi.mock('../error-bus', () => ({
  reportError: () => {},
  errorMessage: (err: unknown) => String(err),
}));

const { tauriSubscriptionExchange } = await import('./subscribe-exchange');
const { collectionWatchReducer } = await import('./collection-watch');
const {
  combinePhases,
  hasSnapshot,
  scheduleFlush,
  snapshotState,
  setSubscriptionFlushScheduler,
  useFoldedSubscription,
} = await import('./use-folded-subscription');

const TICK = gql`
  subscription Tick {
    tick
  }
`;

const NEXT = (n: number) => JSON.stringify({ type: 'next', payload: { data: { tick: n } } });
const OPEN = JSON.stringify({ type: 'open' });

// Append each tick — a stand-in for a delta reducer whose accumulation must be
// thrown away and rebuilt from scratch on a reconnect.
const appendTick = (prev: number[] | undefined, frames: { tick: number }[]) => [
  ...(prev ?? []),
  ...frames.map((f) => f.tick),
];

// Drive the live channel, wrapped in act so React flushes the resulting renders.
const emit = (raw: string) => act(async () => liveChannel().onmessage!(raw));

// A fresh urql Client (running the real exchange) wrapped as a renderHook provider.
function makeWrapper() {
  const client = new Client({ url: 'tauri://graphql', exchanges: [tauriSubscriptionExchange] });
  return ({ children }: { children: ReactNode }) => createElement(Provider, { value: client }, children);
}

function renderWatch(wrapper = makeWrapper(), opts?: { unshared?: boolean }) {
  return renderHook(
    () => useFoldedSubscription<{ tick: number }, number[]>({ query: TICK, variables: {} }, appendTick, opts),
    { wrapper },
  );
}

const subscribeCount = () => invokeMock.mock.calls.filter(([cmd]) => cmd === 'graphql_subscribe').length;

// Drive one specific connection, by the order its subscription was opened.
const emitOn = (idx: number, raw: string) => act(async () => channels[idx].onmessage!(raw));

const state = (r: {
  result: {
    current: { data?: number[] | undefined; connected: boolean; error: CombinedError | undefined; generation: number };
  };
}) => r.result.current;

describe('useFoldedSubscription', () => {
  beforeEach(() => {
    flushSubscriptionsSynchronously();
    invokeMock.mockReset();
    channels.length = 0;
    let id = 0;
    invokeMock.mockImplementation(async (cmd: string) => {
      if (cmd === 'graphql_subscribe') {
        id += 1;
        return id;
      }
      return undefined;
    });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('shares one connection between consumers of the same watch', async () => {
    const wrapper = makeWrapper();
    renderWatch(wrapper);
    renderWatch(wrapper);

    // urql keys on query + variables, so the second consumer rides the first's stream.
    await waitFor(() => expect(subscribeCount()).toBe(1));
  });

  it('gives an unshared consumer its own connection', async () => {
    const wrapper = makeWrapper();
    renderWatch(wrapper, { unshared: true });
    renderWatch(wrapper, { unshared: true });

    await waitFor(() => expect(subscribeCount()).toBe(2));
  });

  it('opens a stream of its own on reopen, and folds its replay onto nothing', async () => {
    const watch = renderWatch(makeWrapper(), { unshared: true });
    await waitFor(() => expect(channels.length).toBe(1));
    await emitOn(0, OPEN);
    await emitOn(0, NEXT(1));
    expect(state(watch).data).toEqual([1]);

    act(() => watch.result.current.reopen());
    await waitFor(() => expect(channels.length).toBe(2));
    expect(state(watch).data).toBeUndefined();

    await emitOn(1, OPEN);
    await emitOn(1, NEXT(1));
    expect(state(watch).data).toEqual([1]);
    // The first stream is closed: a late frame on it folds nowhere.
    await emitOn(0, NEXT(2));
    expect(state(watch).data).toEqual([1]);
  });

  it('lists again for an unshared consumer that remounts beside a live one', async () => {
    // A popover closing and reopening while the page keeps the same watch: a shared
    // stream would hand the remounted consumer no snapshot, leaving it to fold later
    // deltas onto nothing.
    const wrapper = makeWrapper();
    const page = renderWatch(wrapper, { unshared: true });
    const popover = renderWatch(wrapper, { unshared: true });
    await waitFor(() => expect(channels.length).toBe(2));

    await emitOn(0, OPEN);
    await emitOn(0, NEXT(1));
    await emitOn(1, OPEN);
    await emitOn(1, NEXT(1));
    expect(state(popover).data).toEqual([1]);

    popover.unmount();
    const reopened = renderWatch(wrapper, { unshared: true });
    await waitFor(() => expect(channels.length).toBe(3));

    // Its own connection, so the server lists from cold into it.
    await emitOn(2, OPEN);
    await emitOn(2, NEXT(1));
    expect(state(reopened).data).toEqual([1]);
    expect(state(page).data).toEqual([1]);
  });

  it('is disconnected with no data before the connection opens', async () => {
    const r = renderWatch();
    await waitFor(() => expect(channels.length).toBeGreaterThan(0)); // the exchange dialed
    expect(state(r).data).toBeUndefined();
    expect(state(r).connected).toBe(false);
  });

  it('reports connected with undefined data on an empty snapshot (gap 1)', async () => {
    const r = renderWatch();
    await waitFor(() => expect(channels.length).toBeGreaterThan(0));

    await emit(OPEN); // connection up, but the snapshot replays nothing
    expect(state(r).connected).toBe(true);
    expect(state(r).data).toBeUndefined();
  });

  it('accumulates delta frames once connected', async () => {
    const r = renderWatch();
    await waitFor(() => expect(channels.length).toBeGreaterThan(0));

    await emit(OPEN);
    await emit(NEXT(1));
    await emit(NEXT(2));
    expect(state(r).data).toEqual([1, 2]);
    expect(state(r).connected).toBe(true);
  });

  it('keeps last-known data but flips connected false on a drop (gap 2)', async () => {
    vi.useFakeTimers();
    const r = renderWatch();
    await vi.waitFor(() => expect(channels.length).toBeGreaterThan(0));

    await emit(OPEN);
    await emit(NEXT(1));
    await emit(NEXT(2));

    await emit(JSON.stringify({ type: 'complete' })); // transport drops
    expect(state(r).connected).toBe(false);
    expect(state(r).data).toEqual([1, 2]); // still shown through the outage
  });

  // Local-Server ends a subscription whose watch died with one errors-only frame
  // (SubscriptionFailureExtension) before the transport completes. That is a drop with a
  // reason: the rows already sent are still the last thing that was true, so they
  // must survive it exactly as they survive a transport drop, and must not be
  // folded a second time — the reconnect that follows brings a fresh snapshot.
  it('keeps last-known data once, when a watch reports its terminal error', async () => {
    vi.useFakeTimers();
    const r = renderWatch();
    await vi.waitFor(() => expect(channels.length).toBeGreaterThan(0));

    await emit(OPEN);
    await emit(NEXT(1));
    await emit(NEXT(2));

    await emit(
      JSON.stringify({
        type: 'next',
        payload: {
          errors: [{ message: 'Cluster watch ended: watch too old' }],
          data: null,
          extensions: { subscriptionFailed: 'stream' },
        },
      }),
    );
    expect(state(r).data).toEqual([1, 2]);
    expect(state(r).connected).toBe(false);
  });

  it('reports a failed watch until a later healthy snapshot clears its error', async () => {
    vi.useFakeTimers();
    const r = renderWatch();
    await vi.waitFor(() => expect(channels.length).toBeGreaterThan(0));
    expect(state(r).error).toBeUndefined(); // loading, not failed

    // The watch dies before its snapshot lands.
    await emit(OPEN);
    await emit(
      JSON.stringify({
        type: 'next',
        payload: {
          errors: [{ message: 'cache never synced' }],
          data: null,
          extensions: { subscriptionFailed: 'stream' },
        },
      }),
    );
    expect(state(r).error?.graphQLErrors[0].message).toBe('cache never synced');
    expect(state(r).data).toBeUndefined();

    // The reconnect opens: still failed, since the server may kill it again.
    await vi.advanceTimersByTimeAsync(1_000);
    await vi.waitFor(() => expect(channels.length).toBe(2));
    await emit(OPEN);
    expect(state(r).error?.graphQLErrors[0].message).toBe('cache never synced');

    await emit(NEXT(1));
    expect(state(r).error).toBeUndefined();
    expect(state(r).data).toEqual([1]);
  });

  it("reports a transport that cannot open, until the reconnect's open", async () => {
    vi.useFakeTimers();
    const r = renderWatch();
    await vi.waitFor(() => expect(channels.length).toBeGreaterThan(0));

    await emit(JSON.stringify({ type: 'error', payload: 'Local-Server unreachable' }));
    expect(state(r).error?.networkError?.message).toBe('Local-Server unreachable');
    expect(state(r).data).toBeUndefined();

    await vi.advanceTimersByTimeAsync(1_000);
    await vi.waitFor(() => expect(channels.length).toBe(2));
    await emit(OPEN);
    expect(state(r).error).toBeUndefined();
  });

  it('rebuilds from scratch on reconnect — prior-connection state cannot linger', async () => {
    vi.useFakeTimers();
    const r = renderWatch();
    await vi.waitFor(() => expect(channels.length).toBeGreaterThan(0));

    await emit(OPEN);
    await emit(NEXT(1));
    await emit(NEXT(2));
    expect(state(r).data).toEqual([1, 2]);
    const first = state(r).generation;

    await emit(JSON.stringify({ type: 'complete' }));
    await vi.advanceTimersByTimeAsync(1_000); // backoff → reconnect dials
    await vi.waitFor(() => expect(channels.length).toBe(2));

    await emit(OPEN); // reconnect opens: masks stale data until the replay folds
    expect(state(r).connected).toBe(true);
    expect(state(r).data).toBeUndefined();
    expect(state(r).generation).toBeGreaterThan(first);

    await emit(NEXT(7)); // replayed snapshot has only object 7
    expect(state(r).data).toEqual([7]); // [1,2] are gone, not [1,2,7]
  });

  it("shows what its reducer's restart makes of the last result through a reconnect, and folds onto it", async () => {
    vi.useFakeTimers();
    const appendRestarting = Object.assign(
      (prev: number[] | undefined, frames: { tick: number }[]) => appendTick(prev, frames),
      {
        restart: (last: number[]) => [...last, 0],
      },
    );
    const r = renderHook(
      () => useFoldedSubscription<{ tick: number }, number[]>({ query: TICK, variables: {} }, appendRestarting),
      { wrapper: makeWrapper() },
    );
    await vi.waitFor(() => expect(channels.length).toBeGreaterThan(0));
    await emit(OPEN);
    await emit(NEXT(1));

    await emit(JSON.stringify({ type: 'complete' }));
    await vi.advanceTimersByTimeAsync(1_000);
    await vi.waitFor(() => expect(channels.length).toBe(2));
    await emit(OPEN);
    expect(state(r).data).toEqual([1, 0]);

    await emit(NEXT(7));
    expect(state(r).data).toEqual([1, 0, 7]);
  });

  it("masks the last variables' result once the variables change, restart or not", async () => {
    vi.useFakeTimers();
    const appendRestarting = Object.assign(
      (prev: number[] | undefined, frames: { tick: number }[]) => appendTick(prev, frames),
      { restart: (last: number[]) => last },
    );
    const shownFor: [string, number[] | undefined][] = [];
    const r = renderHook(
      ({ id }: { id: string }) => {
        const watch = useFoldedSubscription<{ tick: number }, number[]>(
          { query: TICK, variables: { id } },
          appendRestarting,
        );
        // Committed renders alone: a render the request key's update restarts is discarded.
        useEffect(() => {
          shownFor.push([id, watch.data]);
        });
        return watch;
      },
      { wrapper: makeWrapper(), initialProps: { id: 'a' } },
    );
    await vi.waitFor(() => expect(channels.length).toBeGreaterThan(0));
    await emit(OPEN);
    await emit(NEXT(1));
    expect(state(r).data).toEqual([1]);

    r.rerender({ id: 'b' });
    expect(shownFor.filter(([id, data]) => id === 'b' && data)).toEqual([]);
  });

  it('resets to empty on a reconnect whose replayed snapshot is empty', async () => {
    vi.useFakeTimers();
    const r = renderWatch();
    await vi.waitFor(() => expect(channels.length).toBeGreaterThan(0));

    await emit(OPEN);
    await emit(NEXT(1));
    expect(state(r).data).toEqual([1]);

    await emit(JSON.stringify({ type: 'complete' }));
    await vi.advanceTimersByTimeAsync(1_000);
    await vi.waitFor(() => expect(channels.length).toBe(2));

    await emit(OPEN); // everything was deleted during the outage
    expect(state(r).connected).toBe(true);
    expect(state(r).data).toBeUndefined();
  });

  // A variables change is a new operation: its first frame folds onto nothing, and the
  // old operation's data never shows through — e.g. chat, where each request changes
  // `variables`, must not append a later response's first chunk to the previous one.
  it("does not carry a prior operation's accumulator when variables change (P1)", async () => {
    const r = renderHook(
      ({ n }: { n: number }) =>
        useFoldedSubscription<{ tick: number }, number[]>({ query: TICK, variables: { n } }, appendTick),
      { wrapper: makeWrapper(), initialProps: { n: 1 } },
    );
    await waitFor(() => expect(channels.length).toBeGreaterThan(0));
    await emit(OPEN);
    await emit(NEXT(1));
    await emit(NEXT(2));
    expect(state(r).data).toEqual([1, 2]);

    act(() => r.rerender({ n: 2 })); // new variables ⇒ urql starts a new operation
    await waitFor(() => expect(channels.length).toBe(2));

    await emit(OPEN); // the new operation's connection opens
    expect(state(r).connected).toBe(true);
    expect(state(r).data).toBeUndefined(); // the old [1,2] must not show through

    await emit(NEXT(9));
    expect(state(r).data).toEqual([9]); // fresh — not [1, 2, 9]
  });

  // The silent case: a replacement operation that never emits. Nothing after the rerender
  // is allowed to be what clears the old rows.
  it('drops its data as soon as variables change, before the new operation emits', async () => {
    const r = renderHook(
      ({ n }: { n: number }) =>
        useFoldedSubscription<{ tick: number }, number[]>({ query: TICK, variables: { n } }, appendTick),
      { wrapper: makeWrapper(), initialProps: { n: 1 } },
    );
    await waitFor(() => expect(channels.length).toBeGreaterThan(0));
    await emit(OPEN);
    await emit(NEXT(1));
    expect(state(r).data).toEqual([1]);

    act(() => r.rerender({ n: 2 }));
    expect(state(r).data).toBeUndefined();
  });

  it('drops its data as soon as it pauses', async () => {
    const r = renderHook(
      ({ paused }: { paused: boolean }) =>
        useFoldedSubscription<{ tick: number }, number[]>({ query: TICK, variables: {}, pause: paused }, appendTick),
      { wrapper: makeWrapper(), initialProps: { paused: false } },
    );
    await waitFor(() => expect(channels.length).toBeGreaterThan(0));
    await emit(OPEN);
    await emit(NEXT(1));
    expect(state(r).data).toEqual([1]);

    act(() => r.rerender({ paused: true }));
    expect(state(r).data).toBeUndefined();
  });

  // Pausing tears the subscription down; re-executing the same op key starts clean.
  it('does not reuse a retained accumulator when the same operation pauses and reopens (P2)', async () => {
    const r = renderHook(
      ({ paused }: { paused: boolean }) =>
        useFoldedSubscription<{ tick: number }, number[]>({ query: TICK, variables: {}, pause: paused }, appendTick),
      { wrapper: makeWrapper(), initialProps: { paused: false } },
    );
    await waitFor(() => expect(channels.length).toBeGreaterThan(0));
    await emit(OPEN);
    await emit(NEXT(1));
    await emit(NEXT(2));
    expect(state(r).data).toEqual([1, 2]);

    act(() => r.rerender({ paused: true })); // teardown (urql retains the accumulator)
    act(() => r.rerender({ paused: false })); // re-execute the same op key
    await waitFor(() => expect(channels.length).toBe(2));

    await emit(OPEN);
    expect(state(r).connected).toBe(true);
    expect(state(r).data).toBeUndefined(); // the retained [1,2] must not survive

    await emit(NEXT(9));
    expect(state(r).data).toEqual([9]); // fresh — not [1, 2, 9]
  });

  // Frames arrive one per IPC task, so a snapshot of N objects is N frames. The hook folds
  // each as it lands but publishes once per flush, so consumers render (and re-sort) once.
  describe('batching', () => {
    // Capture the scheduled flush instead of running it.
    let flush: (() => void) | undefined;
    beforeEach(() => {
      flush = undefined;
      setSubscriptionFlushScheduler((fn) => {
        flush = fn;
        return () => {
          flush = undefined;
        };
      });
    });

    it('publishes the frames received since the last flush in one render', async () => {
      const renders = vi.fn();
      const r = renderHook(
        () => {
          renders();
          return useFoldedSubscription<{ tick: number }, number[]>({ query: TICK, variables: {} }, appendTick);
        },
        { wrapper: makeWrapper() },
      );
      await waitFor(() => expect(channels.length).toBeGreaterThan(0));
      await emit(OPEN);
      renders.mockClear();

      await emit(NEXT(1));
      await emit(NEXT(2));
      await emit(NEXT(3));
      expect(renders).not.toHaveBeenCalled();
      expect(state(r).data).toBeUndefined();

      act(() => flush!());
      expect(renders).toHaveBeenCalledTimes(1);
      expect(state(r).data).toEqual([1, 2, 3]);
    });

    // One fold per flush, so a reducer copies its map once per batch, not once per frame.
    it('reduces the batch in one call', async () => {
      const reduce = vi.fn(appendTick);
      const r = renderHook(
        () => useFoldedSubscription<{ tick: number }, number[]>({ query: TICK, variables: {} }, reduce),
        {
          wrapper: makeWrapper(),
        },
      );
      await waitFor(() => expect(channels.length).toBeGreaterThan(0));
      await emit(OPEN);
      await emit(NEXT(1));
      await emit(NEXT(2));
      expect(reduce).not.toHaveBeenCalled();

      act(() => flush!());
      expect(reduce).toHaveBeenCalledTimes(1);
      expect(reduce).toHaveBeenLastCalledWith(undefined, [{ tick: 1 }, { tick: 2 }]);
      expect(state(r).data).toEqual([1, 2]);
    });

    // A dead connection's frames never reach the reducer: the new connection replays everything.
    it('drops frames received before a reconnect that lands in the same batch', async () => {
      vi.useFakeTimers();
      const r = renderWatch();
      await vi.waitFor(() => expect(channels.length).toBeGreaterThan(0));
      await emit(OPEN);
      await emit(NEXT(1));
      act(() => flush!());
      expect(state(r).data).toEqual([1]);

      await emit(NEXT(2)); // pending when the transport drops
      await emit(JSON.stringify({ type: 'complete' }));
      await vi.advanceTimersByTimeAsync(1_000);
      await vi.waitFor(() => expect(channels.length).toBe(2));
      await emit(OPEN);
      await emit(NEXT(7));
      act(() => flush!());
      expect(state(r).data).toEqual([7]); // not [1, 2, 7], not [2, 7]
    });

    // The dead connection's flush is cancelled with its frames. Left scheduled, it would run
    // after the reconnect's own flush had emptied the queue and fold an empty batch — which
    // `perFrame` reads as `frames[0]` being undefined.
    it('cancels the pending flush of the connection it drops', async () => {
      vi.useFakeTimers();
      const queued: (() => void)[] = [];
      setSubscriptionFlushScheduler((fn) => {
        queued.push(fn);
        return () => {
          const i = queued.indexOf(fn);
          if (i >= 0) queued.splice(i, 1);
        };
      });
      const reduce = vi.fn(appendTick);
      const r = renderHook(
        () => useFoldedSubscription<{ tick: number }, number[]>({ query: TICK, variables: {} }, reduce),
        { wrapper: makeWrapper() },
      );
      await vi.waitFor(() => expect(channels.length).toBeGreaterThan(0));
      await emit(OPEN);
      await emit(NEXT(1)); // schedules a flush that never runs

      await emit(JSON.stringify({ type: 'complete' }));
      await vi.advanceTimersByTimeAsync(1_000);
      await vi.waitFor(() => expect(channels.length).toBe(2));
      await emit(OPEN);
      await emit(NEXT(7));

      expect(queued).toHaveLength(1);
      act(() => queued.splice(0).forEach((fn) => fn()));
      expect(reduce).toHaveBeenCalledTimes(1);
      expect(reduce).toHaveBeenLastCalledWith(undefined, [{ tick: 7 }]);
      expect(state(r).data).toEqual([7]);
    });
  });
});

// A state watch's fold: each frame is the whole value, and a reconnect keeps the last.
const lastTick = Object.assign((_prev: number | undefined, frames: { tick: number }[]) => frames.at(-1)!.tick, {
  restart: (last: number) => last,
});

// A collection watch's fold over ticks: a positive tick adds a row, 0 is the Bookmark.
const listTicks = collectionWatchReducer(({ tick }: { tick: number }) =>
  tick === 0 ? { type: 'Bookmark', id: null, item: null } : { type: 'Added', id: String(tick), item: tick },
);

const COMPLETE = JSON.stringify({ type: 'complete' });
const REFUSED = JSON.stringify({
  type: 'next',
  payload: { errors: [{ message: 'forbidden' }], data: null, extensions: { subscriptionFailed: 'stream' } },
});

describe('the hold through a reconnect', () => {
  beforeEach(() => {
    flushSubscriptionsSynchronously();
    invokeMock.mockReset();
    channels.length = 0;
    invokeMock.mockImplementation(async () => channels.length);
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  const renderState = (opts?: { unshared?: boolean; keepRefused?: boolean }) =>
    renderHook(() => useFoldedSubscription<{ tick: number }, number>({ query: TICK, variables: {} }, lastTick, opts), {
      wrapper: makeWrapper(),
    });

  const renderList = () =>
    renderHook(() => useFoldedSubscription({ query: TICK, variables: {} }, listTicks), { wrapper: makeWrapper() });

  const rows = (r: ReturnType<typeof renderList>) => [...(r.result.current.data?.items.values() ?? [])];

  // Opens the first stream and delivers `ticks` on it.
  async function open(...ticks: number[]) {
    await vi.waitFor(() => expect(channels.length).toBe(1));
    await act(async () => [OPEN, ...ticks.map(NEXT)].forEach((raw) => liveChannel().onmessage!(raw)));
  }

  // Drops the stream and opens the retry.
  async function reconnect() {
    await emit(COMPLETE);
    await vi.advanceTimersByTimeAsync(1_000);
    await vi.waitFor(() => expect(channels.length).toBe(2));
    await emit(OPEN);
  }

  it("keeps a state watch's last value until the replay's frame, as reconnecting", async () => {
    const r = renderState();
    await vi.waitFor(() => expect(channels.length).toBe(1));
    expect(r.result.current.phase).toBe('connecting');
    await emit(OPEN);
    expect(r.result.current.phase).toBe('connecting');
    await emit(NEXT(1));
    expect(r.result.current).toMatchObject({ data: 1, phase: 'live' });

    await emit(COMPLETE);
    expect(r.result.current).toMatchObject({ data: 1, phase: 'reconnecting' });
    await vi.advanceTimersByTimeAsync(1_000);
    await vi.waitFor(() => expect(channels.length).toBe(2));
    await emit(OPEN);
    expect(r.result.current).toMatchObject({ data: 1, phase: 'reconnecting' });

    await emit(NEXT(2));
    expect(r.result.current).toMatchObject({ data: 2, phase: 'live' });
  });

  it('is connecting through the replay of a watch whose reducer does not restart', async () => {
    const r = renderWatch();
    await open(1);
    expect(r.result.current.phase).toBe('live');

    await reconnect();
    expect(r.result.current.data).toBeUndefined();
    expect(r.result.current.phase).toBe('connecting');
  });

  it("reads a collection watch as reconnecting through its replay, and live at the replay's Bookmark", async () => {
    const r = renderList();
    await open(1);
    expect(r.result.current.phase).toBe('connecting');
    await emit(NEXT(0));
    expect(r.result.current.phase).toBe('live');

    await reconnect();
    expect(r.result.current.phase).toBe('reconnecting');
    await emit(NEXT(2));
    expect(rows(r)).toEqual([1]);
    expect(r.result.current.phase).toBe('reconnecting');

    await emit(NEXT(0));
    expect(rows(r)).toEqual([2]);
    expect(r.result.current.phase).toBe('live');
  });

  it('keeps the last result through a reopen, as reconnecting, until the new stream delivers', async () => {
    const r = renderState({ unshared: true });
    await open(1);

    act(() => r.result.current.reopen());
    await vi.waitFor(() => expect(channels.length).toBe(2));
    expect(r.result.current).toMatchObject({ data: 1, phase: 'reconnecting' });

    await emitOn(1, OPEN);
    expect(r.result.current).toMatchObject({ data: 1, phase: 'reconnecting' });
    await emitOn(1, NEXT(2));
    expect(r.result.current).toMatchObject({ data: 2, phase: 'live' });
  });

  const renderKeyed = (initial: { id: string; paused?: boolean }) =>
    renderHook(
      ({ id, paused }: { id: string; paused?: boolean }) =>
        useFoldedSubscription<{ tick: number }, number>({ query: TICK, variables: { id }, pause: paused }, lastTick),
      { wrapper: makeWrapper(), initialProps: initial },
    );

  it('serves no held result under variables it left and came back to', async () => {
    const r = renderKeyed({ id: 'a' });
    await open(1);
    expect(r.result.current.data).toBe(1);

    act(() => r.rerender({ id: 'b' }));
    expect(r.result.current.data).toBeUndefined();
    act(() => r.rerender({ id: 'a' }));
    expect(r.result.current.data).toBeUndefined();
    expect(r.result.current.phase).toBe('connecting');
  });

  it('holds nothing from before a pause', async () => {
    const r = renderKeyed({ id: 'a' });
    await open(1);

    act(() => r.rerender({ id: 'a', paused: true }));
    expect(r.result.current.data).toBeUndefined();
    act(() => r.rerender({ id: 'a', paused: false }));
    await vi.waitFor(() => expect(channels.length).toBe(2));
    await emitOn(1, OPEN);
    expect(r.result.current.data).toBeUndefined();
  });

  it('drops the held result when the replay is refused', async () => {
    const r = renderState();
    await open(1);
    await reconnect();
    expect(r.result.current.data).toBe(1);

    await emit(REFUSED);
    expect(r.result.current.data).toBeUndefined();
    expect(r.result.current.phase).toBe('failed');

    // The next retry opens: what was dropped stays dropped.
    await vi.advanceTimersByTimeAsync(2_000);
    await vi.waitFor(() => expect(channels.length).toBe(3));
    await emit(OPEN);
    expect(r.result.current.data).toBeUndefined();
    expect(r.result.current.phase).toBe('failed');

    await emit(NEXT(3));
    expect(r.result.current).toMatchObject({ data: 3, phase: 'live' });
  });

  it('drops a list whose replay is refused part way', async () => {
    const r = renderList();
    await open(1, 0);
    await reconnect();
    await emit(NEXT(2));
    expect(rows(r)).toEqual([1]);

    await emit(REFUSED);
    expect(rows(r)).toEqual([]);
    expect(r.result.current.phase).toBe('failed');
  });

  it('holds nothing refused across a reopen in the same batch', async () => {
    const r = renderState({ unshared: true });
    await open(1);
    await reconnect();

    await act(async () => {
      liveChannel().onmessage!(REFUSED);
      r.result.current.reopen();
    });
    expect(r.result.current.data).toBeUndefined();
  });

  it('keeps the last result of a live stream that Local-Server kills', async () => {
    const r = renderState();
    await open(1);

    await emit(REFUSED);
    expect(r.result.current).toMatchObject({ data: 1, phase: 'reconnecting' });
    expect(r.result.current.error?.graphQLErrors[0].message).toBe('forbidden');
  });

  it('keeps the held result when the replay loses its transport', async () => {
    const r = renderList();
    await open(1, 0);
    await reconnect();
    await emit(NEXT(2));

    await emit(COMPLETE);
    expect(rows(r)).toEqual([1]);
    expect(r.result.current.phase).toBe('reconnecting');
  });

  it('keeps a refused result under keepRefused, across a reopen too', async () => {
    const r = renderState({ unshared: true, keepRefused: true });
    await open(1);
    await reconnect();

    await emit(REFUSED);
    expect(r.result.current).toMatchObject({ data: 1, phase: 'reconnecting' });
    expect(r.result.current.error?.graphQLErrors[0].message).toBe('forbidden');

    act(() => r.result.current.reopen());
    await vi.waitFor(() => expect(channels.length).toBe(3));
    expect(r.result.current).toMatchObject({ data: 1, phase: 'reconnecting' });
  });

  // A refusal right behind the replay's last frame, with that frame still queued.
  describe('with the flush deferred', () => {
    let flush: (() => void) | undefined;
    beforeEach(() => {
      flush = undefined;
      setSubscriptionFlushScheduler((fn) => {
        flush = fn;
        return () => {
          flush = undefined;
        };
      });
    });

    afterEach(() => {
      flushSubscriptionsSynchronously();
    });

    const deliverThenRefuse = (...ticks: number[]) =>
      act(async () => [...ticks.map(NEXT), REFUSED].forEach((raw) => liveChannel().onmessage!(raw)));

    it("keeps a state watch's replay, refused while its frame waits to fold", async () => {
      const r = renderState();
      await vi.waitFor(() => expect(channels.length).toBe(1));
      await emit(OPEN);
      await emit(NEXT(1));
      act(() => flush!());
      await reconnect();

      await deliverThenRefuse(2);
      expect(flush).toBeUndefined();
      expect(r.result.current).toMatchObject({ data: 2, phase: 'reconnecting' });
    });

    it("keeps a list's replay, refused while its Bookmark waits to fold", async () => {
      const r = renderList();
      await vi.waitFor(() => expect(channels.length).toBe(1));
      await emit(OPEN);
      await emit(NEXT(1));
      await emit(NEXT(0));
      act(() => flush!());
      await reconnect();

      await deliverThenRefuse(2, 0);
      expect(rows(r)).toEqual([2]);
      expect(r.result.current.phase).toBe('reconnecting');
    });
  });

  it('is failed while a watch that never listed whole carries an error', async () => {
    const r = renderList();
    await vi.waitFor(() => expect(channels.length).toBe(1));
    await emit(OPEN);
    await emit(REFUSED);
    expect(r.result.current.phase).toBe('failed');
  });
});

// `context` is part of UseSubscriptionArgs, so it has to reach the exchanges — a wrapper
// that accepted it and dropped it would fail silently.
describe('operation context', () => {
  // Records what each subscription operation carried, and answers nothing.
  const captureExchange =
    (seen: OperationContext[]): Exchange =>
    () =>
    (ops$) =>
      pipe(
        ops$,
        tap((op) => {
          if (op.kind === 'subscription') seen.push(op.context);
        }),
        filter(() => false),
      ) as unknown as Source<OperationResult>;

  function renderWithContext(seen: OperationContext[], initial: Partial<OperationContext>) {
    const client = new Client({ url: 'tauri://graphql', exchanges: [captureExchange(seen)] });
    return renderHook(
      ({ ctx }: { ctx: Partial<OperationContext> }) =>
        useFoldedSubscription<{ tick: number }, number[]>({ query: TICK, variables: {}, context: ctx }, appendTick),
      {
        wrapper: ({ children }: { children: ReactNode }) => createElement(Provider, { value: client }, children),
        initialProps: { ctx: initial },
      },
    );
  }

  it('forwards it to the exchanges', async () => {
    const seen: OperationContext[] = [];
    renderWithContext(seen, { requestPolicy: 'network-only' });
    await waitFor(() => expect(seen).toHaveLength(1));
    expect(seen[0].requestPolicy).toBe('network-only');
  });

  it('re-executes when it changes', async () => {
    const seen: OperationContext[] = [];
    const r = renderWithContext(seen, { requestPolicy: 'network-only' });
    await waitFor(() => expect(seen).toHaveLength(1));

    act(() => r.rerender({ ctx: { requestPolicy: 'cache-and-network' } }));
    await waitFor(() => expect(seen).toHaveLength(2));
    expect(seen[1].requestPolicy).toBe('cache-and-network');
  });
});

// The production scheduler. A minimized window gets no animation frames, so the frames
// every watch is queueing have to reach the reducer some other way.
describe('scheduleFlush', () => {
  // The stubs replaced the fake timers' frame functions: put those back first,
  // so the real ones come back after them.
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it('flushes on the animation frame when the window is drawing', () => {
    vi.useFakeTimers();
    const frames: (() => void)[] = [];
    vi.stubGlobal('requestAnimationFrame', (fn: () => void) => frames.push(fn));
    vi.stubGlobal('cancelAnimationFrame', () => {});
    const flush = vi.fn();

    scheduleFlush(flush);
    frames[0]();
    expect(flush).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(10_000); // the fallback was cancelled by the frame that ran
    expect(flush).toHaveBeenCalledTimes(1);
  });

  it('flushes on the fallback timer when no animation frame arrives', () => {
    vi.useFakeTimers();
    vi.stubGlobal('requestAnimationFrame', () => 0); // suspended: never calls back
    vi.stubGlobal('cancelAnimationFrame', () => {});
    const flush = vi.fn();

    scheduleFlush(flush);
    expect(flush).not.toHaveBeenCalled();

    vi.advanceTimersByTime(1_000);
    expect(flush).toHaveBeenCalledTimes(1);
  });

  it('cancels both paths', () => {
    vi.useFakeTimers();
    let frame: (() => void) | undefined;
    vi.stubGlobal('requestAnimationFrame', (fn: () => void) => {
      frame = fn;
      return 1;
    });
    vi.stubGlobal('cancelAnimationFrame', () => {
      frame = undefined;
    });
    const flush = vi.fn();

    scheduleFlush(flush)();
    frame?.();
    vi.advanceTimersByTime(10_000);
    expect(flush).not.toHaveBeenCalled();
  });
});

describe('hasSnapshot', () => {
  it('holds only once the first delivery has landed', () => {
    expect(hasSnapshot('connecting')).toBe(false);
    expect(hasSnapshot('failed')).toBe(false);
    expect(hasSnapshot('reconnecting')).toBe(true);
    expect(hasSnapshot('live')).toBe(true);
  });
});

describe('snapshotState', () => {
  it('tells a watch still loading from one refused before its first delivery', () => {
    expect(snapshotState('connecting')).toBe('loading');
    expect(snapshotState('failed')).toBe('failed');
    expect(snapshotState('reconnecting')).toBe('held');
    expect(snapshotState('live')).toBe('held');
  });
});

describe('combinePhases', () => {
  it('answers the phase furthest from live', () => {
    expect(combinePhases()).toBe('live');
    expect(combinePhases('live', 'live')).toBe('live');
    expect(combinePhases('live', 'reconnecting')).toBe('reconnecting');
    expect(combinePhases('reconnecting', 'connecting', 'live')).toBe('connecting');
    expect(combinePhases('connecting', 'failed', 'live')).toBe('failed');
  });
});
