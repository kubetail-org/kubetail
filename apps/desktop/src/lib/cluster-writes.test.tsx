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

import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';

type Answer = { error?: unknown };
type ClusterRecord = { id: string; spec: { enabled: boolean; isDefault: boolean } };

const { mutations, watch } = vi.hoisted(() => ({
  mutations: {} as Record<string, Mock<(variables: unknown) => Promise<Answer>>>,
  watch: { clusters: null, phase: 'live' } as { clusters: ClusterRecord[] | null; phase: SubscriptionPhase },
}));
vi.mock('urql', () => ({
  useMutation: (doc: string) => {
    mutations[doc] ??= vi.fn();
    return [{}, mutations[doc]];
  },
}));
// Each document is its name, so the mock can tell the mutations apart.
vi.mock('@/gql', () => ({ graphql: (source: string) => /(?:query|mutation|subscription) (\w+)/.exec(source)![1] }));
vi.mock('@/lib/clusters', () => ({ useClusters: () => ({ clusters: watch.clusters, phase: watch.phase }) }));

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

const record = (id: string, enabled = true, isDefault = false): ClusterRecord => ({ id, spec: { enabled, isDefault } });

function renderWrites() {
  const rendered = renderHook(() => useClusterWrites(), { wrapper: ClusterWritesProvider });
  // Delivers a watch frame.
  const frame = (clusters: ClusterRecord[] | null, phase: SubscriptionPhase = 'live') => {
    watch.clusters = clusters;
    watch.phase = phase;
    rendered.rerender();
  };
  return { ...rendered, frame };
}

beforeEach(() => {
  watch.clusters = [record('a'), record('b')];
  watch.phase = 'live';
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

  describe('enabled writes', () => {
    it('holds the cluster while its write is in flight, sending no second one', async () => {
      const write = held();
      mutations.ClusterEnabledSet.mockReturnValueOnce(write.promise);
      const { result } = renderWrites();

      act(() => {
        result.current.setEnabled('a', false);
        // A second click before the first one's render.
        result.current.setEnabled('a', true);
      });
      expect(result.current.isEnabling('a')).toBe(true);
      expect(result.current.isEnabling('b')).toBe(false);
      act(() => result.current.setEnabled('b', false));
      expect(mutations.ClusterEnabledSet.mock.calls).toEqual([
        [{ id: 'a', enabled: false }],
        [{ id: 'b', enabled: false }],
      ]);

      await write.answer();
      expect(result.current.isEnabling('a')).toBe(false);
      expect(result.current.refusal('a')).toBeUndefined();
    });

    it('keeps a refusal until the next write to the cluster', async () => {
      mutations.ClusterEnabledSet.mockResolvedValueOnce(refused);
      const { result } = renderWrites();

      await act(async () => result.current.setEnabled('a', false));
      expect(result.current.isEnabling('a')).toBe(false);
      expect(result.current.refusal('a')).toEqual({ kind: 'enabled', value: false });

      // Another cluster's write leaves it.
      await act(async () => result.current.setEnabled('b', false));
      expect(result.current.refusal('a')).toEqual({ kind: 'enabled', value: false });

      const retry = held();
      mutations.ClusterEnabledSet.mockReturnValueOnce(retry.promise);
      act(() => result.current.setEnabled('a', false));
      expect(result.current.refusal('a')).toBeUndefined();
      await retry.answer();
    });

    it('drops a refusal the watch shows was taken after all', async () => {
      mutations.ClusterEnabledSet.mockResolvedValueOnce(refused);
      const { result, frame } = renderWrites();
      await act(async () => result.current.setEnabled('a', false));
      expect(result.current.refusal('a')).toBeDefined();

      frame([record('a', false), record('b')]);
      expect(result.current.refusal('a')).toBeUndefined();
    });
  });

  describe('default writes', () => {
    it('holds every default write while one is in flight', async () => {
      const first = held();
      mutations.ClusterDefaultSet.mockReturnValueOnce(first.promise);
      const { result } = renderWrites();

      act(() => {
        result.current.setDefault('a', true);
        result.current.setDefault('b', true);
      });
      expect(result.current.defaultPending).toBe(true);
      expect(mutations.ClusterDefaultSet).toHaveBeenCalledExactlyOnceWith({ id: 'a', isDefault: true });

      await first.answer();
      expect(result.current.defaultPending).toBe(false);
      act(() => result.current.setDefault('b', true));
      expect(mutations.ClusterDefaultSet).toHaveBeenLastCalledWith({ id: 'b', isDefault: true });
    });

    it('draws a refusal on its cluster', async () => {
      mutations.ClusterDefaultSet.mockResolvedValueOnce(refused);
      const { result } = renderWrites();
      await act(async () => result.current.setDefault('a', true));
      expect(result.current.refusal('a')).toEqual({ kind: 'default', value: true });
    });
  });

  it('draws only the refusal of the latest write to a row', async () => {
    const disable = held();
    mutations.ClusterEnabledSet.mockReturnValueOnce(disable.promise);
    mutations.ClusterDefaultSet.mockResolvedValueOnce(refused);
    const { result } = renderWrites();

    act(() => result.current.setEnabled('a', false));
    await act(async () => result.current.setDefault('a', true));
    expect(result.current.refusal('a')).toEqual({ kind: 'default', value: true });

    // The disable answers late, refused: the default's refusal stays, and the lock goes.
    await disable.answer(refused);
    expect(result.current.isEnabling('a')).toBe(false);
    expect(result.current.refusal('a')).toEqual({ kind: 'default', value: true });
  });
});

