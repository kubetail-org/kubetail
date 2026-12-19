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

import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';

const { useFoldedSubscriptionMock, useMutationMock, mutations } = vi.hoisted(() => ({
  useFoldedSubscriptionMock: vi.fn(),
  useMutationMock: vi.fn(),
  mutations: {} as Record<string, Mock<(variables: unknown) => Promise<unknown>>>,
}));
vi.mock('urql', () => ({ useMutation: useMutationMock }));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
// Each document is its name, so the mock can tell the mutations apart.
vi.mock('@/gql', () => ({ graphql: (source: string) => /(?:subscription|mutation) (\w+)/.exec(source)![1] }));

const { useSandboxExecutables } = await import('./sandbox-executables');

const exe = (name: string) => ({
  name,
  invocation: `${name} --version`,
  registered: false,
  probed: true,
  resolved: `/opt/homebrew/bin/${name}`,
  shim: false,
  target: '',
  ok: true,
  version: 'v1',
  error: '',
  refusal: null,
});
const listed = [exe('kubectl'), exe('helm')];

// The watch's last frame, folded through the reducer the hook handed over, its phase and its generation.
let report: unknown;
let phase: string;
let generation: number;
let lastReducer: ((prev: unknown, frames: unknown[]) => unknown) | undefined;
function pushFrame(probing: boolean, probes: number, executables = listed) {
  report = lastReducer!(report, [{ sandboxExecutablesStateWatch: { probing, probes, executables } }]);
}

beforeEach(() => {
  vi.clearAllMocks();
  report = undefined;
  phase = 'live';
  generation = 1;
  useFoldedSubscriptionMock.mockImplementation((_args, reduce) => {
    lastReducer = reduce;
    return { data: report, connected: true, phase, generation };
  });
  ['SandboxExecutablesProbe', 'SandboxExecutableRegister', 'SandboxExecutableRemove'].forEach((doc) => {
    mutations[doc] = vi.fn(async () => ({ data: {} }));
  });
  useMutationMock.mockImplementation((doc: string) => [{}, mutations[doc]]);
});

/** A mutation that answers when the test says. */
function held(doc: string): (value: unknown) => void {
  let answer!: (value: unknown) => void;
  mutations[doc].mockImplementation(
    () =>
      new Promise((resolve) => {
        answer = resolve;
      }),
  );
  return (value) => answer(value);
}

/** A mutation whose calls each answer when the test says, in call order. */
function heldEach(doc: string): ((value: unknown) => void)[] {
  const answers: ((value: unknown) => void)[] = [];
  mutations[doc].mockImplementation(
    () =>
      new Promise((resolve) => {
        answers.push(resolve);
      }),
  );
  return answers;
}

