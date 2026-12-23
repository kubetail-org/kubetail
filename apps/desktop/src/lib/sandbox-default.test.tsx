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
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { capabilitiesOf, sandboxDefaultOf } from '@/test-utils';

// The seams: the watch's frames, folded by the hook's own reducer, and the two
// mutations, answering what each test stages.
const { watch, setMock, clearMock, reopen } = vi.hoisted(() => ({
  watch: {} as {
    frames?: unknown[];
    phase?: string;
    args?: { variables?: unknown; pause?: boolean };
    options?: unknown;
    reduce?: { restart?: unknown };
  },
  setMock: vi.fn(),
  clearMock: vi.fn(),
  reopen: vi.fn(),
}));
vi.mock('@/lib/graphql/use-folded-subscription', () => ({
  perFrame:
    <D, R>(step: (prev: R | undefined, frame: D) => R) =>
    (prev: R | undefined, frames: D[]) =>
      frames.reduce<R | undefined>(step, prev),
  useFoldedSubscription: (
    args: { variables?: unknown; pause?: boolean },
    reduce: { (prev: unknown, frames: unknown[]): unknown; restart?: unknown },
    options: unknown,
  ) => {
    watch.args = args;
    watch.reduce = reduce;
    watch.options = options;
    const data = watch.frames && !args.pause ? reduce(undefined, watch.frames) : undefined;
    return { data, phase: watch.phase, reopen };
  },
}));
// The set mutation is the hook's first useMutation, the clear its second.
let mutations = 0;
vi.mock('urql', () => ({
  useMutation: () => {
    mutations += 1;
    return [{}, mutations % 2 === 1 ? setMock : clearMock];
  },
}));
vi.mock('@/gql', () => ({ graphql: () => ({}) }));

const { ChatSwitchProvider } = await import('./chat-switch');
const { startingSandbox, useSandboxDefault, useSandboxDefaultChanging, useSandboxDefaultSwitch } =
  await import('./sandbox-default');

const wrapper = ({ children }: { children: ReactNode }) => <ChatSwitchProvider>{children}</ChatSwitchProvider>;

const OUTSIDE = sandboxDefaultOf({ enabled: { value: false, source: 'Cluster' } });

beforeEach(() => {
  vi.clearAllMocks();
  watch.frames = undefined;
  watch.phase = 'connecting';
  mutations = 0;
});

describe('useSandboxDefault', () => {
  it("is undefined until the first frame, then holds the scope's latest default", () => {
    const { result, rerender } = renderHook(() => useSandboxDefault('c1'));
    expect(result.current).toEqual({ sandboxDefault: undefined, readFailed: false, retry: reopen });

    watch.frames = [{ sandboxDefaultStateWatch: sandboxDefaultOf() }, { sandboxDefaultStateWatch: OUTSIDE }];
    rerender();
    expect(result.current.sandboxDefault).toEqual(OUTSIDE);
    expect(watch.args?.variables).toEqual({ clusterID: 'c1' });
    expect(watch.options).toEqual({ unshared: true });
    // A reconnect blanks it: a send must not name a default changed meanwhile.
    expect(watch.reduce?.restart).toBeUndefined();
  });

  it('reads every cluster with no cluster, and nothing while paused', () => {
    renderHook(() => useSandboxDefault(null));
    expect(watch.args?.variables).toEqual({ clusterID: null });

    watch.frames = [{ sandboxDefaultStateWatch: OUTSIDE }];
    const { result } = renderHook(() => useSandboxDefault(undefined));
    expect(watch.args?.pause).toBe(true);
    expect(result.current.sandboxDefault).toBeUndefined();
  });

  it('says the read failed when the watch fails before it answers', () => {
    watch.phase = 'failed';
    const { result } = renderHook(() => useSandboxDefault('c1'));
    expect(result.current).toEqual({ sandboxDefault: undefined, readFailed: true, retry: reopen });
  });
});

