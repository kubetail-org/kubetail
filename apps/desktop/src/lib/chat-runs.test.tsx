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
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ChatRun } from './chat-runs';
import type { ChatMessage, ChatToolCall } from './chats';

// The watch's seam is chats.test.tsx's: capture the reducer and fold frames through it.
// Each mutation is told apart by its operation's name.
const { useFoldedSubscriptionMock, mutations } = vi.hoisted(() => ({
  useFoldedSubscriptionMock: vi.fn(),
  mutations: {} as Record<string, ReturnType<typeof vi.fn>>,
}));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
vi.mock('@/gql', () => ({ graphql: (source: string) => /(?:mutation|subscription) (\w+)/.exec(source)![1] }));
vi.mock('urql', () => ({
  useMutation: (name: string) => {
    mutations[name] ??= vi.fn();
    return [{}, mutations[name]];
  },
}));

const { phaseOf } = await import('@/lib/graphql/use-folded-subscription');
const { runningWorkOf, useBackgroundTaskStop, useChatRunCancel, useChatRunSettings, useChatRuns } =
  await import('./chat-runs');

const SANDBOX = {
  enabled: true,
  capabilities: { fullNetwork: false, aws: null, github: null, gcp: null, azure: null },
};

function run(id: string, over: Partial<ChatRun> = {}): ChatRun {
  return {
    id,
    parentRunID: null,
    parentToolCallID: null,
    status: 'Running',
    active: true,
    permissionMode: 'Manual',
    revision: 0,
    sandbox: SANDBOX,
    createdAt: '2026-12-27T10:00:00Z',
    ...over,
  };
}

const NO_ACTION = {
  command: null,
  read: null,
  write: null,
  edit: null,
  search: null,
  fetch: null,
  memory: null,
  delegate: null,
  kubeQuery: null,
  logsView: null,
  logsRead: null,
  logsWatch: null,
};

function call(id: string, runID: string, over: Partial<ChatToolCall> = {}): ChatToolCall {
  return {
    id,
    runID,
    name: 'Bash',
    actionKind: 'Command',
    status: 'Succeeded',
    runsOn: 'LocalServer',
    action: null,
    agentCallID: null,
    approval: null,
    sandbox: null,
    output: '',
    background: null,
    sandboxActions: [],
    ...over,
  };
}

const command = (text: string, description = '') =>
  ({
    ...NO_ACTION,
    description,
    command: { text, cwd: '', background: false, fullNetworkRequested: false, workdirNamed: false, env: [] },
  }) as ChatToolCall['action'];
const described = (description: string) => ({ ...NO_ACTION, description }) as ChatToolCall['action'];
const running = { status: 'Running' } as ChatToolCall['background'];

const message = (seq: number, toolCalls: ChatToolCall[]) =>
  ({ id: `m${seq}`, seq, toolCalls }) as unknown as ChatMessage;

