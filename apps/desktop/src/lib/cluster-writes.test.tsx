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

const { mutations, kube } = vi.hoisted(() => ({
  mutations: {} as Record<string, Mock<(variables: unknown) => Promise<Answer>>>,
  kube: { defaultClusterID: '', clusters: null } as {
    defaultClusterID: string | null;
    clusters: { id: string; spec: { isDefault: boolean } }[] | null;
  },
}));
vi.mock('urql', () => ({
  useMutation: (doc: string) => {
    mutations[doc] ??= vi.fn();
    return [{}, mutations[doc]];
  },
}));
// Each document is its name, so the mock can tell the mutations apart.
vi.mock('@/gql', () => ({ graphql: (source: string) => /(?:query|mutation|subscription) (\w+)/.exec(source)![1] }));
vi.mock('@/lib/kube-config', () => ({
  useKubeConfig: () => ({
    kubeConfig: kube.defaultClusterID === null ? null : { defaultClusterID: kube.defaultClusterID },
  }),
}));

vi.mock('@/lib/clusters', () => ({ useClusters: () => ({ clusters: kube.clusters }) }));

const { ClusterWritesProvider, useClusterWrites, useDefaultWritesSettled } = await import('./cluster-writes');

// A mutation's answer, held until the test gives it.
function held() {
  let answer!: (result: Answer) => void;
  const promise = new Promise<Answer>((resolve) => {
    answer = resolve;
  });
  return { promise, answer: (result: Answer = {}) => act(async () => answer(result)) };
}

const refused: Answer = { error: new Error('refused') };

const renderWrites = () =>
  renderHook(() => ({ writes: useClusterWrites(), settled: useDefaultWritesSettled() }), {
    wrapper: ClusterWritesProvider,
  });

beforeEach(() => {
  kube.defaultClusterID = '';
  kube.clusters = null;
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
        result.current.writes.setEnabled('a', false);
        // A second click before the first one's render.
        result.current.writes.setEnabled('a', true);
      });
      expect(result.current.writes.isEnabling('a')).toBe(true);
      expect(result.current.writes.isEnabling('b')).toBe(false);
      act(() => result.current.writes.setEnabled('b', true));
      expect(mutations.ClusterEnabledSet.mock.calls).toEqual([
        [{ id: 'a', enabled: false }],
        [{ id: 'b', enabled: true }],
      ]);

      await write.answer();
      expect(result.current.writes.isEnabling('a')).toBe(false);
      expect(result.current.writes.refusal('a')).toBeUndefined();
    });

    it('keeps a refusal until the next write to the cluster', async () => {
      mutations.ClusterEnabledSet.mockResolvedValueOnce(refused);
      const { result } = renderWrites();

      await act(async () => result.current.writes.setEnabled('a', false));
      expect(result.current.writes.isEnabling('a')).toBe(false);
      expect(result.current.writes.refusal('a')).toEqual({ kind: 'enabled', value: false });

      // Another cluster's write leaves it.
      await act(async () => result.current.writes.setEnabled('b', false));
      expect(result.current.writes.refusal('a')).toEqual({ kind: 'enabled', value: false });

      const retry = held();
      mutations.ClusterEnabledSet.mockReturnValueOnce(retry.promise);
      act(() => result.current.writes.setEnabled('a', false));
      expect(result.current.writes.refusal('a')).toBeUndefined();
      await retry.answer();
    });
  });

  describe('default writes', () => {
    it('holds every default write while one is in flight', async () => {
      const first = held();
      mutations.ClusterDefaultSet.mockReturnValueOnce(first.promise);
      const { result } = renderWrites();

      act(() => {
        result.current.writes.setDefault('a', true);
        result.current.writes.setDefault('b', true);
      });
      expect(result.current.writes.defaultPending).toBe(true);
      act(() => result.current.writes.setDefault('c', true));
      expect(mutations.ClusterDefaultSet).toHaveBeenCalledExactlyOnceWith({ id: 'a', isDefault: true });

      await first.answer();
      expect(result.current.writes.defaultPending).toBe(false);
      expect(result.current.writes.acceptedDefault).toEqual({ id: 'a', isDefault: true });
      act(() => result.current.writes.setDefault('b', true));
      expect(mutations.ClusterDefaultSet).toHaveBeenLastCalledWith({ id: 'b', isDefault: true });
    });

    it('keeps a refusal on its cluster, and the last pick it took', async () => {
      const { result } = renderWrites();
      await act(async () => result.current.writes.setDefault('a', true));

      mutations.ClusterDefaultSet.mockResolvedValueOnce(refused);
      await act(async () => result.current.writes.setDefault('a', false));
      expect(result.current.writes.refusal('a')).toEqual({ kind: 'default', value: false });
      expect(result.current.writes.acceptedDefault).toEqual({ id: 'a', isDefault: true });

      await act(async () => result.current.writes.setDefault('a', true));
      expect(result.current.writes.refusal('a')).toBeUndefined();
    });
  });
});

describe('useDefaultWritesSettled', () => {
  it('holds while a pick is in flight, then until the kubeconfig watch shows it', async () => {
    const pick = held();
    mutations.ClusterDefaultSet.mockReturnValueOnce(pick.promise);
    const { result, rerender } = renderWrites();
    expect(result.current.settled).toBe(true);

    act(() => result.current.writes.setDefault('a', true));
    expect(result.current.settled).toBe(false);
    await pick.answer();
    expect(result.current.settled).toBe(false);

    kube.defaultClusterID = 'a';
    rerender();
    expect(result.current.settled).toBe(true);
  });

  it('waits on a kubeconfig not yet read', async () => {
    kube.defaultClusterID = null;
    const { result } = renderWrites();
    await act(async () => result.current.writes.setDefault('a', true));
    expect(result.current.settled).toBe(false);
  });

  it('settles on a removal once its record drops the flag, whatever the kubeconfig falls back to', async () => {
    const { result, rerender } = renderWrites();
    await act(async () => result.current.writes.setDefault('a', false));
    expect(result.current.settled).toBe(false);

    kube.clusters = [{ id: 'a', spec: { isDefault: true } }];
    rerender();
    expect(result.current.settled).toBe(false);

    // The current-context: still the kubeconfig's default.
    kube.defaultClusterID = 'a';
    kube.clusters = [{ id: 'a', spec: { isDefault: false } }];
    rerender();
    expect(result.current.settled).toBe(true);
  });

  it('settles after a refused pick', async () => {
    mutations.ClusterDefaultSet.mockResolvedValueOnce(refused);
    const { result } = renderWrites();
    await act(async () => result.current.writes.setDefault('a', true));
    expect(result.current.settled).toBe(true);
  });
});
