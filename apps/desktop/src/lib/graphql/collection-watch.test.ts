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

import { describe, expect, it } from 'vitest';

import {
  collectionWatchReducer,
  isAbsent,
  isAuthoritative,
  isSettled,
  isUnread,
  restartCollectionWatch,
} from './collection-watch';

type Item = { id: string; v: number };
type Frame = { type: string; id?: string | null; item: Item | null; revision?: number | null };

const reduce = collectionWatchReducer((frame: Frame) => ({
  type: frame.type,
  id: frame.id ?? frame.item?.id,
  item: frame.item,
  revision: frame.revision,
}));
const added = (id: string, v = 0): Frame => ({ type: 'Added', item: { id, v } });
const modified = (id: string, v: number): Frame => ({ type: 'Modified', item: { id, v } });
// A change whose item failed to resolve: the frame still names it.
const unread = (type: string, id: string): Frame => ({ type, id, item: null });
const BOOKMARK: Frame = { type: 'Bookmark', item: null };
const bookmarkAt = (revision: number): Frame => ({ type: 'Bookmark', item: null, revision });
const values = (state: { items: ReadonlyMap<string, Item> }) => [...state.items.values()];

describe('collectionWatchReducer', () => {
  it('shows the snapshot whole at its Bookmark, and nothing before it', () => {
    const listing = reduce(undefined, [added('a')]);
    expect(listing.snapshotComplete).toBe(false);
    expect(listing.items.size).toBe(0);

    const whole = reduce(listing, [added('b'), BOOKMARK]);
    expect(whole.snapshotComplete).toBe(true);
    expect([...whole.items.keys()]).toEqual(['a', 'b']);
  });

  it('completes the snapshot on the Bookmark, even an empty one', () => {
    expect(reduce(undefined, [BOOKMARK])).toEqual({
      items: new Map(),
      unread: new Set(),
      snapshotComplete: true,
      revision: null,
      replay: null,
    });
  });

  it('upserts on Added and Modified and removes on Deleted', () => {
    const first = reduce(undefined, [added('a'), added('b'), BOOKMARK]);
    const next = reduce(first, [modified('a', 1), { type: 'Deleted', item: { id: 'b', v: 0 } }]);
    expect(values(next)).toEqual([{ id: 'a', v: 1 }]);
    expect(next.snapshotComplete).toBe(true);
  });

  it('keys by the frame’s id, not the item’s', () => {
    const state = reduce(undefined, [{ type: 'Added', id: 'k', item: { id: 'a', v: 0 } }, BOOKMARK]);
    expect([...state.items.keys()]).toEqual(['k']);
  });

  // A nested non-null field that errors nulls its item, never the frame's id.
  it('keeps the last row of a change it could not read', () => {
    const first = reduce(undefined, [added('a'), BOOKMARK]);
    expect(values(reduce(first, [unread('Modified', 'a')]))).toEqual([{ id: 'a', v: 0 }]);
  });

  it('removes on a Deleted by its id alone', () => {
    const first = reduce(undefined, [added('a'), BOOKMARK]);
    expect(reduce(first, [unread('Deleted', 'a')]).items.size).toBe(0);
  });

  it('keeps the last Bookmark’s revision, and none until one carries it', () => {
    const snapshot = reduce(undefined, [added('a'), BOOKMARK]);
    expect(snapshot.revision).toBeNull();
    const first = reduce(undefined, [added('a'), bookmarkAt(3)]);
    expect(first.revision).toBe(3);
    expect(reduce(first, [bookmarkAt(5)]).revision).toBe(5);
  });

  // A later Bookmark is no loading boundary: it moves the revision alone.
  it('leaves the items and the snapshot as they were on a second Bookmark', () => {
    const first = reduce(undefined, [added('a'), bookmarkAt(1)]);
    const next = reduce(first, [bookmarkAt(2)]);
    expect(next.items).toEqual(first.items);
    expect(next.snapshotComplete).toBe(true);
  });

  it('leaves the previous state untouched', () => {
    const first = reduce(undefined, [added('a'), BOOKMARK]);
    reduce(first, [{ type: 'Deleted', item: { id: 'a', v: 0 } }]);
    expect(first.items.has('a')).toBe(true);
  });

  it('leaves the previous replay untouched', () => {
    const listing = reduce(undefined, [added('a')]);
    reduce(listing, [added('b')]);
    expect([...listing.replay!.items.keys()]).toEqual(['a']);
  });
});

