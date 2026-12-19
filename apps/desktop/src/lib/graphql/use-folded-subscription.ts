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

// App-wide wrapper over an urql subscription: folds frames through a caller's reducer,
// exposes `connected` and `error` from the transport-status side-channel, and resets
// the accumulator across reconnects, or restarts it where the caller says how.
//
// Frames arrive one per IPC task — a snapshot of N objects is N frames — so they are
// collected as they land and reduced once per animation frame, as a batch. A reducer
// copies its map once per batch, and consumers render, rebuild and re-sort once per
// flush, not once per object.
//
// The reset is generation-gated two ways off the same counter (fold onto the reducer's
// `restart` on tag mismatch; exposed `data` restarted or masked while the tag is stale),
// so it's order-independent between side-channel notify and frame.
// See docs/adr/2026-08-09-transport-status-generation.md
import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from 'react';
import { createRequest, useClient } from 'urql';
import type { AnyVariables, CombinedError, UseSubscriptionArgs } from 'urql';
import { pipe, subscribe } from 'wonka';

import { getStatus, subscribeStatus } from './transport-status';
import type { TransportStatus } from './transport-status';

// A result tagged with the request's own key and the connection generation it folded
// under; comparing tags is how a reconnect's snapshot replaces prior state without a
// synthetic frame.
type Generational<Result> = { key: number; generation: number; result: Result };

// Runs `flush` later, once; returns a cancel.
type FlushScheduler = (flush: () => void) => () => void;

// Ceiling on how long a batch waits when the display isn't pacing us. Loose enough
// that a visible window always flushes on its frame instead.
const HIDDEN_FLUSH_MS = 250;

// Paces on the display, with a timer underneath it: a minimized or hidden window gets
// no animation frames at all, and every subscription's queue would grow until it came back.
export const scheduleFlush: FlushScheduler = (flush) => {
  // Declared before `run` so a scheduler that calls back synchronously (a stub, a
  // polyfill) reads initialized handles rather than hitting the temporal dead zone.
  let frame: number;
  let timer: ReturnType<typeof setTimeout>;
  const run = () => {
    cancelAnimationFrame(frame);
    clearTimeout(timer);
    flush();
  };
  frame = requestAnimationFrame(run);
  timer = setTimeout(run, HIDDEN_FLUSH_MS);
  return () => {
    cancelAnimationFrame(frame);
    clearTimeout(timer);
  };
};

let schedule: FlushScheduler = scheduleFlush;

// Test seam: `flushSubscriptionsSynchronously()` in `@/test-utils` makes every frame visible at once.
export function setSubscriptionFlushScheduler(next: FlushScheduler) {
  schedule = next;
}

// One hook instance's fold. `published` is the snapshot React reads; `pending` holds
// the frames received since, all from the connection `pendingGeneration` names.
type Store<Data, Result> = {
  published: Generational<Result> | undefined;
  pending: Data[];
  pendingGeneration: number;
  cancelFlush: () => void;
  listeners: Set<() => void>;
};

export type UseFoldedSubscriptionResponse<Result> = {
  data: Result | undefined;
  connected: boolean;
  /**
   * Why the subscription is failing: Local-Server's reason (`graphQLErrors`), until
   * the next healthy frame, or the transport's (`networkError`), until it opens again.
   * Set, it tells a broken subscription from one still loading: it keeps reconnecting
   * meanwhile, and `data`, if any, is last-known.
   */
  error: CombinedError | undefined;
  /** What `data` is: nothing whole yet, the last connection's standing in, or the live result. */
  phase: SubscriptionPhase;
  /** The connection the data folded under; it moves on every reconnect, a restarted Local-Server's included. */
  generation: number;
  /** Closes the stream and opens one of this instance's own, whose replay folds as a reconnect's does. */
  reopen: () => void;
};

export type SubscriptionOptions = {
  // Give this instance its own stream instead of sharing one with every other
  // consumer of the same subscription. urql keys an operation on query + variables alone,
  // so consumers share — and one that mounts into a stream already running never
  // sees the snapshot that opened it, leaving it to fold deltas onto nothing. Costs
  // a second cold list and a second connection per extra consumer, so it is the
  // caller's call: set it where a subscription has more than one and one can mount late (a
  // popover reopening), unless a provider above them all can hold the one subscription.
  unshared?: boolean;
  // Keep the last result when Local-Server refuses its replay, as `reconnecting` with the
  // `error` set, instead of dropping it. For a view that draws the error over what it holds.
  keepRefused?: boolean;
};

// Distinguishes one unshared instance from the next, added to the operation key so
// the key still moves with the variables. urql's own keys are hashes, so an offset
// is no more collision-prone than the hashing already is.
let nextInstance = 0;

