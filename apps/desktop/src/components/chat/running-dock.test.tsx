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

import { act, fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useSyncExternalStore } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ChatRun } from '@/lib/chat-runs';
import type { ChatMessage, ChatToolCall } from '@/lib/chats';
import { storageKey } from '@/lib/storage-key';
import { capabilitiesOf, sandboxStateOf, stubResizeObserver } from '@/test-utils';

// The seams: the two watches the cards are derived from, the machine's sandbox and the
// mutations, told apart by their operation's name. The cards and the hooks that set and
// stop a run are the real ones. A test changes `state`, then calls `update()`, which
// re-renders the watches' readers as a frame would.
const { state, feed, mutations, openDialog } = vi.hoisted(() => ({
  feed: { version: 0, listeners: new Set<() => void>() },
  state: {
    runs: [] as unknown[],
    messages: [] as unknown[],
    sandboxAvailable: true,
    runsPhase: 'live',
    messagesPhase: 'live',
  },
  mutations: {} as Record<string, ReturnType<typeof vi.fn>>,
  openDialog: vi.fn(),
}));
vi.mock('@/gql', () => ({ graphql: (source: string) => /(?:mutation|subscription) (\w+)/.exec(source)![1] }));
vi.mock('urql', () => ({
  useMutation: (name: string) => {
    mutations[name] ??= vi.fn().mockReturnValue(new Promise(() => {}));
    return [{}, mutations[name]];
  },
}));
const subscribe = (listener: () => void) => {
  feed.listeners.add(listener);
  return () => feed.listeners.delete(listener);
};
const useFeed = () => useSyncExternalStore(subscribe, () => feed.version);
vi.mock('@/lib/chat-runs', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/chat-runs')>()),
  useChatRuns: () => {
    useFeed();
    return { runs: state.runs, phase: state.runsPhase };
  },
}));
vi.mock('@/lib/chats', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/chats')>()),
  useChatMessages: () => {
    useFeed();
    return { messages: state.messages, phase: state.messagesPhase, revision: 1 };
  },
}));
const update = () =>
  act(() => {
    feed.version += 1;
    for (const listener of feed.listeners) listener();
  });
vi.mock('@/lib/sandbox', () => ({
  useSandbox: () => sandboxStateOf({ available: state.sandboxAvailable, fullNetworkAvailable: true }),
}));
vi.mock('@/lib/sandbox-cloud-access', () => ({ useSandboxCloudAccess: () => ({ platforms: [], readFailed: false }) }));
vi.mock('@/lib/permission-settings', () => ({ usePermissionModes: () => ({}) }));
vi.mock('@/lib/dialog', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/dialog')>()),
  useDialog: () => ({ openDialog }),
}));

const { RunningDock } = await import('./running-dock');

const IN = { enabled: true, capabilities: capabilitiesOf(false) };

function run(id: string, over: Partial<ChatRun> = {}): ChatRun {
  return {
    id,
    parentRunID: null,
    parentToolCallID: null,
    status: 'Running',
    active: true,
    permissionMode: 'Manual',
    revision: 0,
    sandbox: IN,
    createdAt: '2026-12-27T10:00:00Z',
    ...over,
  };
}

const action = (description: string, text?: string) =>
  ({
    description,
    command:
      text === undefined
        ? null
        : { text, cwd: '', background: true, fullNetworkRequested: false, workdirNamed: false, env: [] },
  }) as ChatToolCall['action'];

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

const running = { status: 'Running' } as ChatToolCall['background'];
const message = (toolCalls: ChatToolCall[]) => ({ id: 'm1', seq: 1, toolCalls }) as unknown as ChatMessage;

// A turn running a command, the subagent it started, a command and a watch it left
// running, as the window would show them mid-turn.
function busyChat() {
  state.runs = [
    run('r1'),
    run('r2', {
      parentRunID: 'r1',
      parentToolCallID: 'agent-1',
      status: 'WaitingApproval',
      permissionMode: 'ReadOnly',
    }),
  ];
  state.messages = [
    message([
      call('c0', 'r1', { status: 'Running', action: action('Wait for it', 'kubectl rollout status deploy/web') }),
      call('agent-1', 'r1', {
        name: 'Agent',
        actionKind: 'Delegate',
        action: action('Watch the rollout'),
        background: running,
      }),
      call('c1', 'r1', { action: action('', 'make serve'), background: running }),
      call('w1', 'r1', {
        name: 'LogsWatch',
        actionKind: 'LogsWatch',
        action: action('Wait for a crash'),
        background: running,
      }),
    ]),
  ];
}

