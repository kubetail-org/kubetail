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

import { collectionWatchReducer } from './collection-watch';

type Item = { id: string; v: number };
type Frame = { type: string; item: Item | null; revision?: number | null };

const reduce = collectionWatchReducer((frame: Frame) => ({
  type: frame.type,
  item: frame.item,
  revision: frame.revision,
}));
const added = (id: string, v = 0): Frame => ({ type: 'Added', item: { id, v } });
const BOOKMARK: Frame = { type: 'Bookmark', item: null };
const bookmarkAt = (revision: number): Frame => ({ type: 'Bookmark', item: null, revision });

describe('collectionWatchReducer', () => {
  it('holds a partial snapshot until the Bookmark', () => {
    const state = reduce(undefined, [added('a')]);
    expect(state.snapshotComplete).toBe(false);
    expect([...state.items.keys()]).toEqual(['a']);
  });

  it('completes the snapshot on the Bookmark, even an empty one', () => {
    expect(reduce(undefined, [BOOKMARK])).toEqual({
      items: new Map(),
      snapshotComplete: true,
      revision: null,
      dropped: false,
      droppedInSnapshot: false,
    });
  });

  it('upserts on Added and Modified and removes on Deleted', () => {
    const first = reduce(undefined, [added('a'), added('b'), BOOKMARK]);
    const next = reduce(first, [
      { type: 'Modified', item: { id: 'a', v: 1 } },
      { type: 'Deleted', item: { id: 'b', v: 0 } },
    ]);
    expect([...next.items.values()]).toEqual([{ id: 'a', v: 1 }]);
    expect(next.snapshotComplete).toBe(true);
  });

  // A nested non-null field that errors nulls its parent, so a null item also arrives on
  // ordinary changes: it is dropped, never read as the Bookmark.
  it('drops a change that carries no item', () => {
    const state = reduce(undefined, [{ type: 'Modified', item: null }]);
    expect(state).toEqual({
      items: new Map(),
      snapshotComplete: false,
      revision: null,
      dropped: true,
      droppedInSnapshot: true,
    });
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

  // The change it dropped may be the item a revision would vouch for.
  it('holds no revision from a dropped change on, whatever Bookmark follows', () => {
    const first = reduce(undefined, [added('a'), bookmarkAt(1)]);
    const dropped = reduce(first, [{ type: 'Added', item: null }]);
    expect(dropped).toMatchObject({ dropped: true, revision: null });
    expect(reduce(dropped, [bookmarkAt(2)])).toMatchObject({ dropped: true, revision: null });
  });

  // A batch can carry the drop and the Bookmark together, so the order within it decides.
  it('tells a change dropped before the first Bookmark from one dropped after', () => {
    const inSnapshot = reduce(undefined, [added('a'), { type: 'Added', item: null }, BOOKMARK]);
    expect(inSnapshot).toMatchObject({ snapshotComplete: true, dropped: true, droppedInSnapshot: true });

    const live = reduce(undefined, [added('a'), BOOKMARK, { type: 'Added', item: null }]);
    expect(live).toMatchObject({ dropped: true, droppedInSnapshot: false });
  });

  it('leaves the previous state untouched', () => {
    const first = reduce(undefined, [added('a')]);
    reduce(first, [{ type: 'Deleted', item: { id: 'a', v: 0 } }]);
    expect(first.items.has('a')).toBe(true);
  });

  it('keys by the key function it is given', () => {
    const byValue = collectionWatchReducer(
      (frame: Frame) => ({ type: frame.type, item: frame.item }),
      (item) => String(item.v),
    );
    expect([...byValue(undefined, [added('a', 7)]).items.keys()]).toEqual(['7']);
  });
});
