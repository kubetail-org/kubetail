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
  isUnresolved,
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
const unresolved = (type: string, id: string): Frame => ({ type, id, item: null });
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
      unresolved: new Set(),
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
  it('keeps the last row of a change whose item did not resolve', () => {
    const first = reduce(undefined, [added('a'), BOOKMARK]);
    expect(values(reduce(first, [unresolved('Modified', 'a')]))).toEqual([{ id: 'a', v: 0 }]);
  });

  it('removes on a Deleted by its id alone', () => {
    const first = reduce(undefined, [added('a'), BOOKMARK]);
    expect(reduce(first, [unresolved('Deleted', 'a')]).items.size).toBe(0);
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

  it('keeps the last row of an item unresolved in the replay', () => {
    const whole = reduce(restartCollectionWatch(synced), [added('x'), unresolved('Added', 'y'), added('z'), BOOKMARK]);
    expect([...whole.items.keys()]).toEqual(['x', 'y', 'z']);
  });

  it('keeps the replay’s own row of an item unresolved again', () => {
    const whole = reduce(restartCollectionWatch(synced), [modified('x', 7), unresolved('Modified', 'x'), BOOKMARK]);
    expect(whole.items.get('x')).toEqual({ id: 'x', v: 7 });
  });

  it('lists an id unresolved in the replay, with no row, until a frame resolves it', () => {
    const whole = reduce(restartCollectionWatch(synced), [unresolved('Added', 'n'), BOOKMARK]);
    expect(whole.items.has('n')).toBe(false);
    expect(whole.unresolved.has('n')).toBe(true);

    const resolved = reduce(whole, [added('n', 3)]);
    expect(resolved.items.get('n')).toEqual({ id: 'n', v: 3 });
    expect(resolved.unresolved.size).toBe(0);
  });

  it('removes an item a Deleted names after the replay', () => {
    const whole = reduce(restartCollectionWatch(synced), [
      added('x'),
      unresolved('Added', 'y'),
      added('z'),
      BOOKMARK,
      unresolved('Deleted', 'y'),
    ]);
    expect([...whole.items.keys()]).toEqual(['x', 'z']);
    expect(whole.unresolved.has('y')).toBe(false);
  });

  it('starts a stream that never listed whole over nothing', () => {
    const listing = reduce(undefined, [added('a')]);
    const restarted = restartCollectionWatch(listing);
    expect(restarted).toMatchObject({ snapshotComplete: false, replay: { items: new Map(), unresolved: new Set() } });
    expect(restarted.items.size).toBe(0);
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
    const replaying = reduce(restartCollectionWatch(synced), [unresolved('Deleted', 'x')]);
    expect([...replaying.items.keys()]).toEqual(['y']);
    expect(reduce.delivery?.(replaying)).toBe('replaying');
  });

  it('leaves the last whole list untouched', () => {
    reduce(restartCollectionWatch(synced), [unresolved('Deleted', 'x')]);
    expect([...synced.items.keys()]).toEqual(['x', 'y']);
  });

  it('does not bring the row back at the Bookmark', () => {
    const whole = reduce(restartCollectionWatch(synced), [
      added('x'),
      unresolved('Deleted', 'x'),
      added('y'),
      BOOKMARK,
    ]);
    expect([...whole.items.keys()]).toEqual(['y']);
  });
});

describe('isAuthoritative', () => {
  const synced = reduce(undefined, [added('x'), BOOKMARK]);

  it('holds for a live list with a row for every item it names', () => {
    expect(isAuthoritative(synced, 'live')).toBe(true);
    // An item unresolved again keeps its last row.
    expect(isAuthoritative(reduce(synced, [unresolved('Modified', 'x')]), 'live')).toBe(true);
  });

  it('fails while the list is not live', () => {
    expect(isAuthoritative(synced, 'reconnecting')).toBe(false);
    expect(isAuthoritative(undefined, 'connecting')).toBe(false);
  });

  it('fails while the list names an item it holds no row for', () => {
    expect(isAuthoritative(reduce(synced, [unresolved('Added', 'n')]), 'live')).toBe(false);
  });
});

describe('isAbsent', () => {
  const synced = reduce(undefined, [added('x'), unresolved('Added', 'n'), BOOKMARK]);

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

describe('isUnresolved', () => {
  const synced = reduce(undefined, [added('x'), BOOKMARK]);

  it('holds for an item the list names unresolved, with or without its last row', () => {
    expect(isUnresolved(reduce(synced, [unresolved('Modified', 'x')]), 'x')).toBe(true);
    expect(isUnresolved(reduce(synced, [unresolved('Added', 'n')]), 'n')).toBe(true);
    expect(isUnresolved(synced, 'x')).toBe(false);
    expect(isUnresolved(undefined, 'x')).toBe(false);
  });

  it('reads the held list through a replay', () => {
    const held = restartCollectionWatch(reduce(synced, [unresolved('Modified', 'x')]));
    expect(isUnresolved(reduce(held, [added('x', 1)]), 'x')).toBe(true);
  });
});

describe('isSettled', () => {
  const synced = reduce(undefined, [added('x'), BOOKMARK]);

  it('holds for a live list with nothing unresolved', () => {
    expect(isSettled(synced, 'live')).toBe(true);
  });

  it('fails while anything is unresolved, even an item whose last row is held', () => {
    expect(isSettled(reduce(synced, [unresolved('Modified', 'x')]), 'live')).toBe(false);
  });

  it('fails while the list is not live', () => {
    expect(isSettled(synced, 'reconnecting')).toBe(false);
    expect(isSettled(undefined, 'connecting')).toBe(false);
  });
});
