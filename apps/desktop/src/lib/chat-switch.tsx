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

// A switch in flight: a chat's sandbox, its permission mode and its model, and
// the sandbox default a new chat starts with. A message sent after a press runs
// under it, so Send and Ask again hold off from the press until the watch shows
// the chat, or the defaults, at the revision the mutation committed, or a later
// one. The mutation's
// answer is not enough: the watch's frame is a separate stream, and a send names
// the model the watch shows. A later revision may hold another window's switch
// over this one's.
// The provider sits above the routes, like the outbox, so a pane that remounts
// meanwhile still waits.
import { createContext, useContext, useEffect, useMemo, useState } from 'react';
import type { ReactNode } from 'react';

/**
 * A switch from its press until the watch shows what it committed. `revision`
 * is the newest revision a commit answered and `committed` the value it set;
 * `latest` is the value drawn meanwhile. The entry goes once the watch shows
 * `revision`, and with it the values it holds.
 */
type Switch = {
  /** Whether a commit is out. */
  out: boolean;
  revision?: number;
  committed?: unknown;
  latest?: unknown;
};

type InFlight = Record<string, Switch>;

/**
 * By switch whose mutation is out: the newest value switched to meanwhile, if
 * any. It goes once the mutation answers, so two of a switch's mutations are
 * never out at once, and none can land after a newer one.
 */
type Queued = Map<string, { next?: unknown }>;

/** By switch: how many mounted panes draw it. A key with none is absent. */
type Watchers = Map<string, number>;

type ChatSwitchContextValue = {
  inFlight: InFlight;
  setInFlight: (next: (current: InFlight) => InFlight) => void;
  queued: Queued;
  watchers: Watchers;
};

const ChatSwitchContext = createContext<ChatSwitchContextValue | null>(null);

export function ChatSwitchProvider({ children }: { children: ReactNode }) {
  const [inFlight, setInFlight] = useState<InFlight>({});
  const [queued] = useState<Queued>(() => new Map());
  const [watchers] = useState<Watchers>(() => new Map());
  const value = useMemo(() => ({ inFlight, setInFlight, queued, watchers }), [inFlight, queued, watchers]);
  return <ChatSwitchContext.Provider value={value}>{children}</ChatSwitchContext.Provider>;
}

function without(current: InFlight, key: string): InFlight {
  const next = { ...current };
  delete next[key];
  return next;
}

export type ChatSwitching<T> = {
  /** Whether a switch is in flight, or committed and not yet watched. */
  switching: boolean;
  /** The value drawn while `switching`, else undefined. */
  pending: T | undefined;
  switchTo: (value: T) => void;
};

/**
 * One switch of one chat, named by `key`, given the chat's revision the pane's
 * list watch shows. `commit` runs the mutation and answers the revision it
 * committed, or undefined when it failed; errorReportExchange reports the
 * failure. `merge` joins a value onto the one before it, for a switch whose value
 * is a patch; without it the newer value stands alone.
 */
