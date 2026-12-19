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

import { renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

// Same seam as the chats suite: stand in for useFoldedSubscription, capture the
// reducer it was handed, and fold frames through it directly.
const { useFoldedSubscriptionMock } = vi.hoisted(() => ({ useFoldedSubscriptionMock: vi.fn() }));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));

const { phaseOf } = await import('@/lib/graphql/use-folded-subscription');
const { useMemories } = await import('./memories');

let acc: unknown;
let lastReducer: ((prev: unknown, frames: unknown[]) => unknown) | undefined;
let lastArgs: { pause?: boolean; variables?: { clusterID?: string } } | undefined;
let lastOptions: { unshared?: boolean } | undefined;

function push(...frames: { type: string; id?: string; memory: ReturnType<typeof memory> | null }[]) {
  acc = lastReducer!(
    acc,
    frames.map((f) => ({ memoryCollectionWatch: { id: f.memory?.id, ...f } })),
  );
}

function render(clusterID: string | undefined, connected = true) {
  useFoldedSubscriptionMock.mockImplementation((args, reduce, options) => {
    lastArgs = args;
    lastOptions = options;
    lastReducer = reduce;
    return { data: acc, connected, phase: phaseOf(reduce, acc, { connected }) };
  });
  return renderHook(() => useMemories(clusterID));
}

const memory = (id: string, name: string, clusterID: string | null) => ({
  id,
  clusterID,
  name,
  body: 'body',
  writtenBy: 'Model',
  updatedAt: '2026-09-23T10:00:00Z',
});

beforeEach(() => {
  acc = undefined;
  lastReducer = undefined;
  vi.clearAllMocks();
});

describe('useMemories', () => {
  it('watches the cluster', () => {
    render('c1');
    expect(lastArgs?.variables).toEqual({ clusterID: 'c1' });
    expect(lastArgs?.pause).toBe(false);
  });

  // The Context panel and Settings › Memory can watch one cluster at once; a shared stream
  // would hand the later one no snapshot.
  it('takes a connection of its own, since a second consumer can mount late', () => {
    render('c1');
    expect(lastOptions).toEqual({ unshared: true });
  });

  it('opens no watch without a cluster', () => {
    const { result } = render(undefined);
    expect(lastArgs?.pause).toBe(true);
    expect(result.current.memories).toEqual([]);
  });

  it('stays connecting and lists nothing until the Bookmark, however many rows arrived', () => {
    render('c1');
    push({ type: 'Added', memory: memory('1', 'pages', 'c1') });
    const { result } = render('c1');
    expect(result.current.phase).toBe('connecting');
    expect(result.current.memories).toEqual([]);

    push({ type: 'Bookmark', memory: null });
    const live = render('c1').result.current;
    expect(live.phase).toBe('live');
    expect(live.memories.map((m) => m.name)).toEqual(['pages']);
  });

  it("lists the cluster's own first, then every cluster's, each by name", () => {
    render('c1');
    push(
      { type: 'Added', memory: memory('1', 'zeta', 'c1') },
      { type: 'Added', memory: memory('2', 'alpha', null) },
      { type: 'Added', memory: memory('3', 'beta', 'c1') },
      { type: 'Bookmark', memory: null },
    );
    expect(render('c1').result.current.memories.map((m) => m.name)).toEqual(['beta', 'zeta', 'alpha']);
  });

  it('folds changes by id and keeps the last row of a frame with no memory', () => {
    render('c1');
    push(
      { type: 'Added', memory: memory('1', 'pages', 'c1') },
      { type: 'Bookmark', memory: null },
      { type: 'Modified', memory: { ...memory('1', 'renamed', 'c1'), body: 'rewritten' } },
      { type: 'Modified', id: '1', memory: null },
    );
    expect(render('c1').result.current.memories.map((m) => [m.name, m.body])).toEqual([['renamed', 'rewritten']]);

    push({ type: 'Deleted', memory: memory('1', 'renamed', 'c1') });
    expect(render('c1').result.current.memories).toEqual([]);
  });

  it('says the list did not read every memory while it names one it could not read', () => {
    render('c1');
    push(
      { type: 'Added', memory: memory('1', 'pages', 'c1') },
      { type: 'Added', id: '2', memory: null },
      { type: 'Bookmark', memory: null },
    );
    const { memories, everyRowRead } = render('c1').result.current;
    expect(memories.map((m) => m.id)).toEqual(['1']);
    expect(everyRowRead).toBe(false);

    push({ type: 'Modified', memory: memory('2', 'more', 'c1') });
    expect(render('c1').result.current.everyRowRead).toBe(true);

    // A held row's scope may be stale: a move it could not read leaves the old one.
    push({ type: 'Modified', id: '2', memory: null });
    expect(render('c1').result.current.memories.map((m) => m.id)).toEqual(['2', '1']);
    expect(render('c1').result.current.everyRowRead).toBe(false);
  });
});