describe('settled', () => {
  it('holds while a write is in flight, then until the watch shows it', async () => {
    const pick = held();
    mutations.ClusterDefaultSet.mockReturnValueOnce(pick.promise);
    const { result, frame } = renderWrites();
    expect(result.current.settled).toBe(true);

    act(() => result.current.setDefault('b', true));
    expect(result.current.settled).toBe(false);
    await pick.answer();
    expect(result.current.settled).toBe(false);

    frame([record('a'), record('b', true, true)]);
    expect(result.current.settled).toBe(true);
  });

  it('forgets a pick once the watch shows it, so a later change to the record holds nothing', async () => {
    const { result, frame } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    frame([record('a'), record('b', true, true)]);

    // Disabling b clears its default flag.
    await act(async () => result.current.setEnabled('b', false));
    expect(result.current.settled).toBe(false);
    frame([record('a'), record('b', false, false)]);
    expect(result.current.settled).toBe(true);
  });

  it('waits on a disable alone, which can move the default', async () => {
    watch.clusters = [record('a'), record('b', true, true)];
    const { result, frame } = renderWrites();
    await act(async () => result.current.setEnabled('b', false));
    expect(result.current.settled).toBe(false);

    frame([record('a'), record('b', false, false)]);
    expect(result.current.settled).toBe(true);
  });

  it('follows only the later of two writes the watch may fold together', async () => {
    const { result, frame } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    await act(async () => result.current.setEnabled('b', false));
    await act(async () => result.current.setDefault('a', true));

    // One frame: b's pick never shows.
    frame([record('a', true, true), record('b', false, false)]);
    expect(result.current.settled).toBe(true);
  });

  it('keeps following a write a refused one did not replace', async () => {
    const { result, frame } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    mutations.ClusterEnabledSet.mockResolvedValueOnce(refused);
    await act(async () => result.current.setEnabled('b', false));
    expect(result.current.settled).toBe(false);

    frame([record('a'), record('b', true, true)]);
    expect(result.current.settled).toBe(true);
  });

  it('counts a record gone as showing its writes', async () => {
    const { result, frame } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    frame([record('a')]);
    expect(result.current.settled).toBe(true);
  });

  it('holds nothing while the watch is not live, and follows again once it is', async () => {
    const { result, frame } = renderWrites();
    await act(async () => result.current.setDefault('b', true));
    frame(watch.clusters, 'failed');
    expect(result.current.settled).toBe(true);

    frame([record('a'), record('b')], 'live');
    expect(result.current.settled).toBe(false);
  });

  it('settles after a refused write', async () => {
    mutations.ClusterDefaultSet.mockResolvedValueOnce(refused);
    const { result } = renderWrites();
    await act(async () => result.current.setDefault('a', true));
    expect(result.current.settled).toBe(true);
  });

  it('follows no write a later one to the cluster overtook', async () => {
    const disable = held();
    mutations.ClusterEnabledSet.mockReturnValueOnce(disable.promise);
    const { result, frame } = renderWrites();
    act(() => result.current.setEnabled('a', false));
    await act(async () => result.current.setDefault('a', true));
    frame([record('a', true, true), record('b')]);

    await disable.answer();
    expect(result.current.settled).toBe(true);
  });
});
