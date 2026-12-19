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

import { act, renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, type Mock, vi } from 'vitest';

type Answer = { error?: unknown };
type ClusterRecord = { id: string; spec: { enabled: boolean; isDefault: boolean } };

const { mutations, list } = vi.hoisted(() => ({
  mutations: {} as Record<string, Mock<(variables: unknown) => Promise<Answer>>>,
  list: { clusters: null, settled: true } as { clusters: ClusterRecord[] | null; settled: boolean },
}));
vi.mock('urql', () => ({
  useMutation: (doc: string) => {
    mutations[doc] ??= vi.fn();
    return [{}, mutations[doc]];
  },
}));
// Each document is its name, so the mock can tell the mutations apart.
vi.mock('@/gql', () => ({ graphql: (source: string) => /(?:query|mutation|subscription) (\w+)/.exec(source)![1] }));
vi.mock('@/lib/clusters', () => ({ useClusters: () => ({ clusters: list.clusters, settled: list.settled }) }));

const { ClusterWritesProvider, useClusterWrites } = await import('./cluster-writes');

// A mutation's answer, held until the test gives it.
function held() {
  let answer!: (result: Answer) => void;
  const promise = new Promise<Answer>((resolve) => {
    answer = resolve;
  });
  return { promise, answer: (result: Answer = {}) => act(async () => answer(result)) };
}

const refused: Answer = { error: new Error('refused') };

// A row: `d` marks the default, `off` a disabled one.
const row = (id: string, ...marks: ('d' | 'off')[]): ClusterRecord => ({
  id,
  spec: { enabled: !marks.includes('off'), isDefault: marks.includes('d') },
});

function renderWrites() {
  const rendered = renderHook(() => useClusterWrites(), { wrapper: ClusterWritesProvider });
  // Delivers a watch frame.
  const frame = (clusters: ClusterRecord[], settled = true) => {
    list.clusters = clusters;
    list.settled = settled;
    rendered.rerender();
  };
  return { ...rendered, frame };
}

beforeEach(() => {
  list.clusters = [row('a', 'd'), row('b')];
  list.settled = true;
  for (const name of ['ClusterEnabledSet', 'ClusterDefaultSet']) {
    mutations[name] ??= vi.fn();
    mutations[name].mockReset();
    mutations[name].mockResolvedValue({});
  }
});

describe('useClusterWrites', () => {
  it('refuses to run outside its provider', () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    expect(() => renderHook(() => useClusterWrites())).toThrow(/ClusterWritesProvider/);
  });

  describe('locks', () => {
    it('holds a row while a write to it is in flight, sending nothing more to it', async () => {
      const write = held();
      mutations.ClusterEnabledSet.mockReturnValueOnce(write.promise);
      const { result } = renderWrites();

      act(() => {
        result.current.setEnabled('b', false);
        // Clicks before the first one's render.
        result.current.setEnabled('b', true);
        result.current.setDefault('b', true);
      });
      expect(result.current.isWriting('b')).toBe(true);
      expect(result.current.isWriting('a')).toBe(false);
      expect(result.current.defaultPending).toBe(false);
      act(() => result.current.setEnabled('a', false));
      expect(mutations.ClusterEnabledSet.mock.calls).toEqual([
        [{ id: 'b', enabled: false }],
        [{ id: 'a', enabled: false }],
      ]);
      expect(mutations.ClusterDefaultSet).not.toHaveBeenCalled();

      await write.answer();
      expect(result.current.isWriting('b')).toBe(false);
    });

    it('holds every default write, and the row, while one is in flight', async () => {
      const pick = held();
      mutations.ClusterDefaultSet.mockReturnValueOnce(pick.promise);
      const { result } = renderWrites();

      act(() => {
        result.current.setDefault('b', true);
        result.current.setDefault('a', false);
        result.current.setEnabled('b', false);
      });
      expect(result.current.defaultPending).toBe(true);
      expect(result.current.isWriting('b')).toBe(true);
      expect(mutations.ClusterDefaultSet).toHaveBeenCalledExactlyOnceWith({ id: 'b', isDefault: true });
      expect(mutations.ClusterEnabledSet).not.toHaveBeenCalled();

      await pick.answer();
      expect(result.current.defaultPending).toBe(false);
      expect(result.current.isWriting('b')).toBe(false);
    });
  });

  describe('refusals', () => {
    it('keeps a refusal until the next write to the cluster', async () => {
      mutations.ClusterEnabledSet.mockResolvedValueOnce(refused);
      const { result } = renderWrites();

      await act(async () => result.current.setEnabled('b', false));
      expect(result.current.refusal('b')).toEqual({ kind: 'enabled', value: false });
      // Another cluster's write leaves it.
      await act(async () => result.current.setEnabled('a', false));
      expect(result.current.refusal('b')).toEqual({ kind: 'enabled', value: false });

      const retry = held();
      mutations.ClusterEnabledSet.mockReturnValueOnce(retry.promise);
      act(() => result.current.setEnabled('b', false));
      expect(result.current.refusal('b')).toBeUndefined();
      await retry.answer();
    });

    it('forgets a refusal a settled list shows was taken, for good', async () => {
      mutations.ClusterDefaultSet.mockResolvedValueOnce(refused);
      const { result, frame } = renderWrites();
      await act(async () => result.current.setDefault('b', true));
      expect(result.current.refusal('b')).toEqual({ kind: 'default', value: true });

      // A list not yet current proves nothing.
      frame([row('a'), row('b', 'd')], false);
      expect(result.current.refusal('b')).toBeDefined();

      frame([row('a'), row('b', 'd')]);
      expect(result.current.refusal('b')).toBeUndefined();
      frame([row('a', 'd'), row('b')]);
      expect(result.current.refusal('b')).toBeUndefined();
    });
  });
});