describe('runningWorkOf', () => {
  it('has no card while nothing runs', () => {
    const done = run('r1', { status: 'Succeeded', active: false });
    expect(runningWorkOf([done], [message(1, [call('c1', 'r1')])])).toEqual([]);
  });

  it("draws the turn while it is queued, running or waiting, with its running call's command", () => {
    for (const status of ['Queued', 'Running', 'WaitingApproval'] as const) {
      const turn = run('r1', { status });
      const calls = [
        call('c1', 'r1', { action: command('kubectl get pods') }),
        call('c2', 'r1', { status: 'Running', action: command('kubectl rollout status deploy/web', 'Wait') }),
      ];
      const [card] = runningWorkOf([turn], [message(1, calls)]);
      expect(card).toMatchObject({
        kind: 'turn',
        title: null,
        line: 'kubectl rollout status deploy/web',
        run: turn,
      });
    }
  });

  it("names the turn's running call by its description when it runs no command, and draws no line when none runs", () => {
    const turn = run('r1');
    expect(
      runningWorkOf(
        [turn],
        [message(1, [call('c1', 'r1', { status: 'Running', action: described('Read the docs') })])],
      )[0].line,
    ).toBe('Read the docs');
    expect(runningWorkOf([turn], [])[0].line).toBeNull();
  });

  it("draws a subagent under its Agent call's description, stopped as a run", () => {
    const turn = run('r1', { status: 'Succeeded', active: true });
    const sub = run('r2', { parentRunID: 'r1', parentToolCallID: 'agent-1', status: 'WaitingApproval' });
    const agentCall = call('agent-1', 'r1', {
      name: 'Agent',
      actionKind: 'Delegate',
      action: described('Watch the rollout'),
      background: running,
    });
    const [card] = runningWorkOf([turn, sub], [message(1, [agentCall])]);
    expect(card).toMatchObject({
      kind: 'agent',
      title: 'Watch the rollout',
      line: null,
      run: sub,
      waiting: true,
    });
  });

  it('has no title of its own for a subagent whose Agent call has no description or is not held', () => {
    const sub = run('r2', { parentRunID: 'r1', parentToolCallID: 'agent-1' });
    expect(runningWorkOf([sub], [])[0].title).toBeNull();
  });

  it("draws a background command under its run, stopped as a task, and a log watch with no run's controls", () => {
    const turn = run('r1', { status: 'Succeeded' });
    const calls = [
      call('c1', 'r1', { action: command('make serve'), background: running }),
      call('c2', 'r1', { action: command('tail -f x', 'Follow the log'), background: running }),
      call('w1', 'r1', { name: 'LogsWatch', actionKind: 'LogsWatch', action: described(''), background: running }),
      call('w2', 'r1', {
        name: 'LogsWatch',
        actionKind: 'LogsWatch',
        action: described('Wait for the crash'),
        background: running,
      }),
      call('c3', 'r1', {
        action: command('make test'),
        background: { status: 'Exited' } as ChatToolCall['background'],
      }),
    ];
    const work = runningWorkOf([turn], [message(1, calls)]);
    expect(work).toEqual([
      expect.objectContaining({
        kind: 'command',
        title: 'make serve',
        line: 'Runs outside the sandbox',
        run: turn,
        toolCallID: 'c1',
      }),
      expect.objectContaining({ kind: 'command', title: 'Follow the log', run: turn, toolCallID: 'c2' }),
      expect.objectContaining({ kind: 'watch', title: null, line: null, toolCallID: 'w1' }),
      expect.objectContaining({ kind: 'watch', title: 'Wait for the crash' }),
    ]);
    expect(work.filter((w) => 'run' in w)).toHaveLength(2);
  });

  // The turn's line is what it is doing now; a task it left running is a card of its own.
  it("never takes a background task's call as the turn's line", () => {
    const turn = run('r1');
    const calls = [call('c1', 'r1', { status: 'Running', action: command('make serve'), background: running })];
    const work = runningWorkOf([turn], [message(1, calls)]);
    expect(work.map((w) => [w.kind, w.line])).toEqual([
      ['turn', null],
      ['command', 'Runs outside the sandbox'],
    ]);
  });

  it('orders the cards as the transcript does, newest last', () => {
    const old = run('r1', { status: 'Succeeded', createdAt: '2026-12-27T09:00:00Z' });
    const turn = run('r3', { createdAt: '2026-12-27T10:00:00Z' });
    const sub = run('r4', { parentRunID: 'r3', parentToolCallID: 'agent-1', createdAt: '2026-12-27T10:01:00Z' });
    const messages = [
      message(1, [call('c1', 'r1', { action: command('make serve'), background: running })]),
      message(3, [
        call('c2', 'r3', { action: command('ls') }),
        call('agent-1', 'r3', {
          name: 'Agent',
          actionKind: 'Delegate',
          action: described('Watch'),
          background: running,
        }),
        call('c3', 'r3', { action: command('make watch'), background: running }),
      ]),
    ];
    expect(runningWorkOf([old, turn, sub], messages).map((w) => w.key)).toEqual([
      'task:c1',
      'run:r3',
      'run:r4',
      'task:c3',
    ]);
  });

  it('draws a run the transcript holds no call of yet after every other card', () => {
    const turn = run('r2');
    const messages = [message(1, [call('c1', 'r1', { action: command('make serve'), background: running })])];
    expect(runningWorkOf([turn], messages).map((w) => w.key)).toEqual(['task:c1', 'run:r2']);
  });

  // A command keeps the sandbox it started in whatever its run is set to after, so its card says its own.
  it("says where a background command runs from its own call, not its run's settings", () => {
    const turn = run('r1', { sandbox: { ...SANDBOX, enabled: false } });
    const calls = [
      call('c1', 'r1', { action: command('a'), background: running, sandbox: { fullNetwork: null } }),
      call('c2', 'r1', { action: command('b'), background: running, sandbox: { fullNetwork: 'Setting' } }),
      call('c3', 'r1', { action: command('c'), background: running, sandbox: null }),
    ];
    expect(runningWorkOf([turn], [message(1, calls)]).flatMap((w) => (w.kind === 'command' ? [w.line] : []))).toEqual([
      'Runs in the sandbox',
      'Runs in the sandbox, with full network access',
      'Runs outside the sandbox',
    ]);
  });

  it('has no title of its own for a background command with no description and no text', () => {
    const calls = [call('c1', 'r1', { action: command(''), background: running })];
    expect(runningWorkOf([], [message(1, calls)])[0].title).toBeNull();
  });

  it("gives a background command no run's controls while its run is not known", () => {
    const calls = [call('c1', 'r9', { action: command('make serve'), background: running })];
    expect(runningWorkOf([], [message(1, calls)])[0]).toMatchObject({ kind: 'command', run: null });
  });

  // A finished run stays active while a task it started runs; that task's card, not a run's, stands for it.
  it('draws no card for a finished run', () => {
    const sub = run('r2', { parentRunID: 'r1', parentToolCallID: 'agent-1', status: 'Cancelled', active: true });
    expect(runningWorkOf([sub], [])).toEqual([]);
  });

  it("points a waiting run's chip at its first waiting request, not a task's", () => {
    const turn = run('r1', { status: 'WaitingApproval' });
    const ask = (id: string) => ({ id, status: 'Pending', duration: null }) as ChatToolCall['approval'];
    const calls = [
      call('c1', 'r1', {
        action: command('make serve'),
        background: running,
        status: 'AwaitingApproval',
        approval: ask('a1'),
      }),
      call('c2', 'r1', { status: 'AwaitingApproval', approval: ask('a3') }),
      call('c3', 'r1', { status: 'AwaitingApproval', approval: ask('a2') }),
    ];
    const [card] = runningWorkOf([turn], [message(1, calls)]);
    expect(card.waiting).toBe(true);
    expect(card.waitingRequest?.approval.id).toBe('a2');
  });

  it('marks a running run with no chip, and a waiting one whose request is not held yet with nowhere to point', () => {
    expect(runningWorkOf([run('r1')], [])[0]).toMatchObject({ waiting: false, waitingRequest: null });
    expect(runningWorkOf([run('r1', { status: 'WaitingApproval' })], [])[0]).toMatchObject({
      waiting: true,
      waitingRequest: null,
    });
  });

  it('marks a background command waiting on one of its requests', () => {
    const turn = run('r1', { status: 'Succeeded' });
    const pending = {
      approval: { id: 'a1', status: 'Pending', duration: null },
    } as unknown as ChatToolCall['sandboxActions'][number];
    const calls = [
      call('c1', 'r1', {
        status: 'Running',
        action: command('make deploy'),
        background: running,
        sandboxActions: [pending],
      }),
    ];
    const [card] = runningWorkOf([turn], [message(1, calls)]);
    expect(card).toMatchObject({ kind: 'command', waiting: true });
    expect(card.waitingRequest?.approval.id).toBe('a1');
  });
});