describe('startingSandbox', () => {
  it("is each default's value, and null for a platform the build lacks", () => {
    const defaults = sandboxDefaultOf({
      fullNetwork: { value: true, source: 'Global' },
      gcp: { value: false, source: 'Cluster' },
    });
    expect(startingSandbox(defaults)).toEqual({
      enabled: true,
      capabilities: capabilitiesOf(true, { aws: true, gcp: false }),
    });
    expect(startingSandbox(OUTSIDE).enabled).toBe(false);
    expect(startingSandbox(sandboxDefaultOf({ aws: null })).capabilities).toEqual(capabilitiesOf(false));
  });
});

describe('useSandboxDefaultSwitch', () => {
  // An answer held until the test lets it go.
  function deferred(mock: typeof setMock) {
    let resolve!: (value: unknown) => void;
    mock.mockReturnValueOnce(
      new Promise((r) => {
        resolve = r;
      }),
    );
    return (value: unknown) => act(async () => resolve(value));
  }

  const renderSwitch = (clusterID: string | null = 'c1') =>
    renderHook(
      () => ({
        change: useSandboxDefaultSwitch(clusterID),
        changing: useSandboxDefaultChanging('c1'),
        other: useSandboxDefaultChanging('c2'),
        none: useSandboxDefaultChanging(undefined),
      }),
      { wrapper },
    );

  it('writes the default, and is changing until the mutation answers', async () => {
    const answer = deferred(setMock);
    const { result } = renderSwitch();

    act(() => result.current.change.set({ enabled: false }));
    expect(setMock).toHaveBeenCalledWith({ clusterID: 'c1', patch: { enabled: false } });
    expect(result.current.change.switching).toBe(true);
    expect(result.current.changing).toBe(true);
    // Another cluster's default does not move with this one.
    expect(result.current.other).toBe(false);

    await answer({ data: {} });
    expect(result.current.change.switching).toBe(false);
    expect(result.current.changing).toBe(false);
  });

  it("clears the cluster's defaults to every cluster's", async () => {
    const answer = deferred(clearMock);
    const { result } = renderSwitch();

    act(() => result.current.change.clear({ enabled: false, capabilities: { aws: true } }));
    expect(clearMock).toHaveBeenCalledWith({
      clusterID: 'c1',
      expected: { enabled: false, capabilities: { aws: true } },
    });
    expect(result.current.changing).toBe(true);

    await answer({ data: {} });
    expect(result.current.changing).toBe(false);
  });

  // The hold ends with the answer, whether it took or not.
  it('stops changing when the mutation fails', async () => {
    setMock.mockRejectedValue(new Error('server unreachable'));
    const { result } = renderSwitch();

    await act(async () => {
      result.current.change.set({ enabled: false });
    });
    expect(result.current.changing).toBe(false);
  });

  // Every cluster's default moves a window with no cluster yet, and every other.
  it("holds every scope while every cluster's default changes", async () => {
    const answer = deferred(setMock);
    const { result } = renderSwitch(null);

    act(() => result.current.change.set({ enabled: false }));
    expect(result.current.none).toBe(true);
    expect(result.current.changing).toBe(true);
    expect(result.current.other).toBe(true);
    await answer({ data: {} });
  });

  // Local-Server refuses a clear that would land elsewhere than its caller saw.
  it('says when a clear was refused because every cluster changed, until the next change', async () => {
    clearMock.mockResolvedValue({ error: { graphQLErrors: [{ extensions: { code: 'KUBETAIL_CONFLICT' } }] } });
    const { result } = renderSwitch();
    expect(result.current.change.everyClusterChanged).toBe(false);

    await act(async () => {
      result.current.change.clear({ enabled: true });
    });
    expect(result.current.change.everyClusterChanged).toBe(true);
    expect(result.current.changing).toBe(false);

    setMock.mockResolvedValue({ data: {} });
    await act(async () => {
      result.current.change.set({ enabled: true });
    });
    expect(result.current.change.everyClusterChanged).toBe(false);

    clearMock.mockResolvedValue({ data: {} });
    await act(async () => {
      result.current.change.clear({ enabled: true });
    });
    expect(result.current.change.everyClusterChanged).toBe(false);
  });

  // Every cluster's default has nothing to go back to.
  it("clears nothing for every cluster's default", () => {
    const { result } = renderSwitch(null);
    act(() => result.current.change.clear({ enabled: true }));
    expect(clearMock).not.toHaveBeenCalled();
    expect(result.current.change.switching).toBe(false);
  });
});
