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

import { act, render, renderHook } from '@testing-library/react';
import { useEffect } from 'react';
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ChatSwitchProvider, useChatSwitch, useSwitchingUntilWatched, useWatchedSwitch } from './chat-switch';

const commit = vi.fn<(value: boolean) => Promise<number | undefined>>();

// The commit's answer, held until the test lets it go.
function deferred() {
  let resolve!: (result: number | undefined) => void;
  commit.mockReturnValueOnce(
    new Promise((r) => {
      resolve = r;
    }),
  );
  return (result: number | undefined) => act(async () => resolve(result));
}

const wrapper = ({ children }: { children: ReactNode }) => <ChatSwitchProvider>{children}</ChatSwitchProvider>;

beforeEach(() => {
  vi.clearAllMocks();
});

describe('useChatSwitch', () => {
  const renderSwitch = (watchedRevision: number | undefined) =>
    renderHook(({ revision }) => useChatSwitch('sandbox:c1', revision, commit), {
      wrapper,
      initialProps: { revision: watchedRevision },
    });

  it('commits the switch, and is switching until the watch shows the revision it committed', async () => {
    const answer = deferred();
    const { result, rerender } = renderSwitch(1);
    expect(result.current.switching).toBe(false);

    act(() => {
      result.current.switchTo(true);
    });
    expect(commit).toHaveBeenCalledWith(true);
    expect(result.current.switching).toBe(true);

    // The mutation's answer comes before the watch's frame: a send now would pass
    // the old value.
    await answer(2);
    expect(result.current.switching).toBe(true);

    rerender({ revision: 2 });
    expect(result.current.switching).toBe(false);

    // Settled: a later switch from another window is not this one's to wait on.
    rerender({ revision: 3 });
    expect(result.current.switching).toBe(false);
  });

  it('stops switching once the mutation answers when the watch got there first', async () => {
    const answer = deferred();
    const { result, rerender } = renderSwitch(1);
    act(() => {
      result.current.switchTo(true);
    });
    rerender({ revision: 2 });
    expect(result.current.switching).toBe(true);

    await answer(2);
    expect(result.current.switching).toBe(false);
  });

  // Another window's commit lands in the same batch of frames, so this window
  // never sees its own revision, or the value it set.
  it('settles when a later commit supersedes it before its frame renders', async () => {
    const answer = deferred();
    const { result, rerender } = renderSwitch(1);
    act(() => {
      result.current.switchTo(true);
    });
    await answer(2);
    expect(result.current.switching).toBe(true);

    rerender({ revision: 3 });
    expect(result.current.switching).toBe(false);
  });

  it('is switching while the watch shows no chat', async () => {
    const answer = deferred();
    const { result } = renderSwitch(undefined);
    act(() => {
      result.current.switchTo(true);
    });
    await answer(2);
    expect(result.current.switching).toBe(true);
  });

  it('stops switching when the mutation fails', async () => {
    const answer = deferred();
    const { result } = renderSwitch(1);
    act(() => {
      result.current.switchTo(true);
    });

    await answer(undefined);
    expect(result.current.switching).toBe(false);
  });

  // Two commits in flight could land in either order, so a switch made meanwhile
  // waits for the one out, and only the newest of those goes.
  it('commits a switch made while one is in flight after it, only the newest', async () => {
    const first = deferred();
    const second = deferred();
    const { result, rerender } = renderSwitch(1);
    act(() => result.current.switchTo(true));
    act(() => result.current.switchTo(false));
    act(() => result.current.switchTo(true));
    expect(commit).toHaveBeenCalledOnce();

    await first(2);
    expect(commit).toHaveBeenCalledTimes(2);
    expect(commit).toHaveBeenLastCalledWith(true);
    rerender({ revision: 2 });
    expect(result.current.switching).toBe(true);

    await second(3);
    rerender({ revision: 3 });
    expect(result.current.switching).toBe(false);
  });

  // The queued switch still goes: the one before it failed, not this one.
  it('commits a switch made meanwhile after one that fails, and waits on it alone', async () => {
    const first = deferred();
    const second = deferred();
    const { result, rerender } = renderSwitch(1);
    act(() => result.current.switchTo(true));
    act(() => result.current.switchTo(false));

    await first(undefined);
    expect(commit).toHaveBeenLastCalledWith(false);
    expect(result.current.switching).toBe(true);
    await second(2);
    rerender({ revision: 2 });
    expect(result.current.switching).toBe(false);
  });

  // A commit that answered is in the chat whatever a later switch does: the wait,
  // and the value drawn, stay its own until the watch shows it.
  it('waits on the newest commit when a switch queued after it fails', async () => {
    const first = deferred();
    const second = deferred();
    const { result, rerender } = renderSwitch(1);
    act(() => result.current.switchTo(true));
    act(() => result.current.switchTo(false));

    await first(4);
    await second(undefined);
    expect(result.current.switching).toBe(true);
    expect(result.current.pending).toBe(true);

    rerender({ revision: 4 });
    expect(result.current.switching).toBe(false);
  });

  it('waits on a commit whose frame has not come when a switch after it fails', async () => {
    const first = deferred();
    const second = deferred();
    const { result, rerender } = renderSwitch(1);
    act(() => result.current.switchTo(true));
    await first(4);

    act(() => result.current.switchTo(false));
    expect(result.current.pending).toBe(false);
    await second(undefined);
    expect(result.current.switching).toBe(true);
    expect(result.current.pending).toBe(true);

    rerender({ revision: 4 });
    expect(result.current.switching).toBe(false);
  });

  // A press can land after the render that saw the commit land and before the
  // effect that ends the wait: the press is out, so its wait stays. A child's
  // effect runs in that gap.
  it('keeps the wait of a press made as the commit before it lands', async () => {
    const first = deferred();
    const second = deferred();
    let switching = false;
    // Once: without the compiler, switchTo is new each render, which reruns the effect.
    let pressed = false;
    function Presser({ revision, switchTo }: { revision: number; switchTo: (value: boolean) => void }) {
      useEffect(() => {
        if (revision !== 2 || pressed) return;
        pressed = true;
        switchTo(false);
      }, [revision, switchTo]);
      return null;
    }
    function Pane({ revision }: { revision: number }) {
      const chatSwitch = useChatSwitch('sandbox:c1', revision, commit);
      switching = chatSwitch.switching;
      return (
        <>
          <button type="button" onClick={() => chatSwitch.switchTo(true)}>
            switch
          </button>
          <Presser revision={revision} switchTo={chatSwitch.switchTo} />
        </>
      );
    }
    const view = render(
      <ChatSwitchProvider>
        <Pane revision={1} />
      </ChatSwitchProvider>,
    );
    act(() => view.getByRole('button').click());
    await first(2);

    view.rerender(
      <ChatSwitchProvider>
        <Pane revision={2} />
      </ChatSwitchProvider>,
    );
    expect(commit).toHaveBeenLastCalledWith(false);
    expect(switching).toBe(true);

    await second(3);
    view.rerender(
      <ChatSwitchProvider>
        <Pane revision={3} />
      </ChatSwitchProvider>,
    );
    expect(switching).toBe(false);
  });

  // The pane remounts on navigation, and the mutation it started keeps going.
  it('is still switching in a pane that remounts meanwhile', async () => {
    const answer = deferred();
    const seen: boolean[] = [];
    function Pane({ revision }: { revision: number }) {
      const { switching, switchTo } = useChatSwitch('sandbox:c1', revision, commit);
      seen.push(switching);
      return (
        <button type="button" onClick={() => switchTo(true)}>
          switch
        </button>
      );
    }
    const view = render(
      <ChatSwitchProvider>
        <Pane key="a" revision={1} />
      </ChatSwitchProvider>,
    );
    act(() => view.getByRole('button').click());

    view.rerender(
      <ChatSwitchProvider>
        <Pane key="b" revision={1} />
      </ChatSwitchProvider>,
    );
    expect(seen.at(-1)).toBe(true);

    await answer(2);
    expect(seen.at(-1)).toBe(true);

    view.rerender(
      <ChatSwitchProvider>
        <Pane key="b" revision={2} />
      </ChatSwitchProvider>,
    );
    expect(seen.at(-1)).toBe(false);
  });

  // A pane that mounts after the answer opens its own watch, whose snapshot
  // already holds the commit.
  it('leaves a committed switch behind with the pane that started it', async () => {
    const answer = deferred();
    const seen: boolean[] = [];
    function Pane({ revision }: { revision: number }) {
      const { switching, switchTo } = useChatSwitch('sandbox:c1', revision, commit);
      seen.push(switching);
      return (
        <button type="button" onClick={() => switchTo(true)}>
          switch
        </button>
      );
    }
    const view = render(
      <ChatSwitchProvider>
        <Pane key="a" revision={1} />
      </ChatSwitchProvider>,
    );
    act(() => view.getByRole('button').click());
    await answer(2);

    view.rerender(
      <ChatSwitchProvider>
        <Pane key="b" revision={1} />
      </ChatSwitchProvider>,
    );
    expect(seen.at(-1)).toBe(false);
  });

  describe('when its pane unmounts while the commit is out', () => {
    function Pane() {
      const { switchTo } = useChatSwitch('sandbox:c1', 1, commit);
      return (
        <button type="button" onClick={() => switchTo(true)}>
          switch
        </button>
      );
    }
    let held = false;
    function Held() {
      held = useSwitchingUntilWatched('sandbox:', undefined);
      return null;
    }
    const tree = (pane: ReactNode) => (
      <ChatSwitchProvider>
        {pane}
        <Held />
      </ChatSwitchProvider>
    );

    it('drops the switch when it answers with no pane mounted', async () => {
      const answer = deferred();
      const view = render(tree(<Pane />));
      act(() => view.getByRole('button').click());

      view.rerender(tree(null));
      expect(held).toBe(true);

      await answer(2);
      expect(held).toBe(false);
    });

    it('keeps the wait for a pane mounted again before it answers', async () => {
      const answer = deferred();
      const view = render(tree(<Pane key="a" />));
      act(() => view.getByRole('button').click());

      view.rerender(tree(null));
      view.rerender(tree(<Pane key="b" />));
      await answer(2);
      expect(held).toBe(true);
    });

    it('keeps the wait while another pane of the switch stays mounted', async () => {
      const answer = deferred();
      const view = render(tree([<Pane key="a" />, <Pane key="b" />]));
      act(() => view.getAllByRole('button')[0].click());

      view.rerender(tree(<Pane key="b" />));
      await answer(2);
      expect(held).toBe(true);
    });
  });

  // Each switch of each chat waits on its own key.
  it("leaves another switch's wait alone", () => {
    deferred();
    const { result } = renderHook(
      () => ({
        sandbox: useChatSwitch('sandbox:c1', 1, commit),
        network: useChatSwitch('network:c1', 1, commit),
        other: useChatSwitch('sandbox:c2', 1, commit),
      }),
      { wrapper },
    );
    act(() => {
      result.current.sandbox.switchTo(true);
    });
    expect(result.current.sandbox.switching).toBe(true);
    expect(result.current.network.switching).toBe(false);
    expect(result.current.other.switching).toBe(false);
  });
});