describe('restartCollectionWatch', () => {
  const synced = reduce(undefined, [added('x'), added('y'), added('z'), bookmarkAt(4)]);

  it('keeps the last whole list on show until the replay’s Bookmark', () => {
    const replaying = reduce(restartCollectionWatch(synced), [modified('x', 1)]);
    expect(replaying).toMatchObject({ snapshotComplete: true, revision: 4 });
    expect(values(replaying)).toEqual(values(synced));

    const whole = reduce(replaying, [added('y'), bookmarkAt(5)]);
    expect(values(whole)).toEqual([
      { id: 'x', v: 1 },
      { id: 'y', v: 0 },
    ]);
    expect(whole.revision).toBe(5);
  });

  it('keeps the last row of an item the replay could not read', () => {
    const whole = reduce(restartCollectionWatch(synced), [added('x'), unread('Added', 'y'), added('z'), BOOKMARK]);
    expect([...whole.items.keys()]).toEqual(['x', 'y', 'z']);
  });

  it('keeps the replay’s own row of an item it could not read again', () => {
    const whole = reduce(restartCollectionWatch(synced), [modified('x', 7), unread('Modified', 'x'), BOOKMARK]);
    expect(whole.items.get('x')).toEqual({ id: 'x', v: 7 });
  });

  it('lists an id the replay names but could not read, with no row, until a readable frame', () => {
    const whole = reduce(restartCollectionWatch(synced), [unread('Added', 'n'), BOOKMARK]);
    expect(whole.items.has('n')).toBe(false);
    expect(whole.unread.has('n')).toBe(true);

    const read = reduce(whole, [added('n', 3)]);
    expect(read.items.get('n')).toEqual({ id: 'n', v: 3 });
    expect(read.unread.size).toBe(0);
  });

  it('removes an item a Deleted names after the replay', () => {
    const whole = reduce(restartCollectionWatch(synced), [
      added('x'),
      unread('Added', 'y'),
      added('z'),
      BOOKMARK,
      unread('Deleted', 'y'),
    ]);
    expect([...whole.items.keys()]).toEqual(['x', 'z']);
    expect(whole.unread.has('y')).toBe(false);
  });

  it('starts a stream that never listed whole over nothing', () => {
    const listing = reduce(undefined, [added('a')]);
    const restarted = restartCollectionWatch(listing);
    expect(restarted).toMatchObject({ snapshotComplete: false, replay: { items: new Map(), unread: new Set() } });
    expect(restarted.items.size).toBe(0);
  });
});

describe('collectionWatchReducer follow', () => {
  const follow = collectionWatchReducer(
    (frame: Frame) => ({ type: frame.type, id: frame.id ?? frame.item?.id, item: frame.item }),
    'a',
  );
  // A Deleted frame's item is the identity alone, without the body.
  const deleted = (id: string): Frame => ({ type: 'Deleted', id, item: null });

  it('commits a snapshot’s item at its Bookmark', () => {
    const listing = follow(undefined, [added('a', 1), added('b')]);
    expect(listing.followed).toBeUndefined();
    expect(follow(listing, [BOOKMARK]).followed).toEqual({ id: 'a', v: 1 });
  });

  it('keeps the last change through a deletion in the same batch', () => {
    const synced = follow(undefined, [added('a', 1), BOOKMARK]);
    const gone = follow(synced, [modified('a', 2), deleted('a'), modified('b', 1)]);
    expect(gone.items.has('a')).toBe(false);
    expect(gone.followed).toEqual({ id: 'a', v: 2 });
  });

  it('keeps the committed item when a replay lacks it, and drops an interrupted replay’s', () => {
    const synced = follow(undefined, [added('a', 1), BOOKMARK]);
    const interrupted = follow(restartCollectionWatch(synced), [added('a', 2)]);
    expect(interrupted.followed).toEqual({ id: 'a', v: 1 });
    expect(follow(restartCollectionWatch(interrupted), [BOOKMARK]).followed).toEqual({ id: 'a', v: 1 });
  });

  it('commits a replay’s last item at its Bookmark, though the replay then deletes it', () => {
    const synced = follow(undefined, [added('a', 1), BOOKMARK]);
    const replaying = follow(restartCollectionWatch(synced), [added('a', 2), deleted('a')]);
    expect(replaying.items.has('a')).toBe(false);
    expect(replaying.followed).toEqual({ id: 'a', v: 1 });

    const whole = follow(replaying, [BOOKMARK]);
    expect(whole.items.has('a')).toBe(false);
    expect(whole.followed).toEqual({ id: 'a', v: 2 });
    expect(whole.staged).toBeUndefined();
  });

  it('drops a first snapshot’s item when the stream drops before its Bookmark', () => {
    const interrupted = follow(undefined, [added('a', 1)]);
    expect(follow(restartCollectionWatch(interrupted), [BOOKMARK]).followed).toBeUndefined();
  });
});