// How much of a first delivery a result holds: `partial` before it is whole, `replaying`
// while a whole one stands in for a replay still building, `whole` after.
export type Delivery = 'partial' | 'replaying' | 'whole';

// Folds the frames received since the last flush — never empty — onto `prev`. `restart`,
// where set, is what a reconnect's stream folds onto, given the last stream's result, which
// stays on show meanwhile. Without it, a reconnect folds onto nothing and masks the last result.
// `delivery` says how much of a first delivery a result holds; without it, every result is whole.
export type SubscriptionReducer<Data, Result> = {
  (prev: Result | undefined, frames: Data[]): Result;
  restart?: (last: Result) => Result;
  delivery?: (result: Result) => Delivery;
};

function deliveryOf<Data, Result>({ delivery }: SubscriptionReducer<Data, Result>, result: Result): Delivery {
  return delivery?.(result) ?? 'whole';
}

// Whether Local-Server ended the connection in hand before `published` was whole under it:
// a refused replay, which holds nothing, and not a live stream that died, which keeps its
// result as last-known.
function isRefused<Data, Result>(
  { generation, failedGeneration }: TransportStatus,
  published: Generational<Result>,
  reduce: SubscriptionReducer<Data, Result>,
): boolean {
  if (failedGeneration === 0 || failedGeneration !== generation) return false;
  return published.generation !== generation || deliveryOf(reduce, published.result) !== 'whole';
}

// Lifts a per-frame step to a batch, for folds that are cheap per frame.
export function perFrame<Data, Result>(
  step: (prev: Result | undefined, data: Data) => Result,
): SubscriptionReducer<Data, Result> {
  return (prev, frames) => frames.slice(1).reduce<Result>(step, step(prev, frames[0]));
}

export function useFoldedSubscription<Data, Result, Variables extends AnyVariables = AnyVariables>(
  args: UseSubscriptionArgs<Variables, Data>,
  reduce: SubscriptionReducer<Data, Result>,
  { unshared = false, keepRefused = false }: SubscriptionOptions = {},
): UseFoldedSubscriptionResponse<Result> {
  const client = useClient();

  // Fixed until a reopen, so its key still moves with the variables.
  const [instance, setInstance] = useState(() => {
    if (!unshared) return 0;
    nextInstance += 1;
    return nextInstance;
  });
  const reopen = useCallback(() => {
    nextInstance += 1;
    setInstance(nextInstance);
  }, []);

  // Same op key ⇒ same request object, so a caller passing a fresh `variables` literal
  // each render (chat) does not resubscribe.
  const shared = createRequest(args.query, args.variables);
  const next = instance ? { ...shared, key: shared.key + instance } : shared;
  const [request, setRequest] = useState(next);
  if (request.key !== next.key) setRequest(next);
  const { key } = request;
  // The request's own key, without the instance offset: what is held belongs to the
  // question asked, not to the stream that answered it.
  const ownKey = shared.key;

  const [store] = useState<Store<Data, Result>>(() => ({
    published: undefined,
    pending: [],
    pendingGeneration: 0,
    cancelFlush: () => {},
    listeners: new Set(),
  }));

  // The fold always uses the latest reducer (its closure may read props).
  const [reduceRef] = useState(() => ({ current: reduce }));
  useEffect(() => {
    reduceRef.current = reduce;
  });

  // Folds what is pending into `published` at once; set by the stream's effect.
  const [flushRef] = useState(() => ({ current: () => {} }));

  const status = useSyncExternalStore(
    useCallback(
      (onChange) =>
        subscribeStatus(key, () => {
          // A refused replay drops what is held as it fails, not at the next render: a
          // reopen in the same batch moves to a stream whose status shows no failure.
          const current = getStatus(key);
          // Frames queued under the failed connection are part of its replay, maybe all of
          // it: fold them first, or a replay delivered whole would read as refused.
          const failed = current.failedGeneration === current.generation;
          if (failed && store.pending.length > 0 && store.pendingGeneration === current.generation) {
            store.cancelFlush();
            flushRef.current();
          }
          const { published } = store;
          if (!keepRefused && published && isRefused(current, published, reduceRef.current)) {
            store.cancelFlush();
            store.pending = [];
            store.published = undefined;
            store.listeners.forEach((notify) => notify());
          }
          onChange();
        }),
      [key, keepRefused, store, reduceRef, flushRef],
    ),
    () => getStatus(key),
  );

  // `context` rides along to the exchanges. Like urql's own hook, it is compared by
  // identity: a caller passing a fresh literal each render resubscribes each render.
  const { pause, context } = args;
  useEffect(() => {
    if (pause) return undefined;
    const flush = () => {
      const frames = store.pending;
      store.pending = [];
      const { published, pendingGeneration: generation } = store;
      // Frames from a newer connection than the accumulator ⇒ fold onto a restart.
      let base: Result | undefined;
      if (published) {
        base = published.generation === generation ? published.result : reduceRef.current.restart?.(published.result);
      }
      store.published = { key: ownKey, generation, result: reduceRef.current(base, frames) };
      store.listeners.forEach((notify) => notify());
    };
    flushRef.current = flush;
    const { unsubscribe } = pipe(
      client.executeSubscription(request, context),
      subscribe((res) => {
        if (!res.data) return;
        const { generation } = getStatus(key);
        // A reconnect mid-batch: the dead connection's frames are dropped, since the new
        // one replays everything. Its flush goes with them — left scheduled, it would run
        // after this frame's own flush and hand the reducer an empty batch.
        if (store.pendingGeneration !== generation) {
          store.cancelFlush();
          store.pending = [];
        }
        store.pendingGeneration = generation;
        store.pending.push(res.data);
        // Test the queue, not the cancel: a synchronous scheduler flushes before returning.
        if (store.pending.length === 1) store.cancelFlush = schedule(flush);
      }),
    );
    return () => {
      unsubscribe();
      store.cancelFlush();
      store.pending = [];
    };
  }, [client, request, key, ownKey, pause, context, store, reduceRef, flushRef]);

  // A pause or other variables drop what is held. A reopen asks the same question on a
  // new stream, so its result stays to be restarted.
  useEffect(
    () => () => {
      store.published = undefined;
    },
    [store, ownKey, pause],
  );

  const published = useSyncExternalStore(
    useCallback(
      (onChange) => {
        store.listeners.add(onChange);
        return () => store.listeners.delete(onChange);
      },
      [store],
    ),
    () => store.published,
  );

  // No data yet: a result folded under other variables, or one whose replay Local-Server
  // refused, tested here too since a refusal can land before the status listener subscribes.
  // A dropped connection's result shows as the reducer restarts it, so it reads as replaying;
  // with no `restart` it is no data either (its snapshot not yet folded, or empty and never
  // will be).
  const own = published?.key === ownKey ? published : undefined;
  const shown = own && (keepRefused || !isRefused(status, own, reduce)) ? own : undefined;
  const stale = shown !== undefined && shown.generation !== status.generation;
  const { restart } = reduce;
  const data = useMemo(() => {
    if (!shown) return undefined;
    if (!stale) return shown.result;
    return restart?.(shown.result);
  }, [shown, stale, restart]);

  const phase = phaseOf(reduce, data, status, stale);

  return { data, connected: status.connected, error: status.error, phase, generation: status.generation, reopen };
}