describe('useSwitchingUntilWatched', () => {
  // A change whose answer is held until the test lets it go.
  function heldAnswer() {
    let resolve!: (revision: number | undefined) => void;
    const mutation = () =>
      new Promise<number | undefined>((r) => {
        resolve = r;
      });
    return { mutation, answer: (revision: number | undefined) => act(async () => resolve(revision)) };
  }

  const renderWait = (initialWatched: number | undefined) =>
    renderHook(
      ({ watched, mounted }) => ({
        change: mounted ? useWatchedSwitch('default:c1') : null,
        held: useSwitchingUntilWatched('default:', watched),
        other: useSwitchingUntilWatched('model:', watched),
      }),
      { wrapper, initialProps: { watched: initialWatched, mounted: true } },
    );

  // The mutation answers before the waiter's watch delivers the change: a send
  // then would name the old default.
  it('holds from the press until the watch shows the revision the change committed', async () => {
    const { mutation, answer } = heldAnswer();
    const { result, rerender } = renderWait(4);
    expect(result.current.held).toBe(false);

    act(() => result.current.change?.run(mutation));
    expect(result.current.change?.pending).toBe(true);
    expect(result.current.held).toBe(true);
    expect(result.current.other).toBe(false);

    await answer(5);
    expect(result.current.change?.pending).toBe(false);
    expect(result.current.held).toBe(true);

    rerender({ watched: 5, mounted: true });
    expect(result.current.held).toBe(false);
    // Settled: the watch going back, as a reconnect's replay can, holds nothing.
    rerender({ watched: 4, mounted: true });
    expect(result.current.held).toBe(false);
  });

  it('ends at a later revision too, and once the control that started it is gone', async () => {
    const { mutation, answer } = heldAnswer();
    const { result, rerender } = renderWait(undefined);
    act(() => result.current.change?.run(mutation));
    rerender({ watched: undefined, mounted: false });
    await answer(5);
    expect(result.current.held).toBe(true);
    rerender({ watched: 9, mounted: false });
    expect(result.current.held).toBe(false);
  });

  // Two composers, as the dashboard's chat and chat mode's, settle it once.
  it('ends for every waiter whose watch shows it', async () => {
    const { result, rerender } = renderHook(
      ({ watched }) => ({
        change: useWatchedSwitch('default:c1'),
        first: useSwitchingUntilWatched('default:', watched),
        second: useSwitchingUntilWatched('default:', watched),
      }),
      { wrapper, initialProps: { watched: 4 } },
    );
    await act(async () => result.current.change.run(() => Promise.resolve(5)));
    expect(result.current).toMatchObject({ first: true, second: true });
    rerender({ watched: 5 });
    expect(result.current).toMatchObject({ first: false, second: false });
  });

  // A change that fails sends nothing to wait for.
  it('ends when the change fails or is refused', async () => {
    const { result } = renderWait(4);
    await act(async () => result.current.change?.run(() => Promise.reject(new Error('unreachable'))));
    expect(result.current.held).toBe(false);
    await act(async () => result.current.change?.run(() => Promise.resolve(undefined)));
    expect(result.current.held).toBe(false);
  });

  // A change that fails after one that committed leaves the first to be watched.
  it('keeps waiting for an earlier change when a later one fails', async () => {
    const { result, rerender } = renderWait(4);
    await act(async () => result.current.change?.run(() => Promise.resolve(5)));
    await act(async () => result.current.change?.run(() => Promise.resolve(undefined)));
    expect(result.current.held).toBe(true);
    rerender({ watched: 5, mounted: true });
    expect(result.current.held).toBe(false);
  });

  it('refuses to work outside its provider', () => {
    // React reports the throw on the console as well.
    const quiet = vi.spyOn(console, 'error').mockImplementation(() => {});
    expect(() => renderHook(() => useSwitchingUntilWatched('default:', 0))).toThrow(/ChatSwitchProvider/);
    expect(() => renderHook(() => useWatchedSwitch('default:'))).toThrow(/ChatSwitchProvider/);
    quiet.mockRestore();
  });
});
