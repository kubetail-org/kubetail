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
import type { CombinedError } from 'urql';

import { subscriptionPhase } from './use-folded-subscription';
import type { SubscriptionPhase, SubscriptionReducer } from './use-folded-subscription';

// A map keyed by item id, accumulated from a collection watch.
export type Keyed<T> = ReadonlyMap<string, T>;

// What a list holds: a row per item it could read, and the ids of the items it names but
// could not read on their latest frame. An unread id keeps its last row where it had one;
// either way the item is in the list, so its absence from `items` is no deletion.
type Listing<T> = { items: Keyed<T>; unread: ReadonlySet<string> };

// `items` and `unread` are the last whole list, with the changes since: a stream's snapshot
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

type WritableListing<T> = { items: Map<string, T>; unread: Set<string> };

const emptyListing = <T>(): Listing<T> => ({ items: new Map(), unread: new Set() });

// Added and Modified upsert, Deleted removes by id. A change whose item did not resolve
// marks the id unread and keeps the item's last row. The Bookmark is detected by `type`,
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
    // The listing a change lands in: the replay while one builds, the shown list after.
    const copied = new Set<Listing<T>>();
    const writable = (): WritableListing<T> => {
      const listing = replay ?? shown;
      if (copied.has(listing)) return listing as WritableListing<T>;
      const copy = { items: new Map(listing.items), unread: new Set(listing.unread) };
      copied.add(copy);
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
        const { items, unread } = writable();
        items.delete(id);
        unread.delete(id);
        return;
      }
      if (item) {
        const { items, unread } = writable();
        items.set(id, item);
        unread.delete(id);
        return;
      }
      // The last row: the replay's, else the shown list's.
      const held = replay && (replay.items.get(id) ?? shown.items.get(id));
      const { items, unread } = writable();
      if (held) items.set(id, held);
      unread.add(id);
    });
    return { items: shown.items, unread: shown.unread, snapshotComplete, revision, replay };
  };
  reduce.restart = restartCollectionWatch;
  return reduce;
}

// What a reconnect's stream folds onto: the last whole list stays on show while the
// replay builds beside it.
export function restartCollectionWatch<S extends CollectionState<unknown>>(last: S): S {
  return { ...last, replay: emptyListing() };
}

// A collection watch's phase. A restart's replay still building reads as `reconnecting`:
// the list on show is the last stream's.
export function collectionPhase<T>(
  state: CollectionState<T> | undefined,
  connected: boolean,
  error: CombinedError | undefined,
): SubscriptionPhase {
  return subscriptionPhase(!!state?.snapshotComplete, connected && !state?.replay, error);
}