// A subscription's rendering state. Before the first delivery is complete — transport
// still dialing, or its snapshot still arriving — it is `connecting`, or `failed` once
// the subscription has an error. `reconnecting` is a drop with last-known data held.
export type SubscriptionPhase = 'connecting' | 'failed' | 'reconnecting' | 'live';

// The phase of `data` as `reduce` folded it. `stale` says it is the last connection's result,
// standing in through a replay. Nothing whole yet is `connecting`, however long the transport
// has been up: `connected` flips on the open frame, which precedes the first row, so an
// empty list read off it would say "nothing here" over a set the server is still listing.
export function phaseOf<Data, Result>(
  reduce: SubscriptionReducer<Data, Result>,
  data: Result | undefined,
  { connected, error }: { connected: boolean; error?: CombinedError },
  stale = false,
): SubscriptionPhase {
  const delivered = data === undefined ? 'partial' : deliveryOf(reduce, data);
  if (delivered === 'partial') return error ? 'failed' : 'connecting';
  return connected && !stale && delivered === 'whole' ? 'live' : 'reconnecting';
}

// What a view waiting on a watch draws: `loading` before the first delivery, `failed`
// when it was refused before one, `held` once it is in hand. A view switches on it, so
// it says a read failed rather than spin on it.
export type SnapshotState = 'loading' | 'failed' | 'held';

export function snapshotState(phase: SubscriptionPhase): SnapshotState {
  switch (phase) {
    case 'connecting':
      return 'loading';
    case 'failed':
      return 'failed';
    case 'reconnecting':
    case 'live':
      return 'held';
  }
}

// Whether the first delivery is held. A consumer renders an empty state only then:
// before it, empty means not known yet. Between loading and failed, ask `snapshotState`.
export function hasSnapshot(phase: SubscriptionPhase): boolean {
  return snapshotState(phase) === 'held';
}

const PHASES: SubscriptionPhase[] = ['failed', 'connecting', 'reconnecting', 'live'];

// The phase of a read joined from several subscriptions: that of the one furthest from live.
export function combinePhases(...phases: SubscriptionPhase[]): SubscriptionPhase {
  return PHASES.find((phase) => phases.includes(phase)) ?? 'live';
}