describe('useChatRuns', () => {
  let acc: unknown;
  let reducer: (prev: unknown, frames: unknown[]) => unknown;
  const push = (...frames: { type: string; run: ChatRun | null }[]) => {
    acc = reducer(
      acc,
      frames.map((f) => ({ chatRunCollectionWatch: { id: f.run?.id, ...f } })),
    );
  };

  beforeEach(() => {
    acc = undefined;
    useFoldedSubscriptionMock.mockImplementation((_args, reduce) => {
      reducer = reduce;
      return { data: acc, connected: true, phase: phaseOf(reduce, acc, { connected: true }) };
    });
  });

  it('watches the chat it was given, on a connection of its own', () => {
    renderHook(() => useChatRuns('chat-1'));
    const [args, , options] = useFoldedSubscriptionMock.mock.calls[0];
    expect(args.variables).toEqual({ chatID: 'chat-1' });
    expect(options).toEqual({ unshared: true });
  });

  it('lists the runs oldest first once the Bookmark closes the snapshot', () => {
    const { result, rerender } = renderHook(() => useChatRuns('chat-1'));
    push(
      { type: 'Added', run: run('b', { createdAt: '2026-12-27T10:00:00Z' }) },
      { type: 'Added', run: run('a', { createdAt: '2026-12-27T11:00:00Z' }) },
      { type: 'Added', run: run('c', { createdAt: '2026-12-27T10:00:00.000Z' }) },
    );
    rerender();
    expect(result.current.runs).toEqual([]);
    expect(result.current.phase).toBe('connecting');

    push({ type: 'Bookmark', run: null });
    rerender();
    expect(result.current.runs.map((r) => r.id)).toEqual(['b', 'c', 'a']);
    expect(result.current.phase).toBe('live');

    push({ type: 'Deleted', run: run('b') });
    rerender();
    expect(result.current.runs.map((r) => r.id)).toEqual(['c', 'a']);
  });
});

