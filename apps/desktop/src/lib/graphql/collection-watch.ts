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

// The fold every collection watch shares. See docs/read-contracts/README.md, *Collection watch*.
import type { Delivery, SubscriptionPhase, SubscriptionReducer } from './use-folded-subscription';

// A map keyed by item id, accumulated from a collection watch.
export type Keyed<T> = ReadonlyMap<string, T>;

// What a list holds: a row per item it could read, and the ids of the items it names whose
// latest frame's item did not resolve. An unresolved id keeps its last row where it had one;
// either way the item is in the list, so its absence from `items` is no deletion.
type Listing<T> = { items: Keyed<T>; unresolved: ReadonlySet<string> };

// `items` and `unresolved` are the last whole list, with the changes since: a stream's snapshot
// builds in `replay` and replaces them at the stream's first Bookmark. `snapshotComplete`
// says they are a whole list. `revision` is the last Bookmark's, null until one carries one.
export type CollectionState<T> = Listing<T> & {
  snapshotComplete: boolean;
  revision: number | null;
  replay: Listing<T> | null;
};

// One frame as a collection watch delivers it: the change type, the item's id and the item,
// and a Bookmark's revision where the watch sends one. The item is null on the Bookmark and
// on a change whose nested non-null field errored; the id is null on the Bookmark alone.
export type CollectionChange<T> = {
  type: string;
  id: string | null | undefined;
  item: T | null | undefined;
  revision?: number | null;
};

type WritableListing<T> = { items: Map<string, T>; unresolved: Set<string> };

const emptyListing = <T>(): Listing<T> => ({ items: new Map(), unresolved: new Set() });

// Added and Modified upsert, Deleted removes by id. A change whose item did not resolve
// marks the id unresolved and keeps the item's last row. The Bookmark is detected by `type`,
// never by a missing item. A later Bookmark moves the revision alone. A listing is copied
// on its first write in a batch, so a batch that writes nothing to the shown list leaves it.
export function collectionWatchReducer<Data, T>(
  select: (data: Data) => CollectionChange<T>,
): SubscriptionReducer<Data, CollectionState<T>> {
  const reduce: SubscriptionReducer<Data, CollectionState<T>> = (prev, frames) => {
    let shown: Listing<T> = prev ?? emptyListing();
    let snapshotComplete = prev?.snapshotComplete ?? false;
    let revision = prev?.revision ?? null;
    let replay = prev ? prev.replay : emptyListing<T>();
    const copied = new Set<Listing<T>>();
    const copyOf = (listing: Listing<T>): WritableListing<T> => {
      if (copied.has(listing)) return listing as WritableListing<T>;
      const copy = { items: new Map(listing.items), unresolved: new Set(listing.unresolved) };
      copied.add(copy);
      return copy;
    };
    // The listing a change lands in: the replay while one builds, the shown list after.
    const writable = (): WritableListing<T> => {
      const copy = copyOf(replay ?? shown);
      if (replay) replay = copy;
      else shown = copy;
      return copy;
    };
    frames.forEach((data) => {
      const { type, id, item, revision: at } = select(data);
      if (type === 'Bookmark') {
        if (replay) {
          shown = replay;
          replay = null;
          snapshotComplete = true;
        }
        revision = at ?? revision;
        return;
      }
      if (!id) return;
      if (type === 'Deleted') {
        const { items, unresolved } = writable();
        items.delete(id);
        unresolved.delete(id);
        // A Deleted says the row is gone, so it leaves the list on show before the Bookmark.
        if (replay && (shown.items.has(id) || shown.unresolved.has(id))) {
          const trimmed = copyOf(shown);
          trimmed.items.delete(id);
          trimmed.unresolved.delete(id);
          shown = trimmed;
        }
        return;
      }
      if (item) {
        const { items, unresolved } = writable();
        items.set(id, item);
        unresolved.delete(id);
        return;
      }
      // The last row: the replay's, else the shown list's.
      const last = replay && (replay.items.get(id) ?? shown.items.get(id));
      const { items, unresolved } = writable();
      if (last) items.set(id, last);
      unresolved.add(id);
    });
    return { items: shown.items, unresolved: shown.unresolved, snapshotComplete, revision, replay };
  };
  reduce.restart = restartCollectionWatch;
  reduce.delivery = collectionDelivery;
  return reduce;
}

// A restart's replay still building reads as `replaying`: the list on show is the last stream's.
export function collectionDelivery(state: CollectionState<unknown>): Delivery {
  if (!state.snapshotComplete) return 'partial';
  return state.replay ? 'replaying' : 'whole';
}

// What a reconnect's stream folds onto: the last whole list stays on show while the
// replay builds beside it.
export function restartCollectionWatch<S extends CollectionState<unknown>>(last: S): S {
  return { ...last, replay: emptyListing() };
}

// Whether what the list lacks does not exist: it is live, and holds a row for every item
// it names. A held list lacks whatever was added since, until the replay's Bookmark.
export function isAuthoritative(state: CollectionState<unknown> | undefined, phase: SubscriptionPhase): boolean {
  if (phase !== 'live' || !state) return false;
  for (const id of state.unresolved) if (!state.items.has(id)) return false;
  return true;
}

// Whether the item `id` names does not exist: a live list neither holds nor names it.
export function isAbsent(state: CollectionState<unknown> | undefined, phase: SubscriptionPhase, id: string): boolean {
  return phase === 'live' && state !== undefined && !state.items.has(id) && !state.unresolved.has(id);
}

// Whether the list names `id` but its latest frame's item did not resolve. A row may still be
// held for it, which is then stale. Through a replay this reads the list on show.
export function isUnresolved(state: CollectionState<unknown> | undefined, id: string): boolean {
  return state?.unresolved.has(id) ?? false;
}

// Whether every row on show is current: the list is live and holds nothing unresolved.
export function isSettled(state: CollectionState<unknown> | undefined, phase: SubscriptionPhase): boolean {
  return phase === 'live' && state !== undefined && state.unresolved.size === 0;
}
