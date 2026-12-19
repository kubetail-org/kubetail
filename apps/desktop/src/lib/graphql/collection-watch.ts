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

// `items` is the last whole list, with the changes since: a stream's snapshot builds in
// `replay` and replaces it at the stream's first Bookmark. `snapshotComplete` says it is a
// whole list. `revision` is the last Bookmark's, null until one carries one.
export type CollectionState<T> = {
  items: Keyed<T>;
  snapshotComplete: boolean;
  revision: number | null;
  replay: Keyed<T> | null;
};

// One frame as a collection watch delivers it: the change type, the item's id and the item,
// and a Bookmark's revision where the watch sends one. The item and the id are null on the
// Bookmark alone; a Deleted's item is not read.
export type CollectionChange<T> = {
  type: string;
  id: string | null | undefined;
  item: T | null | undefined;
  revision?: number | null;
};

// Added and Modified upsert, Deleted removes by id. A change with no id, or an upsert with no
// item, is ignored. The Bookmark is detected by `type`, never by a missing item. A later
// Bookmark moves the revision alone. A map is copied on its first write in a batch, so a
// batch that writes nothing to the shown list leaves it.
export function collectionWatchReducer<Data, T>(
  select: (data: Data) => CollectionChange<T>,
): SubscriptionReducer<Data, CollectionState<T>> {
  const reduce: SubscriptionReducer<Data, CollectionState<T>> = (prev, frames) => {
    let shown: Keyed<T> = prev?.items ?? new Map<string, T>();
    let snapshotComplete = prev?.snapshotComplete ?? false;
    let revision = prev?.revision ?? null;
    let replay = prev ? prev.replay : new Map<string, T>();
    const copied = new Set<Keyed<T>>();
    const copyOf = (items: Keyed<T>): Map<string, T> => {
      if (copied.has(items)) return items as Map<string, T>;
      const copy = new Map(items);
      copied.add(copy);
      return copy;
    };
    // The map a change lands in: the replay while one builds, the shown list after.
    const writable = (): Map<string, T> => {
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
        writable().delete(id);
        // A Deleted says the row is gone, so it leaves the list on show before the Bookmark.
        if (replay && shown.has(id)) {
          const trimmed = copyOf(shown);
          trimmed.delete(id);
          shown = trimmed;
        }
        return;
      }
      if (item) writable().set(id, item);
    });
    return { items: shown, snapshotComplete, revision, replay };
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
  return { ...last, replay: new Map() };
}

// Whether what the list lacks does not exist: it is live. A held list lacks whatever was
// added since, until the replay's Bookmark.
export function isAuthoritative(state: CollectionState<unknown> | undefined, phase: SubscriptionPhase): boolean {
  return phase === 'live' && state !== undefined;
}

// Whether the item `id` names does not exist: a live list does not hold it.
export function isAbsent(state: CollectionState<unknown> | undefined, phase: SubscriptionPhase, id: string): boolean {
  return phase === 'live' && state !== undefined && !state.items.has(id);
}