describe('collectionWatchReducer delivery', () => {
  const synced = reduce(undefined, [added('x'), BOOKMARK]);

  it('is partial before the first Bookmark', () => {
    expect(reduce.delivery?.(reduce(undefined, [added('x')]))).toBe('partial');
  });

  it('is whole at the Bookmark', () => {
    expect(reduce.delivery?.(synced)).toBe('whole');
  });

  it('is replaying while a restart’s replay builds', () => {
    const replaying = reduce(restartCollectionWatch(synced), [added('x')]);
    expect(reduce.delivery?.(replaying)).toBe('replaying');
    expect(reduce.delivery?.(reduce(replaying, [BOOKMARK]))).toBe('whole');
  });

  it('is partial for a restart of a list that was never whole', () => {
    expect(reduce.delivery?.(restartCollectionWatch(reduce(undefined, [added('x')])))).toBe('partial');
  });
});

describe('a Deleted in a replay', () => {
  const synced = reduce(undefined, [added('x'), added('y'), BOOKMARK]);

  it('removes its row from the list on show, and leaves a row the replay has yet to reach', () => {
    const replaying = reduce(restartCollectionWatch(synced), [unread('Deleted', 'x')]);
    expect([...replaying.items.keys()]).toEqual(['y']);
    expect(reduce.delivery?.(replaying)).toBe('replaying');
  });

  it('leaves the last whole list untouched', () => {
    reduce(restartCollectionWatch(synced), [unread('Deleted', 'x')]);
    expect([...synced.items.keys()]).toEqual(['x', 'y']);
  });

  it('does not bring the row back at the Bookmark', () => {
    const whole = reduce(restartCollectionWatch(synced), [added('x'), unread('Deleted', 'x'), added('y'), BOOKMARK]);
    expect([...whole.items.keys()]).toEqual(['y']);
  });
});

describe('isAuthoritative', () => {
  const synced = reduce(undefined, [added('x'), BOOKMARK]);

  it('holds for a live list with a row for every item it names', () => {
    expect(isAuthoritative(synced, 'live')).toBe(true);
    // An item it could not read again keeps its last row.
    expect(isAuthoritative(reduce(synced, [unread('Modified', 'x')]), 'live')).toBe(true);
  });

  it('fails while the list is not live', () => {
    expect(isAuthoritative(synced, 'reconnecting')).toBe(false);
    expect(isAuthoritative(undefined, 'connecting')).toBe(false);
  });

  it('fails while the list names an item it holds no row for', () => {
    expect(isAuthoritative(reduce(synced, [unread('Added', 'n')]), 'live')).toBe(false);
  });
});

describe('isAbsent', () => {
  const synced = reduce(undefined, [added('x'), unread('Added', 'n'), BOOKMARK]);

  it('holds for an id a live list neither holds nor names', () => {
    expect(isAbsent(synced, 'live', 'gone')).toBe(true);
    expect(isAbsent(synced, 'live', 'x')).toBe(false);
    expect(isAbsent(synced, 'live', 'n')).toBe(false);
  });

  it('fails while the list is not live', () => {
    expect(isAbsent(synced, 'reconnecting', 'gone')).toBe(false);
    expect(isAbsent(undefined, 'connecting', 'gone')).toBe(false);
  });
});

describe('isUnread', () => {
  const synced = reduce(undefined, [added('x'), BOOKMARK]);

  it('holds for an item the list names but could not read, with or without its last row', () => {
    expect(isUnread(reduce(synced, [unread('Modified', 'x')]), 'x')).toBe(true);
    expect(isUnread(reduce(synced, [unread('Added', 'n')]), 'n')).toBe(true);
    expect(isUnread(synced, 'x')).toBe(false);
    expect(isUnread(undefined, 'x')).toBe(false);
  });

  it('reads the held list through a replay', () => {
    const held = restartCollectionWatch(reduce(synced, [unread('Modified', 'x')]));
    expect(isUnread(reduce(held, [added('x', 1)]), 'x')).toBe(true);
  });
});

describe('isSettled', () => {
  const synced = reduce(undefined, [added('x'), BOOKMARK]);

  it('holds for a live list with nothing unread', () => {
    expect(isSettled(synced, 'live')).toBe(true);
  });

  it('fails while anything is unread, even an item whose last row is held', () => {
    expect(isSettled(reduce(synced, [unread('Modified', 'x')]), 'live')).toBe(false);
  });

  it('fails while the list is not live', () => {
    expect(isSettled(synced, 'reconnecting')).toBe(false);
    expect(isSettled(undefined, 'connecting')).toBe(false);
  });
});