describe('settled', () => {
  it('holds while a pick is in flight, then until a settled list shows it whole', async () => {
    const pick = held();
    mutations.ClusterDefaultSet.mockReturnValueOnce(pick.promise);
    const { result, frame } = renderWrites();
    expect(result.current.settled).toBe(true);

    act(() => result.current.setDefault('b', true));
    expect(result.current.settled).toBe(false);
    await pick.answer();
    expect(result.current.settled).toBe(false);

    // b's frame before a's clear: a is still first among the defaults.
    frame([row('a', 'd'), row('b', 'd')]);
    expect(result.current.settled).toBe(false);
    // Current-looking rows the list cannot vouch for.
    frame([row('a'), row('b', 'd')], false);
    expect(result.current.settled).toBe(false);

    frame([row('a'), row('b', 'd')]);
    expect(result.current.settled).toBe(true);
  });

  it('forgets what the list showed, so a later change to the row holds nothing', async () => {
    const { result, frame } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    frame([row('a'), row('b', 'd')]);
    expect(result.current.settled).toBe(true);

    // Another window moves the default back.
    frame([row('a', 'd'), row('b')]);
    expect(result.current.settled).toBe(true);
  });

  it('waits on a disable alone, which clears the default', async () => {
    list.clusters = [row('a'), row('b', 'd')];
    const { result, frame } = renderWrites();
    await act(async () => result.current.setEnabled('b', false));
    expect(result.current.settled).toBe(false);

    // Disabled, but the frame clearing its default not yet in.
    frame([row('a'), row('b', 'd', 'off')]);
    expect(result.current.settled).toBe(false);
    frame([row('a'), row('b', 'off')]);
    expect(result.current.settled).toBe(true);
  });

  it('waits on a pick that a removal of the old default leaves standing', async () => {
    const { result, frame } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    await act(async () => result.current.setDefault('a', false));

    frame([row('a'), row('b')]);
    expect(result.current.settled).toBe(false);
    frame([row('a'), row('b', 'd')]);
    expect(result.current.settled).toBe(true);
  });

  it('waits on a pick and then a disable of the same row, in the order made', async () => {
    const { result, frame } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    await act(async () => result.current.setEnabled('b', false));

    // One frame for both: b's pick never shows.
    frame([row('a'), row('b', 'off')]);
    expect(result.current.settled).toBe(true);
  });

  it('keeps an accepted write when a later one is refused', async () => {
    const { result, frame } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    mutations.ClusterEnabledSet.mockResolvedValueOnce(refused);
    await act(async () => result.current.setEnabled('b', false));
    expect(result.current.settled).toBe(false);

    frame([row('a'), row('b', 'd')]);
    expect(result.current.settled).toBe(true);
  });

  it('counts a row gone as showing its writes', async () => {
    const { result, frame } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    frame([row('a')]);
    expect(result.current.settled).toBe(true);
  });

  it('settles after a refused write', async () => {
    mutations.ClusterDefaultSet.mockResolvedValueOnce(refused);
    const { result } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    expect(result.current.settled).toBe(true);
  });
});