describe('useSandboxExecutables', () => {
  it('reads the report off the watch, undefined until it answers', () => {
    const { result, rerender } = renderHook(() => useSandboxExecutables());
    expect(result.current.report).toBeUndefined();
    expect(result.current.probing).toBe(false);

    pushFrame(false, 0);
    rerender();
    expect(result.current.report).toEqual(listed);
    expect(result.current.live).toBe(true);

    phase = 'reconnecting';
    rerender();
    expect(result.current.report).toEqual(listed);
    expect(result.current.live).toBe(false);
  });

  it('probes: held down from the press until the watch counts the probe, whether the mutation has answered or not', async () => {
    const answer = held('SandboxExecutablesProbe');
    const { result, rerender } = renderHook(() => useSandboxExecutables());
    pushFrame(false, 3);
    rerender();

    act(() => {
      void result.current.probe();
    });
    expect(result.current.probing).toBe(true);

    await act(async () => answer({ data: { sandboxExecutablesProbe: listed } }));
    expect(result.current.probing).toBe(true);

    pushFrame(true, 4);
    rerender();
    expect(result.current.probing).toBe(true);

    pushFrame(false, 4);
    rerender();
    expect(result.current.probing).toBe(false);
  });

  it('is released by a probe whose start and end arrived as one frame, once the mutation has answered', async () => {
    const answer = held('SandboxExecutablesProbe');
    const { result, rerender } = renderHook(() => useSandboxExecutables());
    pushFrame(false, 0);
    rerender();
    act(() => {
      void result.current.probe();
    });
    expect(result.current.probing).toBe(true);

    pushFrame(false, 1);
    rerender();
    expect(result.current.probing).toBe(true);

    await act(async () => answer({ data: { sandboxExecutablesProbe: listed } }));
    expect(result.current.probing).toBe(false);
  });

  it("asks for a probe without a live report, as an import's does, but holds nothing", async () => {
    mutations.SandboxExecutablesProbe.mockResolvedValueOnce({
      error: { graphQLErrors: [{ message: 'This machine has no sandbox.' }] },
    });
    const { result, rerender } = renderHook(() => useSandboxExecutables());
    await act(async () => result.current.probe());
    expect(mutations.SandboxExecutablesProbe).toHaveBeenCalledTimes(1);
    expect(result.current.probing).toBe(false);
    expect(result.current.probeError).toBe('This machine has no sandbox.');

    pushFrame(false, 5);
    phase = 'reconnecting';
    rerender();
    const answer = held('SandboxExecutablesProbe');
    act(() => {
      void result.current.probe();
    });
    expect(mutations.SandboxExecutablesProbe).toHaveBeenCalledTimes(2);
    expect(result.current.probing).toBe(false);
    await act(async () => answer({ data: { sandboxExecutablesProbe: listed } }));
    expect(result.current.probing).toBe(false);
    expect(result.current.probeError).toBeNull();

    // The report's own `probing` drives the indicator.
    phase = 'live';
    pushFrame(true, 6);
    rerender();
    expect(result.current.probing).toBe(true);
  });

  it('holds a press through a reconnect to the same Local-Server until its first fresh report', async () => {
    const answer = held('SandboxExecutablesProbe');
    const { result, rerender } = renderHook(() => useSandboxExecutables());
    pushFrame(false, 5);
    rerender();
    act(() => {
      void result.current.probe();
    });
    await act(async () => answer({ data: { sandboxExecutablesProbe: listed } }));

    phase = 'reconnecting';
    rerender();
    expect(result.current.probing).toBe(true);
    // Open, but no fresh report yet: the held one still says the probe is not running.
    generation = 2;
    rerender();
    expect(result.current.probing).toBe(true);

    phase = 'live';
    pushFrame(true, 6);
    rerender();
    expect(result.current.probing).toBe(true);

    pushFrame(false, 6);
    rerender();
    expect(result.current.probing).toBe(false);

    // Released, a later reconnect does not hold the button again.
    phase = 'reconnecting';
    rerender();
    expect(result.current.probing).toBe(false);
  });

  it('lets go of a press when Local-Server restarts, though the new count is below the one seen at the press', async () => {
    const answer = held('SandboxExecutablesProbe');
    const { result, rerender } = renderHook(() => useSandboxExecutables());
    pushFrame(false, 5);
    rerender();
    act(() => {
      void result.current.probe();
    });
    await act(async () => answer({ data: { sandboxExecutablesProbe: listed } }));
    expect(result.current.probing).toBe(true);

    phase = 'reconnecting';
    rerender();
    generation = 2;
    rerender();
    expect(result.current.probing).toBe(true);

    // The new process has run one probe of its own and finished it.
    phase = 'live';
    report = undefined;
    pushFrame(false, 1);
    rerender();
    expect(result.current.probing).toBe(false);

    // A probe the new process runs still shows.
    pushFrame(true, 1);
    rerender();
    expect(result.current.probing).toBe(true);
  });

  it('takes the generation at the answer, not at the press', async () => {
    const answer = held('SandboxExecutablesProbe');
    const { result, rerender } = renderHook(() => useSandboxExecutables());
    pushFrame(false, 5);
    rerender();
    act(() => {
      void result.current.probe();
    });

    // A reconnect while the mutation is in flight: its fresh report predates the start.
    phase = 'reconnecting';
    rerender();
    generation = 2;
    phase = 'live';
    pushFrame(false, 5);
    rerender();
    await act(async () => answer({ data: { sandboxExecutablesProbe: listed } }));
    expect(result.current.probing).toBe(true);

    pushFrame(true, 6);
    rerender();
    expect(result.current.probing).toBe(true);
    pushFrame(false, 6);
    rerender();
    expect(result.current.probing).toBe(false);
  });

  it("shows only the newer press's outcome when an older press's answer arrives late", async () => {
    const refused = { error: { graphQLErrors: [{ message: 'This machine has no sandbox.' }] } };
    const answers = heldEach('SandboxExecutablesProbe');
    const { result, rerender } = renderHook(() => useSandboxExecutables());
    pushFrame(false, 5);
    rerender();
    act(() => {
      void result.current.probe();
    });
    act(() => {
      void result.current.probe();
    });

    // The newer press is taken; the older one's late refusal neither releases it nor shows.
    await act(async () => answers[1]({ data: { sandboxExecutablesProbe: listed } }));
    await act(async () => answers[0](refused));
    expect(result.current.probing).toBe(true);
    expect(result.current.probeError).toBeNull();

    pushFrame(false, 6);
    rerender();
    expect(result.current.probing).toBe(false);

    // The newer press is refused; the older one's late success neither clears the message nor holds the button.
    act(() => {
      void result.current.probe();
    });
    act(() => {
      void result.current.probe();
    });
    await act(async () => answers[3](refused));
    await act(async () => answers[2]({ data: { sandboxExecutablesProbe: listed } }));
    expect(result.current.probeError).toBe('This machine has no sandbox.');
    expect(result.current.probing).toBe(false);
  });

  it("keeps a refused probe's message", async () => {
    mutations.SandboxExecutablesProbe.mockResolvedValue({
      error: { graphQLErrors: [{ message: 'This machine has no sandbox.' }] },
    });
    const { result, rerender } = renderHook(() => useSandboxExecutables());
    pushFrame(false, 0);
    rerender();
    await act(async () => result.current.probe());
    expect(result.current.probeError).toBe('This machine has no sandbox.');
    expect(result.current.probing).toBe(false);
  });

  it('registers an executable, its invocation null when none was typed, and says whether it was taken', async () => {
    const { result } = renderHook(() => useSandboxExecutables());
    let taken = false;
    await act(async () => {
      taken = await result.current.register('k9s', '');
    });
    expect(mutations.SandboxExecutableRegister).toHaveBeenCalledWith(
      { name: 'k9s', invocation: null },
      SHOWS_OWN_ERROR,
    );
    expect(taken).toBe(true);

    mutations.SandboxExecutableRegister.mockResolvedValue({
      error: { graphQLErrors: [{ message: 'Kubetail probes kubectl already.' }] },
    });
    await act(async () => {
      taken = await result.current.register('kubectl', 'kubectl version');
    });
    expect(mutations.SandboxExecutableRegister).toHaveBeenLastCalledWith(
      { name: 'kubectl', invocation: 'kubectl version' },
      SHOWS_OWN_ERROR,
    );
    expect(taken).toBe(false);
    expect(result.current.registerError).toBe('Kubetail probes kubectl already.');
  });

  it('counts a register that took though its answer could not be read as taken, and keeps its message', async () => {
    const message =
      'The executable was registered, but Kubetail could not read the settings back. Reopen Settings to see them.';
    mutations.SandboxExecutableRegister.mockResolvedValue({
      error: { graphQLErrors: [{ message, extensions: { code: 'KUBETAIL_SAVED_UNREAD' } }] },
    });
    const { result } = renderHook(() => useSandboxExecutables());
    let taken = false;
    await act(async () => {
      taken = await result.current.register('k9s', '');
    });
    expect(taken).toBe(true);
    expect(result.current.registerError).toBe(message);
  });

  it('removes an executable, in flight until it answers', async () => {
    const answer = held('SandboxExecutableRemove');
    const { result } = renderHook(() => useSandboxExecutables());

    act(() => {
      void result.current.remove('k9s');
    });
    expect(mutations.SandboxExecutableRemove).toHaveBeenCalledWith({ name: 'k9s' }, SHOWS_OWN_ERROR);
    expect(result.current.changing).toBe(true);

    await act(async () => answer({ error: { graphQLErrors: [{ message: 'That executable is not registered.' }] } }));
    expect(result.current.changing).toBe(false);
    expect(result.current.removeError).toBe('That executable is not registered.');
  });
});