export function useChatSwitch<T>(
  key: string,
  watchedRevision: number | undefined,
  commit: (value: T) => Promise<number | undefined>,
  merge: (before: T, next: T) => T = (_, next) => next,
): ChatSwitching<T> {
  const ctx = useContext(ChatSwitchContext);
  if (!ctx) throw new Error('useChatSwitch must be used within a ChatSwitchProvider');
  const { inFlight, setInFlight, queued, watchers } = ctx;
  const entry = inFlight[key];
  const revision = entry && !entry.out ? entry.revision : undefined;
  const landed = revision !== undefined && watchedRevision !== undefined && watchedRevision >= revision;

  // A switch pressed meanwhile is out again, and keeps its entry.
  useEffect(() => {
    if (landed) {
      setInFlight((current) => {
        const settled = current[key];
        return settled && !settled.out && settled.revision === revision ? without(current, key) : current;
      });
    }
  }, [landed, key, revision, setInFlight]);

  // A pane that mounts later opens its own list watch, whose snapshot follows a
  // commit that has answered, so the wait goes with the pane that started it. A
  // switch still in flight stays for the next pane, and goes when it answers if
  // none has mounted.
  useEffect(() => {
    watchers.set(key, (watchers.get(key) ?? 0) + 1);
    return () => {
      // The mount above set it.
      const left = watchers.get(key)! - 1;
      if (left > 0) watchers.set(key, left);
      else watchers.delete(key);
      setInFlight((current) => {
        const settled = current[key];
        return settled && !settled.out ? without(current, key) : current;
      });
    };
  }, [key, setInFlight, watchers]);

  // A switch made while one is out waits for its answer, then commits the newest
  // value. The wait ends with the newest commit that answered, a commit before
  // this press's included, since a later one that fails leaves it in the chat.
  const switchTo = (value: T) => {
    const onto = (before: unknown, next: T) => (before === undefined ? next : merge(before as T, next));
    setInFlight((current) => ({
      ...current,
      [key]: { ...current[key], out: true, latest: onto(current[key]?.latest, value) },
    }));
    const out = queued.get(key);
    if (out) {
      out.next = onto(out.next, value);
      return;
    }
    const slot: { next?: unknown } = {};
    queued.set(key, slot);
    let answered: { revision: number; value: T } | undefined;
    const run = async (next: T): Promise<void> => {
      const result = await commit(next);
      if (result !== undefined) answered = { revision: result, value: onto(answered?.value, next) };
      if (!('next' in slot)) return;
      const newest = slot.next as T;
      delete slot.next;
      await run(newest);
    };
    void run(value).then(() => {
      queued.delete(key);
      setInFlight((current) => {
        const before = current[key];
        const newest = answered?.revision ?? before?.revision;
        if (newest === undefined || !watchers.has(key)) return without(current, key);
        const committed = answered ? onto(before?.committed, answered.value) : before?.committed;
        return { ...current, [key]: { out: false, revision: newest, committed, latest: committed } };
      });
    });
  };

  const switching = entry !== undefined && !landed;
  return { switching, pending: switching ? (entry.latest as T) : undefined, switchTo };
}

/**
 * A change named by `key` whose waiters read it back on watches of their own,
 * which `useSwitchingUntilWatched` compares. `run`'s mutation answers the revision it
 * committed, or undefined when it failed; `pending` holds only while it is out,
 * since the control that drew it reads its own watch.
 */
export function useWatchedSwitch(key: string): {
  pending: boolean;
  run: (mutation: () => Promise<number | undefined>) => void;
} {
  const ctx = useContext(ChatSwitchContext);
  if (!ctx) throw new Error('useWatchedSwitch must be used within a ChatSwitchProvider');
  const { inFlight, setInFlight } = ctx;
  const run = (mutation: () => Promise<number | undefined>) => {
    setInFlight((current) => ({ ...current, [key]: { ...current[key], out: true } }));
    // A change that fails leaves the one before it still to be watched.
    const answer = (revision: number | undefined) =>
      setInFlight((current) => {
        const newest = revision ?? current[key]?.revision;
        return newest === undefined ? without(current, key) : { ...current, [key]: { out: false, revision: newest } };
      });
    void mutation().then(answer, () => answer(undefined));
  };
  return { pending: inFlight[key]?.out ?? false, run };
}

// Whether a change has answered and a watch at `watchedRevision` shows it.
function watchedAt(entry: Switch | undefined, watchedRevision: number | undefined): boolean {
  return (
    entry !== undefined &&
    !entry.out &&
    entry.revision !== undefined &&
    watchedRevision !== undefined &&
    watchedRevision >= entry.revision
  );
}

/**
 * Whether any change whose key starts with `prefix` is in flight, or committed
 * at a revision past `watchedRevision`, the one the waiter's own watch shows. The
 * changes share one revision, so any watch of them shows each. A change goes once
 * a watch shows its revision, so a waiter that closes or reconnects meanwhile
 * leaves nothing held: the next snapshot is at or past it.
 */
export function useSwitchingUntilWatched(prefix: string, watchedRevision: number | undefined): boolean {
  const ctx = useContext(ChatSwitchContext);
  if (!ctx) throw new Error('useSwitchingUntilWatched must be used within a ChatSwitchProvider');
  const { inFlight, setInFlight } = ctx;
  const keys = Object.keys(inFlight).filter((key) => key.startsWith(prefix));
  const settledKeys = keys.filter((key) => watchedAt(inFlight[key], watchedRevision)).join('\n');

  useEffect(() => {
    if (settledKeys === '') return;
    // A change pressed meanwhile is out again, and keeps its entry.
    setInFlight((current) => {
      let next = current;
      for (const key of settledKeys.split('\n')) {
        if (watchedAt(next[key], watchedRevision)) next = without(next, key);
      }
      return next;
    });
  }, [settledKeys, watchedRevision, setInFlight]);

  return keys.some((key) => !watchedAt(inFlight[key], watchedRevision));
}