describe('useChatRunSettings', () => {
  const OUTSIDE = { ...SANDBOX, enabled: false };
  const sandboxAnswer = (revision: number) => ({
    data: { chatRunSandboxSet: { id: 'r1', revision, sandbox: OUTSIDE } },
  });
  const modeAnswer = (revision: number) => ({
    data: { chatRunPermissionModeSet: { id: 'r1', revision, permissionMode: 'ReadOnly' } },
  });

  function settings(runs: ChatRun[]) {
    return renderHook(({ rs }) => useChatRunSettings(rs), { initialProps: { rs: runs } });
  }

  it('sets the run alone, and holds from the press until the watch shows the revision it committed', async () => {
    mutations.ChatRunSandboxSet = vi.fn().mockResolvedValue(sandboxAnswer(1));
    const before = [run('r1'), run('r2')];
    const { result, rerender } = settings(before);

    await act(async () => result.current.sandboxOf(before[0]).set({ enabled: false }));
    expect(mutations.ChatRunSandboxSet).toHaveBeenCalledWith(
      { runID: 'r1', patch: { enabled: false } },
      expect.anything(),
    );
    expect(result.current.sandboxOf(before[0]).setting).toBe(true);
    expect(result.current.sandboxOf(before[1]).setting).toBe(false);
    expect(result.current.modeOf(before[0]).setting).toBe(false);

    // A frame read before the commit, its status changed, is no delivery of the set.
    rerender({ rs: [run('r1', { status: 'WaitingApproval' }), before[1]] });
    expect(result.current.sandboxOf(before[0]).setting).toBe(true);

    rerender({ rs: [run('r1', { sandbox: OUTSIDE, revision: 1 }), before[1]] });
    expect(result.current.sandboxOf(before[0])).toMatchObject({ setting: false, error: null });
  });

  // Another window sets it back before this window's watch shows the set: the watch may
  // never send the value in between, but the later revision holds it.
  it('stops holding at a later revision whatever the run shows', async () => {
    mutations.ChatRunSandboxSet = vi.fn().mockResolvedValue(sandboxAnswer(1));
    const { result, rerender } = settings([run('r1')]);
    await act(async () => result.current.sandboxOf(run('r1')).set({ enabled: false }));
    rerender({ rs: [run('r1', { revision: 2 })] });
    expect(result.current.sandboxOf(run('r1')).setting).toBe(false);
  });

  // Another window's earlier set reaches the watch while this one is out: it changes the
  // record, but it is not this set.
  it('keeps holding through an earlier revision that changed the run', async () => {
    let answer!: (result: unknown) => void;
    mutations.ChatRunSandboxSet = vi.fn().mockReturnValue(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    const { result, rerender } = settings([run('r1')]);
    act(() => result.current.sandboxOf(run('r1')).set({ enabled: false }));
    const awsOn = { ...SANDBOX, capabilities: { ...SANDBOX.capabilities, aws: true } };
    rerender({ rs: [run('r1', { sandbox: awsOn, revision: 1 })] });
    await act(async () => answer(sandboxAnswer(2)));
    expect(result.current.sandboxOf(run('r1')).setting).toBe(true);

    rerender({ rs: [run('r1', { sandbox: { ...awsOn, enabled: false }, revision: 2 })] });
    expect(result.current.sandboxOf(run('r1')).setting).toBe(false);
  });

  it('stops holding at the answer when the watch already showed the revision', async () => {
    let answer!: (result: unknown) => void;
    mutations.ChatRunPermissionModeSet = vi.fn().mockReturnValue(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    const { result, rerender } = settings([run('r1')]);
    act(() => result.current.modeOf(run('r1')).set('ReadOnly'));
    rerender({ rs: [run('r1', { permissionMode: 'ReadOnly', revision: 1 })] });
    expect(result.current.modeOf(run('r1')).setting).toBe(true);

    await act(async () => answer(modeAnswer(1)));
    expect(result.current.modeOf(run('r1')).setting).toBe(false);
  });

  it('releases each set on its own revision', async () => {
    mutations.ChatRunSandboxSet = vi.fn().mockResolvedValue(sandboxAnswer(1));
    mutations.ChatRunPermissionModeSet = vi.fn().mockResolvedValue(modeAnswer(2));
    const { result, rerender } = settings([run('r1')]);
    await act(async () => result.current.sandboxOf(run('r1')).set({ enabled: false }));
    await act(async () => result.current.modeOf(run('r1')).set('ReadOnly'));

    rerender({ rs: [run('r1', { sandbox: OUTSIDE, revision: 1 })] });
    expect(result.current.sandboxOf(run('r1')).setting).toBe(false);
    expect(result.current.modeOf(run('r1')).setting).toBe(true);

    rerender({ rs: [run('r1', { sandbox: OUTSIDE, permissionMode: 'ReadOnly', revision: 2 })] });
    expect(result.current.modeOf(run('r1')).setting).toBe(false);
  });

  it('stops holding for a run the watch no longer has', async () => {
    mutations.ChatRunPermissionModeSet = vi.fn().mockResolvedValue(modeAnswer(1));
    const { result, rerender } = settings([run('r1')]);
    await act(async () => result.current.modeOf(run('r1')).set('ReadOnly'));
    expect(mutations.ChatRunPermissionModeSet).toHaveBeenCalledWith(
      { runID: 'r1', mode: 'ReadOnly' },
      expect.anything(),
    );
    expect(result.current.modeOf(run('r1')).setting).toBe(true);
    rerender({ rs: [] });
    expect(result.current.modeOf(run('r1')).setting).toBe(false);
  });

  // The set may have committed and nothing can say so now: the card says it is unconfirmed,
  // and the watch shows the run as it is.
  it('hands the control back saying a lost answer leaves the change unconfirmed', async () => {
    mutations.ChatRunSandboxSet = vi
      .fn()
      .mockResolvedValue({ error: { networkError: new Error('gone'), graphQLErrors: [] } });
    const { result } = settings([run('r1')]);
    await act(async () => result.current.sandboxOf(run('r1')).set({ enabled: false }));
    expect(result.current.sandboxOf(run('r1'))).toMatchObject({
      setting: false,
      error:
        'Local-Server could not be reached, so this change may or may not apply. The card shows what it last reported.',
    });
  });

  it('hands the control back when the answer carries no run', async () => {
    mutations.ChatRunPermissionModeSet = vi.fn().mockResolvedValue({ data: null });
    const { result } = settings([run('r1')]);
    await act(async () => result.current.modeOf(run('r1')).set('ReadOnly'));
    expect(result.current.modeOf(run('r1'))).toMatchObject({ setting: false, error: null });
  });

  it('hands the control back with the refusal, which the next set clears', async () => {
    mutations.ChatRunSandboxSet = vi.fn().mockResolvedValue({
      error: { graphQLErrors: [{ message: 'nope', extensions: { code: 'KUBETAIL_VALIDATION_ERROR' } }] },
    });
    const { result } = settings([run('r1')]);
    await act(async () => result.current.sandboxOf(run('r1')).set({ capabilities: { aws: true } }));
    expect(result.current.sandboxOf(run('r1'))).toMatchObject({ setting: false, error: 'nope' });

    mutations.ChatRunSandboxSet = vi.fn().mockReturnValue(new Promise(() => {}));
    act(() => result.current.sandboxOf(run('r1')).set({ enabled: false }));
    expect(result.current.sandboxOf(run('r1'))).toMatchObject({ setting: true, error: null });
  });

  it.each(['KUBETAIL_CONFLICT', 'KUBETAIL_RECORD_NOT_FOUND', 'KUBETAIL_SAVED_UNREAD'])(
    'says nothing of a set answered %s: the run stopped being active or is gone, or the write took',
    async (code) => {
      mutations.ChatRunSandboxSet = vi
        .fn()
        .mockResolvedValue({ error: { graphQLErrors: [{ message: 'x', extensions: { code } }] } });
      const { result } = settings([run('r1')]);
      await act(async () => result.current.sandboxOf(run('r1')).set({ enabled: false }));
      expect(result.current.sandboxOf(run('r1'))).toMatchObject({ setting: false, error: null });
    },
  );
});

describe('stops', () => {
  it('cancels a run, and hands Stop back only on an error', async () => {
    mutations.ChatRunCancel = vi.fn().mockResolvedValue({ data: { chatRunCancel: false } });
    const { result } = renderHook(() => useChatRunCancel('r1'));
    await act(async () => result.current.stop());
    expect(mutations.ChatRunCancel).toHaveBeenCalledWith({ runID: 'r1' });
    expect(result.current.stopping).toBe(true);

    mutations.ChatRunCancel = vi.fn().mockResolvedValue({ error: { graphQLErrors: [] } });
    const again = renderHook(() => useChatRunCancel('r1'));
    await act(async () => again.result.current.stop());
    expect(again.result.current.stopping).toBe(false);
  });

  it("stops a call's background task", async () => {
    mutations.BackgroundTaskStop = vi.fn().mockResolvedValue({ data: { backgroundTaskStop: true } });
    const { result } = renderHook(() => useBackgroundTaskStop('c1'));
    await act(async () => result.current.stop());
    expect(mutations.BackgroundTaskStop).toHaveBeenCalledWith({ id: 'c1' });
    expect(result.current.stopping).toBe(true);
  });
});