const dock = () => screen.getByRole('region', { name: 'Running' });

stubResizeObserver();
// The two status lines' words, in order: a new wait is said in the one that was empty.
const said = () => screen.getAllByRole('status').map((line) => line.textContent);
const card = (title: string) => screen.getByText(title).closest('li')!;

beforeEach(() => {
  vi.clearAllMocks();
  for (const name of Object.keys(mutations)) delete mutations[name];
  state.runs = [];
  state.messages = [];
  state.sandboxAvailable = true;
  state.runsPhase = 'live';
  state.messagesPhase = 'live';
  localStorage.clear();
});

describe('RunningDock', () => {
  // Drawn whatever runs, so the panel above it never jumps as a turn starts or ends.
  it('says nothing runs once both reads answer', () => {
    state.runs = [run('r1', { status: 'Succeeded', active: false })];
    render(<RunningDock chatID="chat-1" />);
    expect(within(dock()).getByText('Nothing running')).toBeInTheDocument();
    expect(within(dock()).queryByRole('list')).toBeNull();
  });

  it.each([
    ['runs', 'runsPhase'],
    ['messages', 'messagesPhase'],
  ] as const)('says nothing of an empty list until the %s read answers', (_, phase) => {
    state[phase] = 'connecting';
    render(<RunningDock chatID="chat-1" />);
    expect(dock()).toHaveTextContent(/^Running$/);
  });

  it('says a new chat runs nothing, and nothing of a chat the panel does not show', () => {
    const { rerender } = render(<RunningDock chatID={null} />);
    expect(within(dock()).getByText('Nothing running')).toBeInTheDocument();
    rerender(<RunningDock chatID={undefined} />);
    expect(dock()).toHaveTextContent(/^Running$/);
  });

  it('opens at its last height and takes the height a drag on its top edge gives', () => {
    localStorage.setItem(storageKey('chat-running-height'), '260');
    render(<RunningDock chatID={null} />);
    expect(dock()).toHaveStyle({ height: '260px' });

    const handle = within(dock()).getByRole('separator', { name: 'Resize running work' });
    expect(handle).toHaveAttribute('aria-orientation', 'horizontal');
    vi.spyOn(dock(), 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 500, 240, 260));
    vi.spyOn(dock().parentElement!, 'clientHeight', 'get').mockReturnValue(800);
    fireEvent.pointerDown(handle);
    fireEvent.pointerMove(window, { clientY: 460 });
    fireEvent.pointerUp(window);
    expect(dock()).toHaveStyle({ height: '300px' });
    expect(localStorage.getItem(storageKey('chat-running-height'))).toBe('300');
  });

  // The panel above keeps its last rows in reach.
  it('stops a drag where the panel above would drop below its floor', () => {
    render(<RunningDock chatID={null} />);
    vi.spyOn(dock(), 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 500, 240, 200));
    vi.spyOn(dock().parentElement!, 'clientHeight', 'get').mockReturnValue(400);
    fireEvent.pointerDown(within(dock()).getByRole('separator'));
    fireEvent.pointerMove(window, { clientY: 0 });
    fireEvent.pointerUp(window);
    expect(dock()).toHaveStyle({ height: '304px' });
  });

  it('lists the turn, its subagent, a background command and a log watch, and counts them', () => {
    busyChat();
    render(<RunningDock chatID="chat-1" />);
    expect(
      within(dock())
        .getAllByRole('listitem')
        .map((li) => li.textContent),
    ).toEqual([
      expect.stringMatching(/^This turnStopkubectl rollout status deploy\/web/),
      expect.stringMatching(/^Watch the rolloutStopBackground agent/),
      expect.stringMatching(/^make serveStopRuns outside the sandbox/),
      'Wait for a crashStopLog watch',
    ]);
    expect(within(dock()).getByText('4')).toBeInTheDocument();
  });

  it('scrolls its cards inside its own height', () => {
    busyChat();
    render(<RunningDock chatID="chat-1" />);
    expect(within(dock()).getByRole('list')).toHaveClass('min-h-0', 'flex-1', 'overflow-y-auto');
  });

  it('stops a run with chatRunCancel and a task with backgroundTaskStop, each staying down', async () => {
    const user = userEvent.setup();
    busyChat();
    render(<RunningDock chatID="chat-1" />);

    await user.click(within(card('This turn')).getByRole('button', { name: 'Stop' }));
    expect(mutations.ChatRunCancel).toHaveBeenCalledWith({ runID: 'r1' });
    await user.click(within(card('Watch the rollout')).getByRole('button', { name: 'Stop' }));
    expect(mutations.ChatRunCancel).toHaveBeenLastCalledWith({ runID: 'r2' });
    await user.click(within(card('make serve')).getByRole('button', { name: 'Stop' }));
    expect(mutations.BackgroundTaskStop).toHaveBeenCalledWith({ id: 'c1' });
    await user.click(within(card('Wait for a crash')).getByRole('button', { name: 'Stop' }));
    expect(mutations.BackgroundTaskStop).toHaveBeenLastCalledWith({ id: 'w1' });

    expect(within(card('This turn')).getByRole('button', { name: 'Stop' })).toBeDisabled();
    expect(within(card('make serve')).getByRole('button', { name: 'Stop' })).toBeDisabled();
  });

  it("draws each run's own sandbox and mode, and no controls on a log watch", () => {
    busyChat();
    render(<RunningDock chatID="chat-1" />);
    expect(within(card('This turn')).getByRole('button', { name: 'Permission mode: Manual' })).toBeInTheDocument();
    expect(
      within(card('Watch the rollout')).getByRole('button', { name: 'Permission mode: Read-only' }),
    ).toBeInTheDocument();
    expect(within(card('make serve')).getByRole('button', { name: 'Permission mode: Manual' })).toBeInTheDocument();
    expect(within(card('Wait for a crash')).queryByRole('button', { name: /^Permission mode/ })).toBeNull();
    expect(within(card('Wait for a crash')).queryByRole('button', { name: /^Sandbox/ })).toBeNull();
  });

  it("sets the card's run alone, leaving the chat and every other run as they are", async () => {
    const user = userEvent.setup();
    busyChat();
    render(<RunningDock chatID="chat-1" />);

    await user.click(within(card('Watch the rollout')).getByRole('button', { name: 'Permission mode: Read-only' }));
    await user.click(await screen.findByRole('button', { name: /^Manual/ }));
    expect(mutations.ChatRunPermissionModeSet).toHaveBeenCalledExactlyOnceWith(
      { runID: 'r2', mode: 'Manual' },
      expect.anything(),
    );

    await user.click(within(card('This turn')).getByRole('button', { name: /^Sandbox/ }));
    await user.click(await screen.findByRole('switch', { name: "Give this turn's commands full network access" }));
    await user.click(await screen.findByRole('button', { name: 'Turn on full network access' }));
    expect(mutations.ChatRunSandboxSet).toHaveBeenCalledExactlyOnceWith(
      { runID: 'r1', patch: { capabilities: { fullNetwork: true } } },
      expect.anything(),
    );

    expect(mutations.ChatSandboxSet).toBeUndefined();
    expect(mutations.ChatPermissionModeSet).toBeUndefined();
  });

  it('disables a control on every card of the run while its set is out, drawing the run as the watch has it', async () => {
    const user = userEvent.setup();
    busyChat();
    render(<RunningDock chatID="chat-1" />);
    await user.click(within(card('This turn')).getByRole('button', { name: 'Permission mode: Manual' }));
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));

    expect(within(card('This turn')).getByRole('button', { name: 'Permission mode: Manual' })).toBeDisabled();
    // The command's card sets the same run, so it holds too; the agent's run is another.
    expect(within(card('make serve')).getByRole('button', { name: 'Permission mode: Manual' })).toBeDisabled();
    expect(within(card('Watch the rollout')).getByRole('button', { name: 'Permission mode: Read-only' })).toBeEnabled();
  });

  // While a sandbox set is out the chip says neither side, on every card of the run: the run may be either.
  it('draws the sandbox as updating on every card of the run while its set is out', async () => {
    const user = userEvent.setup();
    busyChat();
    render(<RunningDock chatID="chat-1" />);
    await user.click(within(card('This turn')).getByRole('button', { name: /^Sandbox/ }));
    await user.click(await screen.findByRole('switch', { name: "Give this turn's commands full network access" }));
    await user.click(await screen.findByRole('button', { name: 'Turn on full network access' }));

    expect(within(card('This turn')).getByRole('button', { name: 'Sandbox, updating' })).toBeInTheDocument();
    expect(within(card('make serve')).getByRole('button', { name: 'Sandbox, updating' })).toBeInTheDocument();
    expect(within(card('Watch the rollout')).queryByRole('button', { name: 'Sandbox, updating' })).toBeNull();
  });

  it("names whose settings a command's card sets, apart from where the command runs", async () => {
    const user = userEvent.setup();
    busyChat();
    state.messages = [
      message([
        ...(state.messages[0] as ChatMessage).toolCalls,
        call('c2', 'r2', { action: action('', 'make watch'), background: running, sandbox: { fullNetwork: null } }),
      ]),
    ];
    render(<RunningDock chatID="chat-1" />);
    expect(card('make serve')).toHaveTextContent('Runs outside the sandbox');
    expect(card('make serve')).toHaveTextContent('Settings of the turn that started it');
    expect(card('make watch')).toHaveTextContent('Runs in the sandbox');
    expect(card('make watch')).toHaveTextContent('Settings of the agent that started it');
    // Where a command runs wraps rather than being cut at the sidebar's width.
    expect(within(card('make serve')).getByText('Runs outside the sandbox').closest('p')).not.toHaveClass('truncate');
    expect(card('This turn')).not.toHaveTextContent('Settings of');

    await user.click(within(card('make watch')).getByRole('button', { name: /^Sandbox/ }));
    expect(await screen.findByRole('switch', { name: 'Run its agent in the sandbox' })).toBeInTheDocument();
    expect(screen.getByText(/Commands already running keep the sandbox they started in\./)).toBeInTheDocument();
  });

  it('draws a refused set in its card, and nothing for a run that stopped being active', async () => {
    const user = userEvent.setup();
    busyChat();
    mutations.ChatRunPermissionModeSet = vi.fn().mockResolvedValue({
      error: { graphQLErrors: [{ message: 'Refused.', extensions: { code: 'KUBETAIL_VALIDATION_ERROR' } }] },
    });
    render(<RunningDock chatID="chat-1" />);
    await user.click(within(card('This turn')).getByRole('button', { name: 'Permission mode: Manual' }));
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
    expect(await within(card('This turn')).findByText('Refused.')).toBeInTheDocument();
    expect(within(card('This turn')).getByRole('button', { name: 'Permission mode: Manual' })).toBeEnabled();

    mutations.ChatRunPermissionModeSet = vi.fn().mockResolvedValue({
      error: { graphQLErrors: [{ message: 'Gone.', extensions: { code: 'KUBETAIL_CONFLICT' } }] },
    });
    await user.click(within(card('make serve')).getByRole('button', { name: 'Permission mode: Manual' }));
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
    await act(async () => {});
    expect(within(card('make serve')).queryByText('Gone.')).toBeNull();
  });

  it("warns before a run's side changes that its waiting commands are withdrawn", async () => {
    const user = userEvent.setup();
    busyChat();
    render(<RunningDock chatID="chat-1" />);
    await user.click(within(card('This turn')).getByRole('button', { name: /^Sandbox/ }));
    expect(
      await screen.findByText(
        'Commands run in an isolated sandbox. Moving this turn into or out of the sandbox withdraws its commands that are waiting for your answer.',
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        "Applies to this turn's next actions, and to the commands and agents it starts after. Commands already running keep the sandbox they started in. The chat and its other work keep their settings.",
      ),
    ).toBeInTheDocument();

    await user.click(screen.getByRole('switch', { name: 'Run this turn in the sandbox' }));
    const dialog = await screen.findByRole('dialog', { name: "Run this turn's commands outside the sandbox?" });
    expect(dialog).toHaveTextContent('withdraws its commands that are waiting for your answer');
    expect(mutations.ChatRunSandboxSet).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole('button', { name: 'Run outside the sandbox' }));
    expect(mutations.ChatRunSandboxSet).toHaveBeenCalledWith(
      { runID: 'r1', patch: { enabled: false } },
      expect.anything(),
    );
  });

  it('draws no control for a run in a sandbox this machine does not have', () => {
    state.sandboxAvailable = false;
    state.runs = [run('r1')];
    render(<RunningDock chatID="chat-1" />);
    expect(within(card('This turn')).getAllByRole('button')).toHaveLength(1);
  });

  it('draws Manual, kept apart, for a run outside the sandbox', () => {
    state.runs = [run('r1', { sandbox: { ...IN, enabled: false }, permissionMode: 'ReadOnly' })];
    render(<RunningDock chatID="chat-1" />);
    expect(screen.getByRole('button', { name: 'Sandbox disabled' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Permission mode: Manual' })).toBeInTheDocument();
  });

  it("opens the Settings pane of each control's popover", async () => {
    const user = userEvent.setup();
    state.runs = [run('r1'), run('r2', { sandbox: { ...IN, enabled: false }, createdAt: '2026-12-27T10:01:00Z' })];
    render(<RunningDock chatID="chat-1" />);
    const [inside, outside] = within(dock()).getAllByRole('listitem');

    await user.click(within(inside).getByRole('button', { name: /^Sandbox/ }));
    await user.click(await screen.findByRole('button', { name: 'Open Settings › Sandbox' }));
    expect(openDialog).toHaveBeenLastCalledWith('settings', 'Sandbox');

    await user.click(within(inside).getByRole('button', { name: 'Permission mode: Manual' }));
    await user.click(await screen.findByRole('button', { name: 'Open Settings › Permissions' }));
    expect(openDialog).toHaveBeenLastCalledWith('settings', 'Permissions');

    openDialog.mockClear();
    await user.click(within(outside).getByRole('button', { name: 'Permission mode: Manual' }));
    await user.click(await screen.findByRole('button', { name: 'Open Settings › Permissions' }));
    expect(openDialog).toHaveBeenCalledExactlyOnceWith('settings', 'Permissions');
  });

  it('takes focus to the dock for the first request of a run waiting on the user, scrolling nothing', async () => {
    const user = userEvent.setup();
    busyChat();
    state.messages = [
      message([
        call('agent-1', 'r1', {
          name: 'Agent',
          actionKind: 'Delegate',
          action: action('Watch the rollout'),
          background: running,
        }),
        call('s1', 'r2', { status: 'AwaitingApproval', approval: { id: 'a1', status: 'Pending', duration: null } }),
      ]),
    ];
    const request = document.createElement('div');
    request.id = 'approval-a1';
    request.focus = vi.fn();
    document.body.append(request);
    render(<RunningDock chatID="chat-1" />);

    expect(within(card('This turn')).queryByRole('button', { name: 'Waiting on you' })).toBeNull();
    await user.click(within(card('Watch the rollout')).getByRole('button', { name: 'Waiting on you' }));
    expect(request.focus).toHaveBeenCalledWith({ preventScroll: true });
    request.remove();
  });

  // The transcript docks the request asked first; the other is not drawn yet.
  it("points only the docked request's card to the transcript, and says the other is queued", () => {
    state.runs = [
      run('r1'),
      run('r2', { parentRunID: 'r1', parentToolCallID: 'agent-1', status: 'WaitingApproval' }),
      run('r3', { parentRunID: 'r1', parentToolCallID: 'agent-2', status: 'WaitingApproval' }),
    ];
    const agent = (id: string, description: string) =>
      call(id, 'r1', { name: 'Agent', actionKind: 'Delegate', action: action(description), background: running });
    const asking = (id: string, runID: string, approvalID: string) =>
      call(id, runID, { status: 'AwaitingApproval', approval: { id: approvalID, status: 'Pending', duration: null } });
    state.messages = [
      message([
        agent('agent-1', 'Asks second'),
        agent('agent-2', 'Asks first'),
        asking('s1', 'r2', 'a2'),
        asking('s2', 'r3', 'a1'),
      ]),
    ];
    render(<RunningDock chatID="chat-1" />);

    expect(within(card('Asks first')).getByRole('button', { name: 'Waiting on you' })).toBeEnabled();
    expect(within(card('Asks second')).getByRole('button', { name: 'Waiting on you · queued' })).toBeDisabled();
  });

  it('announces a card once as it starts to wait, in words of its own', () => {
    state.runs = [run('r1')];
    render(<RunningDock chatID="chat-1" />);
    expect(said()).toEqual(['', '']);

    state.runs = [run('r1', { status: 'WaitingApproval' })];
    update();
    expect(said()).toEqual(['This turn is waiting on you.', '']);

    // A card arriving that does not wait says nothing new.
    state.runs = [run('r1', { status: 'WaitingApproval' }), run('r2', { parentRunID: 'r1', parentToolCallID: 'x' })];
    update();
    expect(said()).toEqual(['This turn is waiting on you.', '']);

    state.runs = [
      run('r1', { status: 'WaitingApproval' }),
      run('r2', { parentRunID: 'r1', parentToolCallID: 'x', status: 'WaitingApproval' }),
    ];
    update();
    expect(said()).toEqual(['', 'A background agent is waiting on you.']);

    // The agent's wait ends while the turn's goes on: nothing is left naming the agent.
    state.runs = [run('r1', { status: 'WaitingApproval' }), run('r2', { parentRunID: 'r1', parentToolCallID: 'x' })];
    update();
    expect(said()).toEqual(['', '']);

    // Once nothing waits, nothing is left saying it does; the next wait is still new text.
    state.runs = [run('r1')];
    update();
    expect(said()).toEqual(['', '']);

    state.runs = [run('r1', { status: 'WaitingApproval' })];
    update();
    expect(said()).toEqual(['This turn is waiting on you.', '']);
  });

  // The same words twice in a row would be no change to one line, and a reader would say nothing.
  it('announces consecutive waits of the same kind, each as new text', () => {
    const agent = (id: string, status: ChatRun['status'] = 'Running') =>
      run(id, { parentRunID: 'r1', parentToolCallID: `x-${id}`, status });
    state.runs = [run('r1'), agent('a1', 'WaitingApproval'), agent('a2')];
    render(<RunningDock chatID="chat-1" />);
    expect(said()).toEqual(['A background agent is waiting on you.', '']);

    state.runs = [run('r1'), agent('a1', 'WaitingApproval'), agent('a2', 'WaitingApproval')];
    update();
    expect(said()).toEqual(['', 'A background agent is waiting on you.']);

    // One waiting agent handing over to another in one frame.
    state.runs = [run('r1'), agent('a1'), agent('a2'), agent('a3', 'WaitingApproval')];
    update();
    expect(said()).toEqual(['A background agent is waiting on you.', '']);
  });

  it.each([
    ['runs', 'runsPhase'],
    ['messages', 'messagesPhase'],
  ] as const)('says a failed read of the %s, keeping the cards the other read gives', (_, phase) => {
    busyChat();
    state[phase] = 'failed';
    render(<RunningDock chatID="chat-1" />);
    expect(within(dock()).getByText('The chat’s running work could not be read.')).toBeInTheDocument();
    expect(within(dock()).getAllByRole('listitem')).toHaveLength(4);
  });

  it('says a failed read with no card to show', () => {
    state.runsPhase = 'failed';
    render(<RunningDock chatID="chat-1" />);
    expect(within(dock()).getByText('The chat’s running work could not be read.')).toBeInTheDocument();
    expect(within(dock()).queryByRole('list')).toBeNull();
  });

  it('draws every card string through VisibleText', () => {
    state.runs = [run('r1', { status: 'Succeeded' })];
    state.messages = [message([call('c1', 'r1', { action: action('evil\u202Etxt', 'make'), background: running })])];
    render(<RunningDock chatID="chat-1" />);
    expect(within(dock()).getByText(/evil/)).not.toHaveTextContent('evil\u202Etxt');
  });
});
