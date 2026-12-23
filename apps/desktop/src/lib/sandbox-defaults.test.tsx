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

import { capabilitiesOf, sandboxDefaultsOf } from '@/test-utils';

// The seams: the watch's frames, folded by the hook's own reducer, and the two
// mutations, answering what each test stages.
const { watch, setMock, clearMock, reopen } = vi.hoisted(() => ({
  watch: {} as {
    frames?: unknown[];
    phase?: string;
    error?: unknown;
    opened: number;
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
    watch.opened += 1;
    watch.reduce = reduce;
    watch.options = options;
    const data = watch.frames && !args.pause ? reduce(undefined, watch.frames) : undefined;
    return { data, phase: watch.phase, error: watch.error, reopen };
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
const { windowCluster } = vi.hoisted((): { windowCluster: { id: string | undefined } } => ({
  windowCluster: { id: 'c1' },
}));
vi.mock('@/lib/active-cluster', () => ({ useActiveCluster: () => ({ clusterID: windowCluster.id }) }));

const { ChatSwitchProvider } = await import('./chat-switch');
const {
  startingSandbox,
  useSandboxDefaults,
  useSandboxDefaultsChanging,
  useSandboxDefaultsSwitch,
  useActiveClusterSandboxDefaults,
  SandboxDefaultsProvider,
} = await import('./sandbox-defaults');

const wrapper = ({ children }: { children: ReactNode }) => <ChatSwitchProvider>{children}</ChatSwitchProvider>;

const OUTSIDE = sandboxDefaultsOf({ enabled: { value: false, source: 'Cluster' } });

beforeEach(() => {
  vi.clearAllMocks();
  watch.frames = undefined;
  watch.phase = 'connecting';
  watch.error = undefined;
  watch.opened = 0;
  windowCluster.id = 'c1';
  mutations = 0;
});

describe('useSandboxDefaults', () => {
  it("holds the scope's latest default through a reconnect, as not live", () => {
    const { result, rerender } = renderHook(() => useSandboxDefaults('c1'));
    expect(result.current).toEqual({ sandboxDefaults: undefined, live: false, readFailed: false, retry: reopen });

    watch.frames = [{ sandboxDefaultsStateWatch: sandboxDefaultsOf() }, { sandboxDefaultsStateWatch: OUTSIDE }];
    watch.phase = 'live';
    rerender();
    expect(result.current).toMatchObject({ sandboxDefaults: OUTSIDE, live: true });
    expect(watch.args?.variables).toEqual({ clusterID: 'c1' });
    expect(watch.options).toEqual({ unshared: true });
    expect(watch.reduce?.restart).toBeDefined();

    watch.phase = 'reconnecting';
    rerender();
    expect(result.current).toMatchObject({ sandboxDefaults: OUTSIDE, live: false, readFailed: false });
  });

  it('reads every cluster with no cluster, and nothing while paused', () => {
    renderHook(() => useSandboxDefaults(null));
    expect(watch.args?.variables).toEqual({ clusterID: null });

    watch.frames = [{ sandboxDefaultsStateWatch: OUTSIDE }];
    const { result } = renderHook(() => useSandboxDefaults(undefined));
    expect(watch.args?.pause).toBe(true);
    expect(result.current.sandboxDefaults).toBeUndefined();
  });

  it('says the read fails until the watch is live, with a default held or none', () => {
    watch.phase = 'failed';
    watch.error = new Error('refused');
    const { result, rerender } = renderHook(() => useSandboxDefaults('c1'));
    expect(result.current).toMatchObject({ sandboxDefaults: undefined, readFailed: true });

    watch.frames = [{ sandboxDefaultsStateWatch: OUTSIDE }];
    watch.phase = 'reconnecting';
    rerender();
    expect(result.current).toMatchObject({ sandboxDefaults: OUTSIDE, readFailed: true });

    watch.phase = 'live';
    rerender();
    expect(result.current.readFailed).toBe(false);
  });
});

describe('useActiveClusterSandboxDefaults', () => {
  const inWindow = ({ children }: { children: ReactNode }) => (
    <SandboxDefaultsProvider>{children}</SandboxDefaultsProvider>
  );

  // The hold is keyed on the request, so another cluster's asks anew.
  it("reads the window's cluster's default, following it, and nothing with none", () => {
    watch.frames = [{ sandboxDefaultsStateWatch: OUTSIDE }];
    watch.phase = 'live';
    const { result, rerender } = renderHook(() => useActiveClusterSandboxDefaults(), { wrapper: inWindow });
    expect(result.current).toMatchObject({ sandboxDefaults: OUTSIDE, live: true });
    expect(watch.args?.variables).toEqual({ clusterID: 'c1' });
    windowCluster.id = 'c2';
    rerender();
    expect(watch.args?.variables).toEqual({ clusterID: 'c2' });
    windowCluster.id = undefined;
    rerender();
    expect(watch.args?.pause).toBe(true);
  });

  // The window's watch is the composer's: Send waits until it shows the change
  // Settings made, however late it delivers it after the mutation answered.
  it("holds a new chat's Send until the window's watch shows the change", async () => {
    watch.frames = [{ sandboxDefaultsStateWatch: sandboxDefaultsOf({ revision: 6 }) }];
    watch.phase = 'live';
    let answer!: (value: unknown) => void;
    setMock.mockReturnValueOnce(
      new Promise((r) => {
        answer = r;
      }),
    );
    const useComposer = () => {
      const { sandboxDefaults } = useActiveClusterSandboxDefaults();
      return {
        sandboxDefaults,
        changing: useSandboxDefaultsChanging(sandboxDefaults?.revision),
        settings: useSandboxDefaultsSwitch(null),
      };
    };
    const { result, rerender } = renderHook(useComposer, {
      wrapper: ({ children }) => (
        <ChatSwitchProvider>
          <SandboxDefaultsProvider>{children}</SandboxDefaultsProvider>
        </ChatSwitchProvider>
      ),
    });
    expect(result.current.changing).toBe(false);

    act(() => result.current.settings.set({ enabled: false }));
    await act(async () => answer({ data: { sandboxDefaultsSet: { revision: 7 } } }));
    rerender();
    expect(result.current.sandboxDefaults?.enabled.value).toBe(true);
    expect(result.current.changing).toBe(true);

    watch.frames = [
      ...watch.frames,
      { sandboxDefaultsStateWatch: sandboxDefaultsOf({ enabled: { value: false, source: 'Global' }, revision: 7 }) },
    ];
    rerender();
    expect(result.current.sandboxDefaults?.enabled.value).toBe(false);
    expect(result.current.changing).toBe(false);
  });

  it('opens one watch however many read it', () => {
    renderHook(() => [useActiveClusterSandboxDefaults(), useActiveClusterSandboxDefaults()], { wrapper: inWindow });
    expect(watch.opened).toBe(1);
  });

  it('refuses a reader outside the provider', () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => {});
    expect(() => renderHook(() => useActiveClusterSandboxDefaults())).toThrow(/SandboxDefaultsProvider/);
    spy.mockRestore();
  });
});

describe('startingSandbox', () => {
  it("is each default's value, and null for a platform the build lacks", () => {
    const defaults = sandboxDefaultsOf({
      fullNetwork: { value: true, source: 'Global' },
      gcp: { value: false, source: 'Cluster' },
    });
    expect(startingSandbox(defaults)).toEqual({
      enabled: true,
      capabilities: capabilitiesOf(true, { aws: true, gcp: false }),
    });
    expect(startingSandbox(OUTSIDE).enabled).toBe(false);
    expect(startingSandbox(sandboxDefaultsOf({ aws: null })).capabilities).toEqual(capabilitiesOf(false));
  });
});

describe('useSandboxDefaultsSwitch', () => {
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

  // `watched` is the revision the composer's watch shows.
  const renderSwitch = (clusterID: string | null = 'c1') =>
    renderHook(
      ({ watched }) => ({
        change: useSandboxDefaultsSwitch(clusterID),
        changing: useSandboxDefaultsChanging(watched),
      }),
      { wrapper, initialProps: { watched: 3 } },
    );

  // The answer can come before the composer's watch delivers the change: a send
  // then would create the chat with the old default.
  it('writes the default, and is changing until the watch shows the revision it committed', async () => {
    const answer = deferred(setMock);
    const { result, rerender } = renderSwitch();

    act(() => result.current.change.set({ enabled: false }));
    expect(setMock).toHaveBeenCalledWith({ clusterID: 'c1', patch: { enabled: false } });
    expect(result.current.change.switching).toBe(true);
    expect(result.current.changing).toBe(true);

    await answer({ data: { sandboxDefaultsSet: { revision: 4 } } });
    // Settings reads its own watch, so its control is back.
    expect(result.current.change.switching).toBe(false);
    expect(result.current.changing).toBe(true);

    rerender({ watched: 4 });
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

    await answer({ data: { sandboxDefaultsClear: { revision: 3 } } });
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

  // Local-Server refuses a create past any scope's change, so a composer on one
  // cluster waits for a change to every cluster's defaults or to another's.
  it.each([null, 'c2'])('holds a composer on any cluster while scope %s changes', async (clusterID) => {
    const answer = deferred(setMock);
    const { result, rerender } = renderSwitch(clusterID);

    act(() => result.current.change.set({ enabled: false }));
    expect(result.current.changing).toBe(true);
    await answer({ data: { sandboxDefaultsSet: { revision: 4 } } });
    expect(result.current.changing).toBe(true);
    rerender({ watched: 4 });
    expect(result.current.changing).toBe(false);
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

    setMock.mockResolvedValue({ data: { sandboxDefaultsSet: { revision: 1 } } });
    await act(async () => {
      result.current.change.set({ enabled: true });
    });
    expect(result.current.change.everyClusterChanged).toBe(false);

    clearMock.mockResolvedValue({ data: { sandboxDefaultsClear: { revision: 2 } } });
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
