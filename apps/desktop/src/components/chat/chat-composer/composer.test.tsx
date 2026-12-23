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

import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Profiler, useState, useSyncExternalStore } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { AskedAgain } from '@/lib/chat-outbox';
import type { LogLine } from '@/lib/log-viewer';
import { createLogViewportHandle, EMPTY_LOG_VIEWPORT } from '@/lib/log-viewport';
import type { LogViewportHandle } from '@/lib/log-viewport';
import type { CallSource, LogWindow } from '@/lib/log-windows';
import type { LogsViewAction } from '@/lib/logs-view';
import type { ModelPick } from '@/lib/models';
import type { CloudAccess } from '@/lib/sandbox-cloud-access';
import { expectProseText, fakeLogWindows, capabilitiesOf, sandboxStateOf } from '@/test-utils';

// The outbox is the real one, since what the composer draws is its entry.
const {
  sendMock,
  cancelMock,
  catalog,
  reexecute,
  clusterMode,
  settingsReadError,
  retrySettings,
  readModes,
  openDialog,
  pickMock,
  macOS,
  windows,
} = vi.hoisted(() => {
  const mode: { current: string | undefined } = { current: 'Manual' };
  return {
    openDialog: vi.fn(),
    pickMock: vi.fn(),
    macOS: { current: false },
    windows: { current: false },
    clusterMode: mode,
    settingsReadError: { current: null as string | null },
    retrySettings: vi.fn(),
    readModes: vi.fn(),
    sendMock: vi.fn(),
    cancelMock: vi.fn(),
    reexecute: vi.fn(),
    catalog: { current: {} },
  };
});

vi.mock('urql', () => ({
  useMutation: (doc: { kind?: string }) => [{}, doc.kind === 'cancel' ? cancelMock : sendMock],
  useQuery: () => [catalog.current, reexecute],
}));
// The chat's folders arrive on a watch, which answers nothing here.
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: () => ({ data: undefined, connected: true }),
}));
// The cloud platforms' switches, as their watch has them.
const { cloudWatch } = vi.hoisted(() => ({ cloudWatch: { current: [] as CloudAccess[] } }));
vi.mock('@/lib/sandbox-cloud-access', () => ({
  useSandboxCloudAccess: () => ({ platforms: cloudWatch.current, readFailed: false }),
}));
// The cluster's permission mode, as Settings › Permissions gives it: Manual
// unless a test says otherwise, and unknown while undefined. `readModes` sees
// whether each render's watch is paused.
vi.mock('@/lib/permission-settings', () => ({
  usePermissionModes: (pause: boolean) => {
    readModes(pause);
    return {
      readError: settingsReadError.current,
      retry: retrySettings,
      targets:
        clusterMode.current === undefined
          ? undefined
          : [
              {
                target: 'Kubernetes',
                defaultMode: 'Manual',
                accounts: [{ clusterID: '1', mode: clusterMode.current }],
              },
            ],
    };
  },
}));
// The cluster a held send is retried under, named before the chat's own is known.
vi.mock('@/lib/clusters', async (importOriginal) => {
  const { clusterRecord } = await import('@/test-utils');
  return {
    ...(await importOriginal<typeof import('@/lib/clusters')>()),
    useClusters: () => ({ clusters: [{ ...clusterRecord({ context: 'prod' }), id: '1' }], phase: 'live' }),
  };
});
vi.mock('@/lib/models', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/models')>()),
  // The catalog's watch, as the stub's last frame: none until it holds models.
  useModels: () => {
    const { data, live = true } = catalog.current as {
      data?: { models: import('@/lib/models').Model[] };
      live?: boolean;
    };
    return { models: data?.models ?? [], snapshotComplete: data !== undefined, live: data !== undefined && live };
  },
}));
vi.mock('@/lib/dialog', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/dialog')>()),
  useDialog: () => ({ openDialog }),
}));
// The OS picker, as the host answers it.
vi.mock('@/lib/attachment-picker', () => ({ pickAttachments: pickMock }));
// Whether the OS picker takes files and folders together, as macOS's does.
vi.mock('@/lib/platform', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/platform')>()),
  isMacOS: () => macOS.current,
  isWindows: () => windows.current,
}));
vi.mock('@/gql', () => ({
  graphql: (source: string) => ({ kind: source.includes('chatCancel') ? 'cancel' : 'send' }),
}));

const { AskAgainOfferedContext, ChatOutboxProvider, useAppendChatDraft, useChatOutbox } =
  await import('@/lib/chat-outbox');
const { LogsViewProvider, useLogsView } = await import('@/lib/logs-view');
const { RightSidebarProvider, useRightSidebar } = await import('@/lib/right-sidebar');
const { LogWindowsContext } = await import('@/lib/log-windows');
const { DashboardViewProvider, useShowDashboardObject, useShowDashboardPage } = await import('@/lib/dashboard-view');
const { ChatComposer } = await import('./composer');

const accepted = () => ({
  data: { chatSend: { id: 'm2', chatID: 'c1', seq: 2, commitRevision: 2, status: 'Streaming' } },
});
const refused = (code: string) => ({ error: { graphQLErrors: [{ extensions: { code } }] } });
const dropped = () => ({ error: { networkError: new Error('server unreachable'), graphQLErrors: [] } });

// The chat's transcript: one answer, holding the calls whose views the tests focus.
const answer = (id: string, status: string, calls: string[] = []) => ({
  id,
  status,
  toolCalls: calls.map((callId) => ({ id: callId })),
});
const TRANSCRIPT = [answer('m1', 'Complete', ['call-1', 'call-9'])] as NonNullable<Props['messages']>;
// The transcript once the accepted answer, m2, has landed with status.
const landed = (status = 'Complete') => [...TRANSCRIPT, answer('m2', status)] as Props['messages'];
// The transcript ending in the failed answer f1, whose row offers Ask again.
const FAILED = [...TRANSCRIPT, answer('f1', 'Failed')] as NonNullable<Props['messages']>;
// What its Ask again sends, as RowActions does.
const F1 = { failedID: 'f1', question: 'what is a pod?' };

const onCreated = vi.fn();
const composerRendered = vi.fn();

type Props = Partial<Parameters<typeof ChatComposer>[0]>;

// A line the user selected in the focused view.
const selectedLine = (i: number): LogLine => ({
  timestamp: `2026-10-17T09:14:0${i}.000Z`,
  cursor: `c${i}`,
  message: `line ${i}`,
  truncatedBytes: 0,
  stream: { namespace: 'payments', podName: 'webapp-x', containerName: 'app', previous: false },
  place: { nodeName: '', region: '', zone: '', os: '', arch: '' },
  gap: null,
});

// What a test does to the window's focused view and right sidebar, as the
// transcript card's Expand and the viewer would.
function ViewControls() {
  const { view, set, viewport } = useLogsView();
  const { close } = useRightSidebar();
  const focus = (chatId: string) => set({ clusterId: '1', chatId, callId: 'call-1', action: {} as LogsViewAction });
  const selected = useSyncExternalStore(viewport.subscribe, () => viewport.get().selection.length);
  return (
    <>
      <span data-testid="viewer-selection">{selected}</span>
      <span data-testid="focused-call">{view?.callId}</span>
      <button type="button" onClick={() => focus('c1')}>
        Focus c1
      </button>
      <button type="button" onClick={() => focus('c2')}>
        Focus c2
      </button>
      <button
        type="button"
        onClick={() =>
          viewport.set({ ...EMPTY_LOG_VIEWPORT, selection: [0, 1, 2].map(selectedLine), selectedCount: 3 })
        }
      >
        Select three
      </button>
      <button
        type="button"
        onClick={() =>
          viewport.set({
            ...EMPTY_LOG_VIEWPORT,
            selection: Array.from({ length: 212 }, (_, i) => selectedLine(i)),
            selectedCount: 212,
          })
        }
      >
        Select 212
      </button>
      {/* A following tail: the range moves, the selection array stays. */}
      <button type="button" onClick={() => viewport.set({ ...viewport.get(), visible: viewport.get().visible + 1 })}>
        Tail
      </button>
      <button type="button" onClick={close}>
        Close sidebar
      </button>
    </>
  );
}

// The log window the app window's provider would pick for chat c1, if any: its call
// and the mirror of its viewport.
const inWindow: { current: { window: LogWindow<CallSource>; viewport: LogViewportHandle } | null } = { current: null };
const logWindows = {
  ...fakeLogWindows().value,
  shownWindowOf: (chatId: string) => (chatId === 'c1' ? inWindow.current : null),
};

type HarnessProps = Props & { replaced?: boolean; offered?: AskedAgain | null };

const IN = { enabled: true, capabilities: capabilitiesOf(false) };
const OUTSIDE = { enabled: false, capabilities: capabilitiesOf(false) };

// The open chat's model as the list watch has it.
const FAKE_HIGH: ModelPick = { model: { providerID: 'fake', id: 'fake' }, effort: 'high' };

// The providers outlive the composer, as the layout's do. `replaced` swaps the
// key, so the composer unmounts and a fresh one opens on the same chat.
// `offered` is what the Ask again the transcript draws would send. An open
// chat's pick lands on its model at once, as a set's watched commit would.
function Harness({ replaced = false, offered = null, onSwitchModel, ...props }: HarnessProps) {
  const [watched, setWatched] = useState(FAKE_HIGH);
  return (
    <RightSidebarProvider mode={props.mode ?? 'chat'}>
      <LogsViewProvider>
        <ViewControls />
        <LogWindowsContext.Provider value={logWindows}>
          <ChatOutboxProvider>
            <Profiler id="composer" onRender={composerRendered}>
              <AskAgainOfferedContext.Provider value={offered}>
                <ChatComposer
                  key={replaced ? 'second' : 'first'}
                  chatID="c1"
                  mode="chat"
                  clusterID="1"
                  phase="live"
                  messages={TRANSCRIPT}
                  onCreated={onCreated}
                  sandboxState={sandboxStateOf()}
                  sandbox={IN}
                  permissionMode="Manual"
                  chatModel={watched}
                  onSwitchModel={(pick) => {
                    onSwitchModel?.(pick);
                    setWatched(pick);
                  }}
                  {...props}
                />
              </AskAgainOfferedContext.Provider>
            </Profiler>
            {/* The entry the composer writes into, which the transcript's Ask again reads. */}
            <SendStatus chatID={props.chatID ?? 'c1'} />
            <AppendDraft />
            <MoveDraft />
            <RowActions />
          </ChatOutboxProvider>
        </LogWindowsContext.Provider>
      </LogsViewProvider>
    </RightSidebarProvider>
  );
}

// Text joined onto cluster 1's new-chat draft from outside the box, as an object's Ask does.
function AppendDraft() {
  const append = useAppendChatDraft();
  return (
    <button type="button" onClick={() => append('chat', '1', 'About Pod shop/web-1: ')}>
      Append draft
    </button>
  );
}

// The deleted-chat notice's "Start a new one" from chat c1, in a window with no cluster.
function MoveDraft() {
  const { moveDraft } = useChatOutbox('chat', 'c1');
  return (
    <button type="button" onClick={() => moveDraft(null)}>
      Move draft
    </button>
  );
}

// The transcript's row actions on the composer's entry: an Edit's dialog and its
// send, and Ask again on the failed answer f1.
function RowActions() {
  const { openRewind, resend, askAgain } = useChatOutbox('chat', 'c1', '1');
  const pick = { model: { providerID: 'fake', id: 'fake' }, effort: 'high' };
  return (
    <>
      <button type="button" onClick={() => openRewind('m1', true, 'edited')}>
        Open Edit
      </button>
      <button type="button" onClick={() => void resend(pick)}>
        Resend
      </button>
      <button type="button" onClick={() => void askAgain('what is a pod?', pick, 'f1')}>
        Ask again
      </button>
    </>
  );
}

function SendStatus({ chatID }: { chatID: string | null }) {
  const { send, pick } = useChatOutbox('chat', chatID);
  return (
    <>
      <span data-testid="send-status">{send.status}</span>
      <span data-testid="pick">{pick?.model.id ?? ''}</span>
    </>
  );
}

function renderComposer(props: HarnessProps = {}) {
  const view = render(<Harness {...props} />);
  return {
    ...view,
    rerender: (next: HarnessProps) => view.rerender(<Harness {...props} {...next} />),
  };
}

// An open chat's box, or a new chat's.
const box = () => screen.getByPlaceholderText(/^(Reply|How can I help\?)$/);
const button = (name: string) => screen.getByRole('button', { name });
const noSend = () => expect(screen.queryByRole('button', { name: 'Send' })).not.toBeInTheDocument();

const type = (text: string) => fireEvent.change(box(), { target: { value: text } });

const picker = () => screen.getByRole('button', { name: /^Model:/ });

// Opens the model picker's menu, waiting for it to portal in.
async function openPicker(user: ReturnType<typeof userEvent.setup>) {
  await user.click(picker());
  return screen.findByRole('menu');
}

const pickerModels = () => within(screen.getByRole('group', { name: 'Model' })).getAllByRole('menuitemradio');

// jsdom lays nothing out, so a pointer leaving a row for its submenu closes the submenu:
// click a submenu's item without moving the pointer there.
const clickInSubmenu = (item: HTMLElement) => userEvent.setup({ skipHover: true }).click(item);

// Shows another provider's models in the open menu.
async function browse(user: ReturnType<typeof userEvent.setup>, provider: string) {
  await user.click(screen.getByRole('menuitem', { name: /^Provider:/ }));
  await clickInSubmenu(await screen.findByRole('menuitemradio', { name: provider }));
}

// The open sandbox popup's switch.
const networkSwitch = () => screen.findByRole('switch', { name: "Give this chat's commands full network access" });
const chatSwitch = () => screen.findByRole('switch', { name: 'Run this chat in the sandbox' });

// Moves the open sandbox popup's switch outside, through its dialog.
async function switchOutside(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await chatSwitch());
  await user.click(screen.getByRole('button', { name: 'Run outside the sandbox' }));
}

// Clicks a model or an effort level in the open menu, then sees it closed: an
// effort closes it, and a model leaves it open for its effort, so Escape does.
async function clickOption(user: ReturnType<typeof userEvent.setup>, group: 'Model' | 'Effort', name: string) {
  const options = await screen.findByRole('group', { name: group });
  const option = within(options).getByRole('menuitemradio', { name });
  if (group === 'Effort') {
    await clickInSubmenu(option);
  } else {
    await user.click(option);
    await user.keyboard('{Escape}');
  }
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull());
}

// Picks a model, or an effort level from its submenu.
async function pickOption(user: ReturnType<typeof userEvent.setup>, group: 'Model' | 'Effort', name: string) {
  await openPicker(user);
  if (group === 'Effort') await user.click(screen.getByRole('menuitem', { name: /^Effort:/ }));
  await clickOption(user, group, name);
}

const click = (name: string) =>
  act(async () => {
    fireEvent.click(button(name));
  });

const fake = {
  provider: { id: 'fake', label: 'Fake' },
  id: 'fake',
  label: 'Fake model',
  efforts: ['low', 'high'],
  defaultEffort: 'high',
};
const plain = {
  provider: { id: 'fake', label: 'Fake' },
  id: 'plain',
  label: 'Plain model',
  efforts: [],
  defaultEffort: '',
};
const opus = {
  provider: { id: 'anthropic', label: 'Anthropic' },
  id: 'claude-opus-5',
  label: 'Opus 5',
  efforts: ['low', 'high'],
  defaultEffort: 'high',
};

const answered = { fetching: false, data: { models: [fake, plain] } };

beforeEach(() => {
  vi.clearAllMocks();
  inWindow.current = null;
  clusterMode.current = 'Manual';
  settingsReadError.current = null;
  macOS.current = false;
  windows.current = false;
  catalog.current = answered;
  sendMock.mockResolvedValue(accepted());
  cancelMock.mockResolvedValue({ data: { chatCancel: true } });
});

describe('ChatComposer', () => {
  const sandboxButton = () => screen.queryByRole('button', { name: /sandbox/i });

  it('draws the attach button on a new chat and an open one', () => {
    const view = renderComposer({ chatID: null });
    expect(screen.getByRole('button', { name: 'Attach files or folders' })).toBeInTheDocument();
    view.rerender({ chatID: 'c1' });
    expect(screen.getByRole('button', { name: 'Attach files or folders' })).toBeInTheDocument();
  });

  // A new chat's box is the page's centrepiece; an open chat's sits under the transcript.
  it('asks a new chat how it can help, and an open one for a reply in larger type', () => {
    const view = renderComposer({ chatID: null });
    const fresh = screen.getByPlaceholderText('How can I help?');
    expect(fresh).toHaveClass('text-sm/5');
    expect(fresh.parentElement).toHaveClass('shadow-[0_8px_24px_rgb(0_0_0/0.08),0_1px_3px_rgb(0_0_0/0.06)]');

    view.rerender({ chatID: 'c1' });
    const open = screen.getByPlaceholderText('Reply');
    expect(open).toHaveClass('text-base/5');
    expect(open.parentElement).toHaveClass('shadow-sm');
    // The dashboard's one-line new chat reads as its open chats do.
    view.rerender({ chatID: null, oneLine: true });
    const line = screen.getByPlaceholderText('How can I help?');
    expect(line).toHaveClass('text-base/5');
    expect(line.parentElement).toHaveClass('shadow-sm');
  });

  it('draws the sandbox button where there is a sandbox', () => {
    const view = renderComposer({ sandboxState: sandboxStateOf({ available: true }), sandbox: OUTSIDE });
    expect(sandboxButton()).toHaveTextContent('Sandbox disabled');
    view.rerender({ sandboxState: sandboxStateOf({ available: true }), sandbox: IN });
    expect(sandboxButton()).toHaveTextContent('Sandbox');
    // A chat that has not started names the default it starts with, once known.
    view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: true }), sandbox: OUTSIDE });
    expect(sandboxButton()).toHaveTextContent('Sandbox disabled');
    view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: true }), sandbox: undefined });
    expect(sandboxButton()).toBeDisabled();

    view.rerender({ sandboxState: sandboxStateOf({ available: false }), sandbox: IN });
    expect(sandboxButton()).toBeNull();
    view.rerender({ sandboxState: sandboxStateOf(), sandbox: IN });
    expect(sandboxButton()).toBeNull();
  });

  // A set that lands holds Send until the watch shows it. One that fails frees it.
  it('holds Send while a switch is in flight, and keeps the draft when it ends', () => {
    const view = renderComposer({
      sandboxState: sandboxStateOf({ available: true }),
      sandbox: OUTSIDE,
      switching: true,
    });
    type('hello');
    expect(button('Send')).toBeDisabled();
    fireEvent.keyDown(box(), { key: 'Enter' });

    view.rerender({ sandboxState: sandboxStateOf({ available: true }), sandbox: OUTSIDE, switching: false });
    expect(box()).toHaveValue('hello');
    expect(button('Send')).toBeEnabled();
    expect(sendMock).not.toHaveBeenCalled();
  });

  // The chat's own rules sit in the toolbar, for an open chat holding any.
  it("draws the chat's rules for an open chat that holds any", () => {
    catalog.current = {
      ...answered,
      data: { ...answered.data, chatPermissionRulesGet: [{ id: 'r1', line: 'Allow writes in dev / web' }] },
    };
    const view = renderComposer();
    expect(screen.getByRole('button', { name: /1 allowed/ })).toBeInTheDocument();

    view.rerender({ chatID: null });
    expect(screen.queryByRole('button', { name: /allowed/ })).toBeNull();
  });

  const NETWORK_DIALOG = "Give this chat's commands full network access?";

  async function turnNetworkOn(user: ReturnType<typeof userEvent.setup>) {
    await user.click(await networkSwitch());
    await user.click(button('Turn on full network access'));
  }

  // The new-chat composer outlives a cluster switch, so a dialog opened for one
  // cluster's chat never turns on another's.
  it("drops a new chat's network dialog when its cluster changes", async () => {
    const user = userEvent.setup();
    const props = { chatID: null, sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: true }) };
    const view = renderComposer(props);
    await user.click(sandboxButton()!);
    await user.click(await networkSwitch());
    expect(screen.getByText(NETWORK_DIALOG)).toBeInTheDocument();

    view.rerender({ ...props, clusterID: '2' });
    expect(screen.queryByText(NETWORK_DIALOG)).toBeNull();
    expect(sandboxButton()).toHaveAccessibleName('Sandbox, full network off');
  });

  it("hands an open chat's network to its caller", async () => {
    const user = userEvent.setup();
    const onSwitchSandbox = vi.fn();
    renderComposer({ sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: true }), onSwitchSandbox });
    await user.click(sandboxButton()!);
    await turnNetworkOn(user);
    expect(onSwitchSandbox).toHaveBeenCalledExactlyOnceWith({ capabilities: { fullNetwork: true } });
  });

  // Neither the old side nor the pressed one is sure until the watch shows the commit.
  it.each([
    ['in', IN, 'Sandbox, full network off', 'Permission mode: Read-only'],
    ['outside', OUTSIDE, 'Sandbox disabled', 'Permission mode: Manual'],
  ])('says no side and no mode until a press %s is confirmed', (_, sandbox, name, mode) => {
    const chat = {
      sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: true }),
      sandbox,
      permissionMode: 'ReadOnly' as const,
    };
    const view = renderComposer({ ...chat, sandboxPending: true });
    expect(sandboxButton()).toHaveAccessibleName('Sandbox, updating');
    expect(screen.queryByRole('button', { name: /^Permission mode/ })).toBeNull();

    view.rerender({ ...chat, sandboxPending: false });
    expect(sandboxButton()).toHaveAccessibleName(name);
    expect(button(mode)).toBeInTheDocument();
  });

  // A press made while a set is out joins it, so the popup stays live for one.
  it("takes a press of an open chat's sandbox while a switch is in flight", async () => {
    const user = userEvent.setup();
    const onSwitchSandbox = vi.fn();
    renderComposer({
      sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: true }),
      switching: true,
      onSwitchSandbox,
    });
    await user.click(sandboxButton()!);
    await turnNetworkOn(user);
    expect(onSwitchSandbox).toHaveBeenCalledExactlyOnceWith({ capabilities: { fullNetwork: true } });
  });

  // A new chat keeps its sandbox on its entry, and the send that creates it names it whole.
  it("sends a new chat's record with its create, network kept outside the sandbox", async () => {
    const user = userEvent.setup();
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: true }) });
    await user.click(sandboxButton()!);
    await turnNetworkOn(user);
    await switchOutside(user);
    expect(await networkSwitch()).toBeChecked();
    await user.keyboard('{Escape}');

    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({
      chatID: null,
      sandbox: { enabled: false, capabilities: capabilitiesOf(true) },
    });
    // The created chat has it now; the next new chat starts at the default.
    await waitFor(() => expect(sandboxButton()).toHaveAccessibleName('Sandbox, full network off'));
  });

  // Retry resends the held create as it left, so its sandbox is shown and fixed.
  it("holds a new chat's network with a held send, and Retry resends it", async () => {
    const user = userEvent.setup();
    sendMock.mockResolvedValue(dropped());
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: true }) });
    await user.click(sandboxButton()!);
    await turnNetworkOn(user);
    await user.keyboard('{Escape}');
    type('hello');
    await click('Send');
    expect(sandboxButton()).toHaveAccessibleName('Sandbox, full network on');
    await user.click(sandboxButton()!);
    expect(await networkSwitch()).toHaveAttribute('aria-disabled', 'true');
    await user.keyboard('{Escape}');

    await click('Retry');
    expect(sendMock.mock.calls[1][0]).toEqual(sendMock.mock.calls[0][0]);
    expect(sendMock.mock.calls[1][0]).toMatchObject({ sandbox: { enabled: true, capabilities: capabilitiesOf(true) } });
  });

  // Each change replaces one capability; the rest stay as the cluster's default left them.
  it("merges a new chat's changes over its defaults, and creates with what the popover shows", async () => {
    const user = userEvent.setup();
    cloudWatch.current = [{ target: 'AWS', enabled: true }];
    const sandbox = { enabled: true, capabilities: capabilitiesOf(false, { aws: true, gcp: true }) };
    renderComposer({
      chatID: null,
      sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: true }),
      sandbox,
    });
    await user.click(sandboxButton()!);
    await user.click(await screen.findByRole('switch', { name: "Let this chat's commands use AWS" }));
    await turnNetworkOn(user);
    await user.keyboard('{Escape}');

    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({
      sandbox: { enabled: true, capabilities: capabilitiesOf(true, { aws: false, gcp: true }) },
    });
  });

  it('starts a default of network on as off where the machine has none', async () => {
    const user = userEvent.setup();
    const sandbox = { enabled: true, capabilities: capabilitiesOf(true) };
    renderComposer({
      chatID: null,
      sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: false }),
      sandbox,
    });
    expect(sandboxButton()).toHaveAccessibleName('Sandbox, full network off');
    await user.click(sandboxButton()!);
    expect(await networkSwitch()).not.toBeChecked();
    await user.keyboard('{Escape}');

    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandbox: IN });
  });

  it('holds a new chat with network on until the machine says whether it has any', async () => {
    const sandbox = { enabled: true, capabilities: capabilitiesOf(true) };
    const view = renderComposer({
      chatID: null,
      sandboxState: sandboxStateOf(),
      sandbox,
    });
    type('hello');
    expect(button('Send')).toBeDisabled();

    view.rerender({
      chatID: null,
      sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: true }),
      sandbox,
    });
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandbox });
  });

  it('says the network could not be read while a new chat waits on it, and reads it again', async () => {
    const line = 'Whether this computer can give a chat full network access could not be read.';
    const retry = vi.fn();
    const props = { chatID: null, sandboxState: sandboxStateOf({ failed: true, retry }) };
    const view = renderComposer({ ...props, sandbox: { enabled: true, capabilities: capabilitiesOf(true) } });
    expect(screen.getByText(line)).toBeInTheDocument();
    await click('Try again');
    expect(retry).toHaveBeenCalledOnce();

    // With network off nothing waits on it.
    view.rerender({ ...props, sandbox: IN });
    expect(screen.queryByText(line)).toBeNull();
  });

  it('says the default could not be read while a new chat waits on it, and reads it again', async () => {
    const line = 'The sandbox settings for new chats could not be read.';
    const onRetrySandboxDefault = vi.fn();
    const props = { chatID: null, sandboxDefaultReadFailed: true, onRetrySandboxDefault };
    const view = renderComposer({ ...props, sandbox: undefined });
    type('hello');
    expect(button('Send')).toBeDisabled();
    expect(screen.getByText(line)).toBeInTheDocument();
    await click('Try again');
    expect(onRetrySandboxDefault).toHaveBeenCalledOnce();

    view.rerender({ ...props, sandboxDefaultReadFailed: false, sandbox: IN });
    expect(screen.queryByText(line)).toBeNull();
    expect(button('Send')).toBeEnabled();
  });

  // Another cluster's new chat starts at its own defaults, not at what was set for this one.
  it("keeps a new chat's capabilities to its cluster", async () => {
    const user = userEvent.setup();
    const props = { chatID: null, sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: true }) };
    const view = renderComposer(props);
    await user.click(sandboxButton()!);
    await turnNetworkOn(user);
    await user.keyboard('{Escape}');
    expect(sandboxButton()).toHaveAccessibleName('Sandbox, full network on');

    view.rerender({ ...props, clusterID: '2' });
    expect(sandboxButton()).toHaveAccessibleName('Sandbox, full network off');
  });

  // An open chat's commands run under its record as it is then, so a send names none.
  it("sends no sandbox of an open chat's", async () => {
    renderComposer({ sandboxState: sandboxStateOf({ available: true }), sandbox: OUTSIDE });
    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ chatID: 'c1', sandbox: null });
  });

  // Local-Server refuses a create whose network the machine cannot give, and a
  // machine that lost its sandbox draws no switch to turn it off.
  it('creates with no network where the machine lost it', async () => {
    const user = userEvent.setup();
    const view = renderComposer({
      chatID: null,
      sandboxState: sandboxStateOf({ available: true, fullNetworkAvailable: true }),
    });
    await user.click(sandboxButton()!);
    await turnNetworkOn(user);
    await user.keyboard('{Escape}');
    view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: false, fullNetworkAvailable: false }) });
    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandbox: IN });
  });

  it('says in the popup why the machine has no network', async () => {
    const user = userEvent.setup();
    renderComposer({
      sandboxState: sandboxStateOf({
        available: true,
        fullNetworkAvailable: false,
        fullNetworkReason: 'pasta not found',
      }),
    });
    await user.click(sandboxButton()!);
    expect(
      await screen.findByText('Full network access is unavailable on this computer: pasta not found'),
    ).toBeInTheDocument();
  });

  it('keeps spellcheck in the box but no other suggestions', () => {
    renderComposer();
    expectProseText(box());
  });

  it('sends the draft and clears the box', async () => {
    renderComposer();
    type('hello');
    await click('Send');

    expect(sendMock).toHaveBeenCalledTimes(1);
    expect(sendMock.mock.calls[0][0]).toMatchObject({
      chatID: 'c1',
      mode: 'Chat',
      clusterID: '1',
      content: 'hello',
    });
    expect(box()).toHaveValue('');
  });

  it('takes focus for text joined from outside, the caret after it', async () => {
    renderComposer({ chatID: null });
    type('typed');
    await click('Append draft');
    const text = 'typed\n\nAbout Pod shop/web-1: ';
    expect(box()).toHaveValue(text);
    expect(box()).toHaveFocus();
    expect((box() as HTMLTextAreaElement).selectionStart).toBe(text.length);
    expect(sendMock).not.toHaveBeenCalled();
  });

  // Send is drawn once there is something to send, and Enter sends nothing until then.
  it('draws no Send until the draft has text, and does not send an empty message', async () => {
    renderComposer();
    noSend();
    type('   ');
    noSend();
    fireEvent.keyDown(box(), { key: 'Enter' });
    expect(screen.getByTestId('send-status')).toHaveTextContent('idle');

    type('hello');
    expect(button('Send')).toBeEnabled();
  });

  // In one line, the empty toolbar would leave a gap at the end of the box.
  it('draws no toolbar beside a one-line box until there is something to send', () => {
    renderComposer({ chatID: 'c1' });
    expect(box().nextElementSibling).toBeNull();
    type('hello');
    expect(box().nextElementSibling).toContainElement(button('Send'));
  });

  it('sends on Enter and inserts a newline on Shift+Enter', async () => {
    renderComposer();
    type('hello');
    await act(async () => {
      fireEvent.keyDown(box(), { key: 'Enter', shiftKey: true });
    });
    expect(sendMock).not.toHaveBeenCalled();

    await act(async () => {
      fireEvent.keyDown(box(), { key: 'Enter' });
    });
    expect(sendMock).toHaveBeenCalledTimes(1);
  });

  it('lets an IME confirm a character with Enter without sending', async () => {
    renderComposer();
    type('にほんご');
    await act(async () => {
      fireEvent.keyDown(box(), { key: 'Enter', isComposing: true });
    });
    expect(sendMock).not.toHaveBeenCalled();
  });

  it('sends nothing while the transcript is still connecting, and sends while reconnecting', async () => {
    const view = renderComposer({ phase: 'connecting' });
    type('hello');
    expect(button('Send')).toBeDisabled();

    view.rerender({ phase: 'reconnecting' });
    await click('Send');
    expect(sendMock).toHaveBeenCalledTimes(1);
  });

  it('holds the box read-only while a send is in flight', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    renderComposer();
    type('hello');
    await click('Send');

    expect(box()).toHaveAttribute('readonly');
    expect(box()).toHaveValue('hello');
    expect(button('Send')).toBeDisabled();

    await act(async () => {
      resolve(accepted());
    });
    expect(box()).not.toHaveAttribute('readonly');
    expect(box()).toHaveValue('');
  });

  // The row is committed but the watch has not delivered it: Send here would go out
  // against a "last message" that is still the one from before.
  it('stays disabled after the send resolves until the accepted row lands', async () => {
    const view = renderComposer();
    type('hello');
    await click('Send');

    type('another');
    expect(button('Send')).toBeDisabled();

    view.rerender({ messages: landed() });
    expect(button('Send')).toBeEnabled();
  });

  // The cluster's standing is Local-Server's to judge: it refuses a send the
  // cluster cannot run, and the composer draws why.
  it('takes text in a new chat and sends it', async () => {
    renderComposer({ chatID: null });
    expect(box()).toHaveAttribute('placeholder', 'How can I help?');
    expect(box()).not.toHaveAttribute('readonly');
    type('a question');
    await click('Send');
    expect(sendMock).toHaveBeenCalledTimes(1);
  });

  it('retries a held send unchanged, or drops it', async () => {
    sendMock.mockResolvedValue(dropped());
    renderComposer();
    type('hello');
    await click('Send');
    await click('Retry');
    expect(sendMock.mock.calls[1][0]).toEqual(sendMock.mock.calls[0][0]);

    await click('Discard');
    expect(screen.getByTestId('send-status')).toHaveTextContent('idle');
    expect(box()).toHaveValue('hello');
  });

  it('offers Cancel in Send’s place while the last message is streaming', async () => {
    renderComposer({ messages: landed('Streaming') });
    expect(screen.queryByRole('button', { name: 'Send' })).not.toBeInTheDocument();

    await click('Cancel');
    expect(cancelMock).toHaveBeenCalledWith({ chatID: 'c1' });
  });

  it('treats an answer waiting on a command like a streaming one', async () => {
    renderComposer({ messages: landed('WaitingApproval') });
    expect(screen.queryByRole('button', { name: 'Send' })).not.toBeInTheDocument();
    type('and another thing');
    await act(async () => {
      fireEvent.keyDown(box(), { key: 'Enter' });
    });
    expect(sendMock).not.toHaveBeenCalled();
    await click('Cancel');
    expect(cancelMock).toHaveBeenCalledWith({ chatID: 'c1' });
  });

  // One turn per chat: Enter has to refuse for the same reason the button is a Cancel.
  it('sends nothing on Enter while the answer is still streaming', async () => {
    renderComposer({ messages: landed('Streaming') });
    type('and another thing');
    await act(async () => {
      fireEvent.keyDown(box(), { key: 'Enter' });
    });
    expect(sendMock).not.toHaveBeenCalled();
  });

  it('reports the chat the first send created', async () => {
    renderComposer({ chatID: null, mode: 'dashboard' });
    type('hello');
    await click('Send');

    expect(sendMock.mock.calls[0][0]).toMatchObject({ chatID: null, mode: 'Dashboard' });
    expect(onCreated).toHaveBeenCalledWith('c1');
    expect(box()).toHaveValue('');
  });

  // A chat is filed under a cluster, so there is nothing to start one under until
  // the window is on one. The two reasons for the same disabled button are told apart
  // by the placeholder: at startup the clusters watch simply has not answered yet.
  it('cannot start a chat with no cluster, and says so once the clusters watch has answered', () => {
    // An entry is kept under its cluster, so with none the box takes no text and no model is picked.
    const view = renderComposer({ chatID: null, clusterID: undefined, phase: 'connecting' });
    expect(box()).toHaveAttribute('readonly');

    view.rerender({ phase: 'reconnecting' });
    expect(screen.getByRole('textbox')).toHaveAttribute('readonly');

    view.rerender({ phase: 'live' });
    const empty = screen.getByPlaceholderText('Pick a cluster to start a chat');
    expect(empty).toHaveAttribute('readonly');
    expect(screen.queryByRole('button', { name: /^Model:/ })).not.toBeInTheDocument();
    noSend();

    view.rerender({ clusterID: '1', phase: 'live' });
    expect(box()).not.toHaveAttribute('readonly');
    expect(picker()).toBeInTheDocument();
  });

  // The placeholder is hidden behind a draft, so why the box takes no text is said beside it.
  it('says why a new chat takes no text beside a draft carried into it', () => {
    const view = renderComposer();
    type('kept');
    fireEvent.click(button('Move draft'));
    view.rerender({ chatID: null, clusterID: undefined, phase: 'connecting' });
    expect(screen.getByRole('textbox')).toHaveValue('kept');
    expect(screen.getByRole('textbox')).not.toHaveAttribute('aria-describedby');

    view.rerender({ chatID: null, clusterID: undefined, phase: 'live' });
    expect(screen.getByRole('textbox')).toHaveAccessibleDescription('Pick a cluster to start a chat');
    expect(screen.getByRole('textbox')).toHaveAccessibleName('Message');

    view.rerender({ chatID: null, clusterID: undefined, phase: 'failed' });
    expect(screen.getByRole('textbox')).toHaveAccessibleDescription('The clusters could not be loaded.');
    expect(screen.getByRole('textbox')).toHaveAttribute('readonly');
  });

  it('says the clusters could not be loaded when they are refused before the Bookmark', () => {
    renderComposer({ chatID: null, clusterID: undefined, phase: 'failed' });
    expect(screen.getByRole('textbox')).toHaveAttribute('placeholder', 'The clusters could not be loaded.');
    expect(screen.queryByText('The clusters could not be loaded.')).toBeNull();
    expect(screen.getByRole('textbox')).toHaveAttribute('readonly');
    noSend();
  });

  // The placeholders that say why nothing can be sent keep their place over the prompt.
  it('says how it can help while no other placeholder applies', () => {
    const view = renderComposer({ chatID: null });
    expect(screen.getByRole('textbox')).toHaveAttribute('placeholder', 'How can I help?');

    view.rerender({ clusterID: undefined });
    expect(screen.getByRole('textbox')).toHaveAttribute('placeholder', 'Pick a cluster to start a chat');
    // An empty box says it once, in its placeholder.
    expect(screen.queryByText('Pick a cluster to start a chat')).toBeNull();
  });

  it('draws a new chat’s box one line high when asked, with the attach button before the text', () => {
    const view = renderComposer({ chatID: null });
    const attachFirst = () =>
      Boolean(
        screen
          .getByRole('button', { name: 'Attach files or folders' })
          .compareDocumentPosition(screen.getByRole('textbox')) & Node.DOCUMENT_POSITION_FOLLOWING,
      );
    expect(attachFirst()).toBe(false);
    // 154px empty: a 104px text area over a 48px toolbar, + 2px from the left and bottom edges.
    expect(screen.getByRole('textbox')).toHaveClass('min-h-26');
    const plus = screen.getByRole('button', { name: 'Attach files or folders' }).parentElement!;
    expect(plus).toHaveClass('-mb-2.5', 'self-end');
    expect(plus.parentElement).toHaveClass('pb-3', 'pl-0.5');

    view.rerender({ oneLine: true });
    expect(attachFirst()).toBe(true);
    expect(screen.getByRole('textbox')).toHaveClass('min-h-12');
  });

  // The chat's own cluster is what a send into it carries, so it goes out whatever
  // the window is on.
  it('sends into an open chat with no active cluster', async () => {
    renderComposer({ clusterID: '2' });
    type('hello');
    await click('Send');

    expect(sendMock.mock.calls[0][0]).toMatchObject({ chatID: 'c1', clusterID: '2' });
  });

  it('reports nothing once the composer that sent has gone', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const view = renderComposer({ chatID: null });
    type('hello');
    await click('Send');

    view.unmount();
    await act(async () => {
      resolve(accepted());
    });
    expect(onCreated).not.toHaveBeenCalled();
  });

  // The composer of a chat that has not started stays mounted across a cluster
  // switch, and the send it has in flight is filed under the cluster it left with —
  // following it would open that chat under a cluster it does not belong to.
  it('reports nothing once the window has switched cluster', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const view = renderComposer({ chatID: null });
    type('hello');
    await click('Send');

    view.rerender({ chatID: null, clusterID: '2' });
    await act(async () => {
      resolve(accepted());
    });
    expect(onCreated).not.toHaveBeenCalled();
  });

  it('keeps the draft when the send is refused', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CONFLICT'));
    renderComposer();
    type('hello');
    await click('Send');

    expect(box()).toHaveValue('hello');
    expect(box()).not.toHaveAttribute('readonly');
    expect(button('Send')).toBeEnabled();
  });

  // The line names the model the chat is too long for, since another may still
  // take it: the draft stays and Send stays open for the switch — and the switch
  // does not move the line onto the new model, which has not refused anything.
  it('draws a full chat with the model it is too long for', async () => {
    const user = userEvent.setup();
    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_CONTEXT_FULL'));
    renderComposer();
    type('hello');
    await click('Send');

    expect(screen.getByText(/^This chat is longer than Fake model can read\./)).toBeInTheDocument();
    expect(box()).toHaveValue('hello');
    expect(button('Send')).toBeEnabled();

    await pickOption(user, 'Model', 'Plain model');
    expect(screen.getByText(/^This chat is longer than Fake model can read\./)).toBeInTheDocument();
  });

  it('holds a send that got no answer, and retries it unchanged', async () => {
    sendMock.mockResolvedValue(dropped());
    renderComposer();
    type('hello');
    await click('Send');

    expect(screen.queryByRole('button', { name: 'Send' })).not.toBeInTheDocument();
    expect(box()).toHaveAttribute('readonly');

    sendMock.mockResolvedValue(accepted());
    await click('Retry');
    expect(sendMock).toHaveBeenCalledTimes(2);
    expect(sendMock.mock.calls[1][0]).toEqual(sendMock.mock.calls[0][0]);
    expect(box()).toHaveValue('');
  });

  // A create names the default it shows.
  it('starts a chat with the default it shows, once it knows it', async () => {
    const view = renderComposer({ chatID: null, sandbox: undefined });
    type('hello');
    expect(button('Send')).toBeDisabled();

    view.rerender({ chatID: null, sandbox: OUTSIDE });
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandbox: OUTSIDE });
  });

  // A new chat starts where its switch says, set behind the switch's dialog, and
  // the next new chat follows the cluster's default again.
  it('starts a new chat where its switch says, then follows the default again', async () => {
    const user = userEvent.setup();
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }), sandbox: IN });
    await user.click(sandboxButton()!);
    await switchOutside(user);
    await user.keyboard('{Escape}');
    await waitFor(() => expect(sandboxButton()).toHaveTextContent('Sandbox disabled'));

    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandbox: OUTSIDE });
    await waitFor(() => expect(sandboxButton()).toHaveTextContent('Sandbox'));
  });

  // Coming back needs no dialog.
  it('moves a new chat back into the sandbox at once', async () => {
    const user = userEvent.setup();
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }), sandbox: OUTSIDE });
    await user.click(sandboxButton()!);
    await user.click(await chatSwitch());
    expect(screen.queryByRole('button', { name: 'Run outside the sandbox' })).toBeNull();
    await user.keyboard('{Escape}');
    await waitFor(() => expect(sandboxButton()).toHaveTextContent('Sandbox'));

    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandbox: IN });
  });

  // An open chat's switch is its row's: the press goes to the caller, which writes it.
  it("hands an open chat's switch to its caller", async () => {
    const user = userEvent.setup();
    const onSwitchSandbox = vi.fn();
    renderComposer({ sandboxState: sandboxStateOf({ available: true }), sandbox: IN, onSwitchSandbox });
    await user.click(sandboxButton()!);
    await switchOutside(user);
    expect(onSwitchSandbox).toHaveBeenCalledExactlyOnceWith({ enabled: false });
  });

  // The send's answer clears a new chat's switch, so a flip made meanwhile would be lost.
  it("holds a new chat's switch while its send is in flight", async () => {
    const user = userEvent.setup();
    sendMock.mockReturnValue(new Promise(() => {}));
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }), sandbox: IN });
    type('hello');
    await click('Send');

    await user.click(sandboxButton()!);
    expect(await chatSwitch()).toHaveAttribute('aria-disabled', 'true');
  });

  // Retry resends the held create as it left, so its switch is shown and fixed.
  it("holds a new chat's switch with a held send", async () => {
    const user = userEvent.setup();
    sendMock.mockResolvedValue(dropped());
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }), sandbox: IN });
    await user.click(sandboxButton()!);
    await switchOutside(user);
    await user.keyboard('{Escape}');
    type('hello');
    await click('Send');
    expect(button('Retry')).toBeInTheDocument();

    await user.click(sandboxButton()!);
    const held = await chatSwitch();
    expect(held).toHaveAttribute('aria-disabled', 'true');
    expect(held).not.toBeChecked();
  });

  // Retry resends the held send under the cluster and default it left with,
  // so that is what the composer draws, whatever the window shows by now.
  it("draws a held send's sandbox as it left", async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }), sandbox: OUTSIDE });
    type('hello');
    await click('Send');
    expect(button('Retry')).toBeInTheDocument();

    view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: true }), sandbox: IN });
    expect(sandboxButton()).toHaveTextContent('Sandbox disabled');
  });

  // A reopened chat draws its composer before its row says which cluster it is on.
  it('names the cluster a held send is retried on until the chat’s own is known', async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer();
    type('hello');
    await click('Send');
    expect(button('Retry')).toBeInTheDocument();

    view.rerender({ clusterID: undefined });
    expect(button('Retry on prod')).toBeInTheDocument();
  });

  it('names no cluster a held send is retried on once its record is gone', async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer({ clusterID: 'gone' });
    type('hello');
    await click('Send');

    view.rerender({ clusterID: undefined });
    expect(button('Retry on its cluster')).toBeInTheDocument();
  });

  // A draft about one cluster is never in another's box, where Send would ask it there.
  it('leaves a new chat’s draft and held send on the cluster they were written on', async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer({ chatID: null });
    type('hello');
    await click('Send');
    expect(button('Retry')).toBeInTheDocument();

    view.rerender({ chatID: null, clusterID: '2' });
    expect(box()).toHaveValue('');
    expect(screen.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument();

    view.rerender({ chatID: null, clusterID: '1' });
    expect(box()).toHaveValue('hello');
    expect(button('Retry')).toBeInTheDocument();
  });

  // The default says outside only on a machine with a sandbox, so it is drawn
  // before Local-Server has said whether there is one.
  it('draws an outside default before the sandbox is known', () => {
    renderComposer({ chatID: null, sandboxState: sandboxStateOf(), sandbox: OUTSIDE });
    expect(sandboxButton()).toHaveTextContent('Sandbox disabled');
  });

  // A retry runs under the chat's mode as it is then, so it waits as Send does until
  // that mode is drawn current. A held create carries its own mode.
  it("holds an open chat's Retry while its mode is unknown or a switch is unsure", async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer({ sandboxState: sandboxStateOf({ available: true }) });
    type('hello');
    await click('Send');
    expect(button('Retry')).toBeEnabled();

    view.rerender({ sandboxState: sandboxStateOf({ available: true }), permissionMode: undefined });
    expect(button('Retry')).toBeDisabled();
    view.rerender({ sandboxState: sandboxStateOf({ available: true }), switching: true });
    expect(button('Retry')).toBeDisabled();
  });

  it("keeps a new chat's Retry while the list has no mode to say", async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
    type('hello');
    await click('Send');
    view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: true }), permissionMode: undefined });
    expect(button('Retry')).toBeEnabled();
  });

  it('follows a retry that created the chat', async () => {
    sendMock.mockResolvedValue(dropped());
    renderComposer({ chatID: null });
    type('hello');
    await click('Send');

    sendMock.mockResolvedValue(accepted());
    await click('Retry');
    expect(onCreated).toHaveBeenCalledWith('c1');
  });

  it('returns a discarded send to the box as an ordinary draft', async () => {
    sendMock.mockResolvedValue(dropped());
    renderComposer();
    type('hello');
    await click('Send');

    await click('Discard');
    expect(box()).toHaveValue('hello');
    expect(box()).not.toHaveAttribute('readonly');
    expect(button('Send')).toBeEnabled();
  });

  // The draft and the send are the outbox's, so a second composer on the same chat
  // reads what the first left, and a send that lands after the first has gone still
  // clears what it delivered.
  it('keeps its draft across a remount', () => {
    const view = renderComposer();
    type('half a question');

    view.rerender({ replaced: true });
    expect(box()).toHaveValue('half a question');
  });

  it('clears a delivered draft even once the composer that sent it has gone', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const view = renderComposer();
    type('hello');
    await click('Send');

    view.rerender({ replaced: true });
    expect(box()).toHaveValue('hello');
    await act(async () => {
      resolve(accepted());
    });
    expect(box()).toHaveValue('');
  });

  // The entry's one send is what Ask again and the next submit wait on, and only a
  // composer watching the messages can see the accepted row arrive.
  it('settles the send once the row it is awaiting lands', async () => {
    const view = renderComposer();
    type('hello');
    await click('Send');
    // The accepted send emptied the box.
    noSend();

    // A row past the answer's place is not the answer: after a resend it can be
    // one the resend deleted, still on screen.
    view.rerender({ messages: [...TRANSCRIPT, answer('m9', 'Complete')] as Props['messages'] });
    expect(screen.getByTestId('send-status')).toHaveTextContent('awaiting');

    view.rerender({ messages: landed() });

    expect(screen.getByTestId('send-status')).toHaveTextContent('idle');
  });

  // Another window rewound past the answer before this one saw it: a read at the
  // answer's commit revision that lacks it settles the send. One below it does not.
  it("settles at a revision at or past the answer's commit, though the answer never came", async () => {
    const view = renderComposer({ revision: 1 });
    type('hello');
    await click('Send');

    view.rerender({ revision: 1 });
    expect(screen.getByTestId('send-status')).toHaveTextContent('awaiting');

    view.rerender({ revision: 2 });
    expect(screen.getByTestId('send-status')).toHaveTextContent('idle');
  });

  // A reconnect folds onto nothing, so it holds no revision until its snapshot's
  // Bookmark, which is read after every accepted commit.
  it("settles at a reconnect's Bookmark whose snapshot lacks the answer, and not before", async () => {
    const view = renderComposer({ revision: 1 });
    type('hello');
    await click('Send');

    view.rerender({ phase: 'connecting', messages: [], revision: null });
    expect(screen.getByTestId('send-status')).toHaveTextContent('awaiting');

    view.rerender({ phase: 'live', revision: 2 });
    expect(screen.getByTestId('send-status')).toHaveTextContent('idle');
  });

  // A fold that dropped a change holds no revision, so only the answer settles it.
  it('stays awaiting on no revision', async () => {
    const view = renderComposer({ revision: 1 });
    type('hello');
    await click('Send');

    view.rerender({ revision: null });
    expect(screen.getByTestId('send-status')).toHaveTextContent('awaiting');
  });

  // The rewind's frames and Bookmark folded while the send was still on its way:
  // the response settles on the revision already held, with no further frame.
  it('settles a response that arrives after the read that passed it', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    renderComposer({ revision: 3 });
    type('hello');
    await click('Send');
    expect(screen.getByTestId('send-status')).toHaveTextContent('sending');

    await act(async () => {
      resolve(accepted());
    });

    expect(screen.getByTestId('send-status')).toHaveTextContent('idle');
  });

  // An open chat runs on its model, which only the picker sets: a send names it,
  // and a notice turn runs on it.
  it("draws an open chat's model, and a pick there sets it", async () => {
    const user = userEvent.setup();
    const onSwitchModel = vi.fn();
    catalog.current = { fetching: false, data: { models: [plain, fake] } };
    renderComposer({ chatModel: { model: { providerID: 'fake', id: 'fake' }, effort: 'low' }, onSwitchModel });
    expect(picker()).toHaveAccessibleName('Model: Fake model, effort: low');

    await pickOption(user, 'Model', 'Plain model');
    expect(onSwitchModel).toHaveBeenCalledExactlyOnceWith({ model: { providerID: 'fake', id: 'plain' }, effort: '' });
    // The outbox holds no pick for an open chat.
    expect(screen.getByTestId('pick')).toHaveTextContent('');
  });

  it("sends an open chat's model, and holds Send until the list delivers it", async () => {
    const view = renderComposer({ chatModel: undefined });
    type('hello');
    expect(button('Send')).toBeDisabled();
    expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull();

    view.rerender({ chatModel: { model: { providerID: 'fake', id: 'plain' }, effort: '' } });
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ chatID: 'c1', modelID: 'plain', effort: '' });
  });

  // A draft pins nothing on an open chat: a pick in another window reaches it.
  it("follows an open chat's model under a draft", () => {
    const view = renderComposer({ chatModel: FAKE_HIGH });
    type('hello');
    view.rerender({ chatModel: { model: { providerID: 'fake', id: 'plain' }, effort: '' } });
    expect(picker()).toHaveAccessibleName('Model: Plain model');
  });

  // A new chat has no model until its first send creates it with the pick.
  it("keeps a new chat's pick in its outbox entry", async () => {
    const user = userEvent.setup();
    const onSwitchModel = vi.fn();
    renderComposer({ chatID: null, onSwitchModel });
    await pickOption(user, 'Model', 'Plain model');
    expect(onSwitchModel).not.toHaveBeenCalled();
    expect(picker()).toHaveAccessibleName('Model: Plain model');
    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ chatID: null, modelID: 'plain' });
  });

  // The picker sits beside Send, on every chat: what answers, and how hard it thinks.
  it('picks the model, then its effort', async () => {
    const user = userEvent.setup();
    renderComposer();
    expect(picker()).toHaveAccessibleName('Model: Fake model, effort: high');

    await pickOption(user, 'Effort', 'low');
    expect(picker()).toHaveAccessibleName('Model: Fake model, effort: low');

    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ providerID: 'fake', modelID: 'fake', effort: 'low' });
  });

  it('says when a request waits out of view, and Show only shows it', () => {
    const onShowWaiting = vi.fn();
    renderComposer({ onShowWaiting });

    expect(screen.getByText('An agent is waiting on you.')).toBeInTheDocument();
    fireEvent.click(button('Show'));
    expect(onShowWaiting).toHaveBeenCalledTimes(1);
  });

  it('says nothing of a waiting request with none out of view', () => {
    renderComposer();

    expect(screen.queryByText('An agent is waiting on you.')).toBeNull();
  });

  // A chat can move to any model, whichever provider wrote its answers so far.
  it("offers every catalog model in an open chat's picker", async () => {
    const user = userEvent.setup();
    catalog.current = { fetching: false, data: { models: [fake, plain, opus] } };
    renderComposer();

    await openPicker(user);
    expect(pickerModels().map((m) => m.textContent)).toEqual(['Fake model', 'Plain model']);
    await browse(user, 'Anthropic');
    expect(pickerModels().map((m) => m.textContent)).toEqual(['Opus 5']);
  });

  // A catalog held through a reconnect may lack a model that came back, or list one
  // that left: the pick is sent as it is, and the server says whether it runs.
  it('sends its pick while the catalog is reconnecting', async () => {
    catalog.current = { fetching: false, data: { models: [fake] }, live: false };
    renderComposer();
    type('hello');
    expect(picker()).toHaveAccessibleName('Model: Fake model, effort: high');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ modelID: 'fake', effort: 'high' });
  });

  // Nothing resets an effort unasked: another level would cost another amount.
  it('sends an effort the model no longer offers, and keeps it', async () => {
    const user = userEvent.setup();
    catalog.current = { fetching: false, data: { models: [fake] } };
    const view = renderComposer();
    await pickOption(user, 'Effort', 'low');
    type('hello');

    catalog.current = { fetching: false, data: { models: [{ ...fake, efforts: ['high'] }] } };
    view.rerender({ replaced: true });
    expect(picker()).toHaveAccessibleName('Model: Fake model, effort: low');
    expect(box()).toHaveAttribute('placeholder', 'Reply');
    expect(button('Send')).toBeEnabled();
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ modelID: 'fake', effort: 'low' });
  });

  it('draws a refusal of an effort the model with no levels lacks, and Reset effort sends none', async () => {
    const user = userEvent.setup();
    catalog.current = { fetching: false, data: { models: [fake] } };
    const view = renderComposer();
    await pickOption(user, 'Effort', 'low');
    catalog.current = { fetching: false, data: { models: [{ ...fake, efforts: [], defaultEffort: '' }] } };
    view.rerender({ replaced: true });
    type('hello');

    sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_EFFORT_UNAVAILABLE'));
    await click('Send');
    expect(screen.getByText('Fake model does not offer the effort low.')).toBeInTheDocument();

    await openPicker(user);
    await user.click(screen.getByRole('menuitem', { name: 'Reset effort' }));
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull());
    sendMock.mockResolvedValue(accepted());
    await click('Send');
    expect(sendMock.mock.calls[1][0]).toMatchObject({ modelID: 'fake', effort: '' });
    expect(screen.getByTestId('send-status')).toHaveTextContent('awaiting');
  });

  it('says a model now needs an effort when the pick has none', async () => {
    catalog.current = { fetching: false, data: { models: [plain] } };
    const view = renderComposer({ chatID: null });
    type('hello');
    catalog.current = { fetching: false, data: { models: [{ ...plain, efforts: ['high'], defaultEffort: 'high' }] } };
    view.rerender({ chatID: null, replaced: true });
    sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_EFFORT_UNAVAILABLE'));
    await click('Send');
    expect(screen.getByText('Plain model now needs an effort.')).toBeInTheDocument();
  });

  it("opens Settings on the Providers tab from the picker's Manage providers", async () => {
    catalog.current = { fetching: false, data: { models: [fake] } };
    const user = userEvent.setup();
    renderComposer();
    const menu = await openPicker(user);
    await user.click(within(menu).getByRole('menuitem', { name: 'Manage providers' }));
    expect(openDialog).toHaveBeenCalledWith('settings', 'Providers');
  });

  // A new chat's draft runs on the model drawn beside it, whatever the catalog does after.
  it('sends the model drawn as the user typed, after it leaves the catalog', async () => {
    catalog.current = { fetching: false, data: { models: [plain, fake] } };
    const view = renderComposer({ chatID: null });
    expect(picker()).toHaveAccessibleName('Model: Plain model');
    type('hello');

    catalog.current = { fetching: false, data: { models: [fake] } };
    view.rerender({ chatID: null });
    expect(picker()).toHaveAccessibleName('Model: plain, unavailable');
    sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_UNAVAILABLE'));
    await click('Send');

    expect(sendMock.mock.calls[0][0]).toMatchObject({ providerID: 'fake', modelID: 'plain' });
    expect(screen.getByText('plain is not available. Pick another model, then send again.')).toBeInTheDocument();
    expect(box()).toHaveValue('hello');
  });

  describe("a refusal's line", () => {
    it.each([
      ['KUBETAIL_MODEL_UNAVAILABLE', 'Fake model is not available. Pick another model, then send again.'],
      [
        'KUBETAIL_MODEL_PROVIDER_HAS_NO_MODELS',
        'Fake has no models available right now. Check it in Settings, or pick another model.',
      ],
      ['KUBETAIL_CHAT_CLUSTER_DISABLED', "This chat's cluster is disabled. Enable it, then send again."],
      ['KUBETAIL_CHAT_CLUSTER_NOT_IN_KUBECONFIG', "This chat's cluster isn't in your kubeconfig."],
    ])('for %s is drawn, the draft kept and Send open', async (code, line) => {
      renderComposer();
      type('hello');
      sendMock.mockResolvedValue(refused(code));
      await click('Send');

      expect(screen.getByText(line)).toBeInTheDocument();
      expect(box()).toHaveValue('hello');
      expect(box()).toHaveAttribute('placeholder', 'Reply');
      expect(button('Send')).toBeEnabled();
    });

    it.each([
      ['KUBETAIL_CHAT_CLUSTER_DISABLED', 'This cluster is disabled. Enable it, then send again.'],
      ['KUBETAIL_CHAT_CLUSTER_NOT_IN_KUBECONFIG', "This cluster isn't in your kubeconfig."],
    ])("for %s names a new chat's cluster as this one", async (code, line) => {
      renderComposer({ chatID: null });
      type('hello');
      sendMock.mockResolvedValue(refused(code));
      await click('Send');

      expect(screen.getByText(line)).toBeInTheDocument();
      expect(box()).toHaveAttribute('placeholder', 'How can I help?');
    });

    // Ask again's question is not the draft, which the line must not send.
    it.each([
      [
        'KUBETAIL_MODEL_UNAVAILABLE',
        'Ask again was not sent. Fake model is not available. To ask on another model, copy the question below and send it.',
      ],
      [
        'KUBETAIL_CHAT_CLUSTER_DISABLED',
        "Ask again was not sent. This chat's cluster is disabled. Enable it, then press Ask again.",
      ],
    ])("says Ask again's %s was not sent, and leaves the draft alone", async (code, line) => {
      renderComposer({ messages: FAILED, offered: F1 });
      type('a follow-up');
      sendMock.mockResolvedValue(refused(code));
      await click('Ask again');

      expect(screen.getByText(line)).toBeInTheDocument();
      expect(box()).toHaveValue('a follow-up');

      sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_UNAVAILABLE'));
      await click('Send');
      expect(screen.getByText('Fake model is not available. Pick another model, then send again.')).toBeInTheDocument();
    });

    // Another window's question can fail after it, a rewind can put another question
    // above it, and the button waits out a switch: the one Ask again then sends
    // something else, or none is drawn.
    it('names Ask again only while it would send the same question from the same row', async () => {
      const view = renderComposer({ messages: FAILED, offered: F1 });
      sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_CLUSTER_DISABLED'));
      await click('Ask again');
      const offering = "Ask again was not sent. This chat's cluster is disabled. Enable it, then press Ask again.";
      const shown = "Ask again was not sent. This chat's cluster is disabled. Enable it.";
      expect(screen.getByText(offering)).toBeInTheDocument();

      view.rerender({ offered: null });
      expect(screen.getByText(shown)).toBeInTheDocument();

      view.rerender({ offered: { failedID: 'f2', question: 'what is a pod?' } });
      expect(screen.getByText(shown)).toBeInTheDocument();

      view.rerender({ offered: { failedID: 'f1', question: 'what is a node?' } });
      expect(screen.getByText(shown)).toBeInTheDocument();
    });

    // A rewind in another window can delete the question, or a reload can bring
    // the composer back before the transcript: the refusal keeps it to copy.
    it("keeps a refused Ask again's question to copy, whatever the transcript holds", async () => {
      const view = renderComposer({ messages: FAILED, offered: F1 });
      sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_UNAVAILABLE'));
      await click('Ask again');

      view.rerender({ messages: [], phase: 'connecting', offered: null });
      expect(
        screen.getByText(
          'Ask again was not sent. Fake model is not available. To ask on another model, copy the question below and send it.',
        ),
      ).toBeInTheDocument();
      expect(screen.getByText('what is a pod?').tagName).toBe('BLOCKQUOTE');

      sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_UNAVAILABLE'));
      view.rerender({ messages: FAILED, phase: 'live', offered: F1 });
      type('hello');
      await click('Send');
      expect(screen.queryByText('what is a pod?')).toBeNull();
    });

    it('says Ask again was not sent when its refusal has no line of its own', async () => {
      renderComposer();
      sendMock.mockResolvedValue(refused('KUBETAIL_CONFLICT'));
      await click('Ask again');
      expect(screen.getByText('Ask again was not sent: the chat changed meanwhile.')).toBeInTheDocument();
    });

    // A Reload or Edit's refusal is its dialog's to draw.
    it("draws nothing for a resend's refusal", async () => {
      renderComposer();
      sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_UNAVAILABLE'));
      await click('Open Edit');
      await click('Resend');
      expect(screen.queryByText(/is not available/)).toBeNull();
    });

    it('names a provider the catalog no longer holds by its id', async () => {
      catalog.current = { fetching: false, data: { models: [opus, fake] } };
      const view = renderComposer({ chatID: null });
      type('hello');
      catalog.current = { fetching: false, data: { models: [fake] } };
      view.rerender({ chatID: null });
      sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_PROVIDER_HAS_NO_MODELS'));
      await click('Send');

      expect(
        screen.getByText('anthropic has no models available right now. Check it in Settings, or pick another model.'),
      ).toBeInTheDocument();
    });
  });

  // No action in a session stores a pick the list lacks, so the state is set
  // directly: a pick made under one catalog, then a composer mounted under another.
  describe('a stored pick the catalog no longer has', () => {
    const picked = async (view: ReturnType<typeof renderComposer>) => {
      const user = userEvent.setup();
      await pickOption(user, 'Model', 'Plain model');
      expect(picker()).toHaveAccessibleName('Model: Plain model');
      return view;
    };

    it('stays, drawn unavailable, and is sent', async () => {
      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      const view = await picked(renderComposer());

      catalog.current = { fetching: false, data: { models: [fake] } };
      view.rerender({ replaced: true });
      type('hello');

      expect(picker()).toHaveAccessibleName('Model: plain, unavailable');
      expect(button('Send')).toBeEnabled();
      await click('Send');
      expect(sendMock.mock.calls[0][0]).toMatchObject({ providerID: 'fake', modelID: 'plain' });
    });

    it('is left alone while the catalog is reconnecting', async () => {
      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      const view = await picked(renderComposer());

      catalog.current = { fetching: false, data: { models: [fake] }, live: false };
      view.rerender({ replaced: true });
      expect(picker()).toHaveAccessibleName('Model: plain, unavailable');

      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      view.rerender({ replaced: true });
      expect(picker()).toHaveAccessibleName('Model: Plain model');
    });

    it('is sent from an emptied catalog', async () => {
      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      const view = await picked(renderComposer());

      catalog.current = { fetching: false, data: { models: [] } };
      view.rerender({ replaced: true });
      type('hello');

      expect(picker()).toHaveAccessibleName('Model: plain, unavailable');
      await click('Send');
      expect(sendMock.mock.calls[0][0]).toMatchObject({ modelID: 'plain' });
    });

    it('retries a held send with the model it holds', async () => {
      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      const view = await picked(renderComposer());
      sendMock.mockResolvedValue(dropped());
      type('hello');
      await click('Send');

      catalog.current = { fetching: false, data: { models: [fake] } };
      view.rerender({ replaced: true });
      sendMock.mockResolvedValue(accepted());
      await click('Retry');

      expect(sendMock).toHaveBeenCalledTimes(2);
      expect(sendMock.mock.calls[1][0]).toEqual(sendMock.mock.calls[0][0]);
      expect(sendMock.mock.calls[1][0]).toMatchObject({ modelID: 'plain' });
    });
  });

  // With no pick there is no model to name: before the catalog's first snapshot
  // Send waits, and an empty one is the press's to say so.
  it("holds a new chat's Send with no pick until the catalog answers, then says it is empty", async () => {
    catalog.current = { fetching: true };
    const view = renderComposer({ chatID: null });
    type('hello');
    expect(button('Send')).toBeDisabled();
    expect(screen.queryByText(/No models are available/)).toBeNull();

    catalog.current = { fetching: false, data: { models: [] } };
    view.rerender({ chatID: null });
    expect(box()).toHaveAttribute('placeholder', 'How can I help?');
    expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull();
    await click('Send');

    expect(sendMock).not.toHaveBeenCalled();
    expect(screen.getByText('No models are available right now. Check Providers in Settings.')).toBeInTheDocument();
    expect(box()).toHaveValue('hello');
  });
});

describe('the ChatGPT plan', () => {
  const sol = {
    provider: { id: 'chatgpt', label: 'ChatGPT plan' },
    id: 'gpt-6.1-sol',
    label: 'GPT-6.1 Sol',
    efforts: [],
    defaultEffort: '',
  };

  // Disconnected, the plan lists no models: the pick stays, so a send never moves
  // to another provider unasked, and it is the pick again once the plan returns.
  const pickSol = async (user: ReturnType<typeof userEvent.setup>) => {
    await openPicker(user);
    await browse(user, 'ChatGPT plan');
    await clickOption(user, 'Model', 'GPT-6.1 Sol');
  };

  it('keeps its pick while the plan lists nothing, and sends it', async () => {
    catalog.current = { fetching: false, data: { models: [fake, sol] } };
    const view = renderComposer();
    await pickSol(userEvent.setup());

    catalog.current = { fetching: false, data: { models: [fake] } };
    view.rerender({ replaced: true });
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'hello' } });

    expect(picker()).toHaveAccessibleName('Model: gpt-6.1-sol, unavailable');
    expect(box()).toHaveAttribute('placeholder', 'Reply');
    sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_PROVIDER_HAS_NO_MODELS'));
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ providerID: 'chatgpt', modelID: 'gpt-6.1-sol' });
    expect(
      screen.getByText('chatgpt has no models available right now. Check it in Settings, or pick another model.'),
    ).toBeInTheDocument();

    catalog.current = { fetching: false, data: { models: [fake, sol] } };
    view.rerender({ replaced: true });
    expect(picker()).toHaveAccessibleName('Model: GPT-6.1 Sol');
  });

  it('lets another model be picked while the plan lists nothing', async () => {
    const user = userEvent.setup();
    catalog.current = { fetching: false, data: { models: [fake, sol] } };
    const view = renderComposer();
    await pickSol(user);
    catalog.current = { fetching: false, data: { models: [fake] } };
    view.rerender({ replaced: true });

    await pickOption(user, 'Model', 'Fake model');

    expect(picker()).toHaveAccessibleName('Model: Fake model, effort: high');
  });
});

// What the user looks at rides the send: the focused view, when it is this chat's
// and the sidebar beside the chat shows it. The chip above the box says so.
describe('the view', () => {
  beforeEach(() => localStorage.clear());

  const unsend = "Don't send the selected lines";

  const sent = async () => {
    type('what is this?');
    await click('Send');
    return sendMock.mock.calls[0][0];
  };

  it("rides with this chat's view open in the sidebar, with the selected lines", async () => {
    renderComposer();
    fireEvent.click(button('Focus c1'));
    expect(screen.getByText('With the view in the sidebar')).toBeInTheDocument();
    fireEvent.click(button('Select three'));
    expect(screen.getByText('With the view in the sidebar and 3 selected lines')).toBeInTheDocument();

    expect((await sent()).snapshot).toMatchObject({
      callID: 'call-1',
      selectedCount: 3,
      selected: [{ message: 'line 0' }, { message: 'line 1' }, { message: 'line 2' }],
    });
  });

  // The focused view of a call a resend deleted goes, here as in the sidebar.
  it('clears a focused view whose call the chat no longer holds', async () => {
    const view = renderComposer();
    fireEvent.click(button('Focus c1'));
    view.rerender({ messages: [answer('m1', 'Complete', ['call-9'])] as Props['messages'] });

    expect(screen.queryByText(/With the view/)).toBeNull();
    expect(screen.getByTestId('focused-call')).toBeEmptyDOMElement();
    expect((await sent()).snapshot).toBeNull();
  });

  // Before the transcript has answered, a view's call is not missing, only not yet read.
  it('keeps a focused view while the transcript connects', () => {
    const view = renderComposer();
    fireEvent.click(button('Focus c1'));
    view.rerender({ phase: 'connecting', messages: [] });

    expect(screen.getByTestId('focused-call')).toHaveTextContent('call-1');
  });

  it('takes the selected lines out of the send on ×, and leaves them selected', async () => {
    renderComposer();
    fireEvent.click(button('Focus c1'));
    expect(screen.queryByRole('button', { name: unsend })).toBeNull();
    fireEvent.click(button('Select three'));
    fireEvent.click(button(unsend));

    expect(screen.getByText('With the view in the sidebar (3 selected lines not sent)')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: unsend })).toBeNull();
    expect(screen.getByTestId('viewer-selection')).toHaveTextContent('3');
    expect((await sent()).snapshot).toMatchObject({ callID: 'call-1', selected: [], selectedCount: 0 });
  });

  it('says how many selected lines are sent past the cap', async () => {
    renderComposer();
    fireEvent.click(button('Focus c1'));
    fireEvent.click(button('Select 212'));

    expect(
      screen.getByText('With the view in the sidebar and 212 selected lines (the first 50 sent)'),
    ).toBeInTheDocument();
    expect((await sent()).snapshot).toMatchObject({ selectedCount: 212 });
  });

  // The viewer writes a new array for every new selection, a click on the same cell
  // included, so selecting the same lines again is a new selection.
  it('rides a new selection after ×, of the same lines too', async () => {
    renderComposer();
    fireEvent.click(button('Focus c1'));
    fireEvent.click(button('Select three'));
    fireEvent.click(button(unsend));
    fireEvent.click(button('Select three'));

    expect(screen.getByText('With the view in the sidebar and 3 selected lines')).toBeInTheDocument();
    expect((await sent()).snapshot).toMatchObject({ selectedCount: 3 });
  });

  it('rides every send while it is selected', async () => {
    const view = renderComposer();
    fireEvent.click(button('Focus c1'));
    fireEvent.click(button('Select three'));
    type('what is this?');
    await click('Send');
    view.rerender({ messages: landed() });
    type('why would that be nil?');
    await click('Send');

    expect(sendMock).toHaveBeenCalledTimes(2);
    expect(sendMock.mock.calls[1][0].snapshot).toMatchObject({ selectedCount: 3 });
  });

  it('retries a held send with the snapshot it holds, whatever × did since', async () => {
    sendMock.mockResolvedValue(dropped());
    renderComposer();
    fireEvent.click(button('Focus c1'));
    fireEvent.click(button('Select three'));
    type('what is this?');
    await click('Send');
    fireEvent.click(button(unsend));

    sendMock.mockResolvedValue(accepted());
    await click('Retry');
    expect(sendMock.mock.calls[1][0].snapshot).toMatchObject({ selectedCount: 3 });
  });

  it('does not draw again as a following tail writes the viewport', () => {
    renderComposer();
    fireEvent.click(button('Focus c1'));
    fireEvent.click(button('Select three'));
    const renders = composerRendered.mock.calls.length;
    fireEvent.click(button('Tail'));
    fireEvent.click(button('Tail'));
    expect(composerRendered).toHaveBeenCalledTimes(renders);
  });

  it('does not ride with the sidebar closed', async () => {
    renderComposer();
    fireEvent.click(button('Focus c1'));
    fireEvent.click(button('Close sidebar'));
    expect(screen.queryByText(/With the view/)).toBeNull();
    expect((await sent()).snapshot).toBeNull();
  });

  it("does not ride with another chat's view", async () => {
    renderComposer();
    fireEvent.click(button('Focus c2'));
    expect(screen.queryByText(/With the view/)).toBeNull();
    expect((await sent()).snapshot).toBeNull();
  });

  it('does not ride on a send that creates a chat', async () => {
    renderComposer({ chatID: null });
    fireEvent.click(button('Focus c1'));
    expect(screen.queryByText(/With the view/)).toBeNull();
    expect((await sent()).snapshot).toBeNull();
  });

  it('does not ride on the dashboard', async () => {
    renderComposer({ mode: 'dashboard' });
    fireEvent.click(button('Focus c1'));
    expect(screen.queryByText(/With the view/)).toBeNull();
    expect((await sent()).snapshot).toBeNull();
  });
});

// A log window's selection reaches the composer as its mirror, which the app window's
// provider folds from the window's pushes.
describe('the view in a window', () => {
  beforeEach(() => localStorage.clear());

  const unsend = "Don't send the selected lines";
  const sent = async () => {
    type('what is this?');
    await click('Send');
    return sendMock.mock.calls[0][0];
  };

  // The window on call-9 of chat c1, its mirror holding `carried` lines of `count` selected.
  const windowWith = (carried: number, count = carried) => {
    const viewport = createLogViewportHandle();
    viewport.set({
      ...EMPTY_LOG_VIEWPORT,
      visible: 5,
      selection: Array.from({ length: carried }, (_, i) => selectedLine(i)),
      selectedCount: count,
    });
    inWindow.current = {
      window: { type: 'call', label: 'logs-1', clusterId: '1', chatId: 'c1', callId: 'call-9', focusSeq: 1 },
      viewport,
    };
    return viewport;
  };

  it("rides the mirror of this chat's window when the sidebar shows none", async () => {
    windowWith(2);
    renderComposer();
    expect(screen.getByText('With the view in a window and 2 selected lines')).toBeInTheDocument();
    expect((await sent()).snapshot).toMatchObject({
      callID: 'call-9',
      lines: 5,
      selectedCount: 2,
      selected: [{ message: 'line 0' }, { message: 'line 1' }],
    });
  });

  // A resend can delete the call a window shows. The window says so itself, and
  // its view no longer rides: Local-Server would refuse a send naming it.
  it('leaves out a window whose call the chat no longer holds', async () => {
    windowWith(2);
    const view = renderComposer();
    view.rerender({ messages: [answer('m1', 'Complete', ['call-1'])] as Props['messages'] });

    expect(screen.queryByText(/With the view/)).toBeNull();
    expect((await sent()).snapshot).toBeNull();
  });

  it("prefers the sidebar's view of this chat", async () => {
    windowWith(2);
    renderComposer();
    fireEvent.click(button('Focus c1'));
    expect(screen.getByText('With the view in the sidebar')).toBeInTheDocument();
    expect((await sent()).snapshot).toMatchObject({ callID: 'call-1', selectedCount: 0 });
  });

  it('draws each row of the chip, and × sends neither lines nor count', async () => {
    const viewport = windowWith(0);
    renderComposer();
    expect(screen.getByText('With the view in a window')).toBeInTheDocument();

    act(() => viewport.set({ ...viewport.get(), selection: [0, 1, 2].map(selectedLine), selectedCount: 70 }));
    expect(screen.getByText('With the view in a window and 70 selected lines (the first 3 sent)')).toBeInTheDocument();

    fireEvent.click(button(unsend));
    expect(screen.getByText('With the view in a window (70 selected lines not sent)')).toBeInTheDocument();
    expect((await sent()).snapshot).toMatchObject({ callID: 'call-9', selected: [], selectedCount: 0 });
  });

  it.each([
    ['with no chat', { chatID: null }],
    ['on the dashboard', { mode: 'dashboard' as const }],
    ['for another chat', { chatID: 'c2' }],
  ])('does not ride %s', async (_, props) => {
    windowWith(2);
    renderComposer(props);
    expect(screen.queryByText(/With the view/)).toBeNull();
    expect((await sent()).snapshot).toBeNull();
  });
});

describe('ChatComposer, the permission mode', () => {
  const modeButton = () => screen.queryByRole('button', { name: /^Permission mode:/ });

  // Modes decide only what sandboxed commands send.
  it('draws the mode where there is a sandbox', () => {
    const view = renderComposer({ sandboxState: sandboxStateOf({ available: true }) });
    expect(modeButton()).toHaveTextContent('Manual');
    view.rerender({ sandboxState: sandboxStateOf({ available: false }) });
    expect(modeButton()).toBeNull();
  });

  // Each settings popup links to the Settings pane that holds its default.
  it.each([
    ['the sandbox', { sandboxState: sandboxStateOf({ available: true }) }, /sandbox/i, 'Sandbox'],
    ['the mode', { sandboxState: sandboxStateOf({ available: true }) }, /^Permission mode:/, 'Permissions'],
    [
      'the mode outside the sandbox',
      { sandboxState: sandboxStateOf({ available: true }), sandbox: OUTSIDE },
      /^Permission mode:/,
      'Permissions',
    ],
  ] as const)("opens Settings from %s's popup", async (_, props, trigger, pane) => {
    const user = userEvent.setup();
    renderComposer(props);
    await user.click(screen.getByRole('button', { name: trigger }));
    await user.click(await screen.findByRole('button', { name: `Open Settings › ${pane}` }));
    expect(openDialog).toHaveBeenCalledExactlyOnceWith('settings', pane);
  });

  // The Local Server decides an open chat's actions under its mode as it is at
  // each, so a send names none.
  it("sends no mode of an open chat's", async () => {
    renderComposer({ sandboxState: sandboxStateOf({ available: true }), permissionMode: 'ReadOnly' });
    type('hello');
    expect(button('Send')).toBeEnabled();
    await click('Send');
    expect(sendMock).toHaveBeenCalledWith(
      expect.objectContaining({ chatID: 'c1', permissionMode: null }),
      expect.anything(),
    );
  });

  // The send runs under the chat's mode, so it waits until the mode is drawn
  // current: the list holds its last rows through a replay.
  it("holds Send while an open chat's mode is unknown", () => {
    renderComposer({ sandboxState: sandboxStateOf({ available: true }), permissionMode: undefined });
    type('hello');
    expect(button('Send')).toBeDisabled();
    expect(screen.queryByRole('button', { name: /^Permission mode/ })).toBeNull();
  });

  // Only a chat not yet started starts at its cluster's mode.
  it("opens no watch of the cluster's mode for an open chat", () => {
    const view = renderComposer({ sandboxState: sandboxStateOf({ available: true }) });
    expect(readModes).toHaveBeenLastCalledWith(true);
    view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
    expect(readModes).toHaveBeenLastCalledWith(false);
  });

  // No cap: the chat's mode decides alone.
  it('shows an open chat at Manual on a Read-only cluster as Manual', () => {
    clusterMode.current = 'ReadOnly';
    renderComposer({ sandboxState: sandboxStateOf({ available: true }), permissionMode: 'Manual' });
    expect(modeButton()).toHaveTextContent('Manual');
  });

  // A create names its mode: with no pick, the cluster's, which is what Settings
  // starts a new chat with.
  it("shows a new chat with no pick at its cluster's mode, and its send names it", async () => {
    clusterMode.current = 'ReadOnly';
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
    expect(modeButton()).toHaveTextContent('Read-only');
    type('hello');
    await click('Send');
    expect(sendMock).toHaveBeenCalledWith(
      expect.objectContaining({ chatID: null, permissionMode: 'ReadOnly' }),
      expect.anything(),
    );
  });

  it("names the cluster's mode on a create where there is no sandbox", async () => {
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: false }) });
    type('hello');
    await click('Send');
    expect(sendMock).toHaveBeenCalledWith(
      expect.objectContaining({ chatID: null, permissionMode: 'Manual' }),
      expect.anything(),
    );
  });

  it("sets an open chat's mode, and holds the button while a set is in flight", async () => {
    const user = userEvent.setup();
    const onSwitchPermissionMode = vi.fn();
    const view = renderComposer({ sandboxState: sandboxStateOf({ available: true }), onSwitchPermissionMode });
    await user.click(modeButton()!);
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
    expect(onSwitchPermissionMode).toHaveBeenCalledWith('ReadOnly');

    view.rerender({ sandboxState: sandboxStateOf({ available: true }), onSwitchPermissionMode, switching: true });
    expect(modeButton()).toBeDisabled();
  });

  // A chat not yet started holds the pick in its outbox entry, and its first
  // send creates the chat with it.
  it("sends a new chat's pick with the send that creates it", async () => {
    const user = userEvent.setup();
    const onSwitchPermissionMode = vi.fn();
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }), onSwitchPermissionMode });
    await user.click(modeButton()!);
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
    expect(onSwitchPermissionMode).not.toHaveBeenCalled();
    expect(modeButton()).toHaveTextContent('Read-only');

    type('hello');
    await click('Send');
    expect(sendMock).toHaveBeenCalledWith(
      expect.objectContaining({ chatID: null, permissionMode: 'ReadOnly' }),
      expect.anything(),
    );
  });

  // Nothing caps a create's mode: a pick looser than the cluster's is sent as it is.
  it("sends a new chat's pick looser than its cluster's mode", async () => {
    const user = userEvent.setup();
    const view = renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
    await user.click(modeButton()!);
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
    await user.click(modeButton()!);
    await user.click(await screen.findByRole('button', { name: /^Manual/ }));

    clusterMode.current = 'ReadOnly';
    view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
    expect(modeButton()).toHaveTextContent('Manual');
    type('hello');
    await click('Send');
    expect(sendMock).toHaveBeenCalledWith(
      expect.objectContaining({ chatID: null, permissionMode: 'Manual' }),
      expect.anything(),
    );
  });

  it("holds a new chat's send with no pick until its cluster's mode is known", () => {
    clusterMode.current = undefined;
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
    type('hello');
    expect(button('Send')).toBeDisabled();
  });

  // The send's answer clears the new chat's pick, so a pick made meanwhile would be lost.
  it("holds the button while a new chat's send is in flight", async () => {
    sendMock.mockReturnValue(new Promise(() => {}));
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
    type('hello');
    await click('Send');
    expect(modeButton()).toBeDisabled();
  });

  // No mode reaches a command outside the sandbox: every one asks, which reads as Manual.
  it('draws Manual, with no modes to pick, while the chat runs outside the sandbox', async () => {
    const user = userEvent.setup();
    const view = renderComposer({
      sandboxState: sandboxStateOf({ available: true }),
      sandbox: OUTSIDE,
      permissionMode: 'ReadOnly',
    });
    expect(modeButton()).toHaveTextContent('Manual');
    await user.click(modeButton()!);
    expect(await screen.findByText(/every command asks you first, reads included/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Read-only/ })).toBeNull();
    await user.keyboard('{Escape}');

    view.rerender({ sandboxState: sandboxStateOf({ available: true }), sandbox: IN, permissionMode: 'ReadOnly' });
    expect(modeButton()).toHaveTextContent('Read-only');

    // A new chat switched outside, too.
    view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: true }), sandbox: IN });
    await user.click(screen.getByRole('button', { name: /sandbox/i }));
    await switchOutside(user);
    await waitFor(() => expect(modeButton()).toHaveTextContent('Manual'));
  });

  // Outside, every command asks whatever the mode; the chat keeps its mode for when it is back.
  it('keeps the mode through the sandbox', async () => {
    const user = userEvent.setup();
    const view = renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }), sandbox: IN });
    await user.click(modeButton()!);
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
    await waitFor(() => expect(modeButton()).toHaveTextContent('Read-only'));
    await user.click(screen.getByRole('button', { name: /sandbox/i }));
    await switchOutside(user);
    await waitFor(() => expect(modeButton()).toHaveTextContent('Manual'));
    await user.click(await chatSwitch());
    await user.keyboard('{Escape}');
    await waitFor(() => expect(modeButton()).toHaveTextContent('Read-only'));
    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ permissionMode: 'ReadOnly' });

    // An open chat's, as its row has it.
    view.rerender({
      chatID: 'c1',
      sandboxState: sandboxStateOf({ available: true }),
      sandbox: OUTSIDE,
      permissionMode: 'ReadOnly',
    });
    expect(modeButton()).toHaveTextContent('Manual');
    view.rerender({
      chatID: 'c1',
      sandboxState: sandboxStateOf({ available: true }),
      sandbox: IN,
      permissionMode: 'ReadOnly',
    });
    expect(modeButton()).toHaveTextContent('Read-only');
  });

  // The chat's mode decides its running turn's next action, so a pick is never held for it.
  it('hands a mode pick to the chat at once, while a turn runs', async () => {
    const user = userEvent.setup();
    const onSwitchPermissionMode = vi.fn();
    const props = {
      sandboxState: sandboxStateOf({ available: true }),
      messages: landed('Streaming'),
      onSwitchPermissionMode,
    };
    const view = renderComposer(props);
    expect(button('Cancel')).toBeInTheDocument();
    await user.click(modeButton()!);
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
    expect(onSwitchPermissionMode).toHaveBeenCalledExactlyOnceWith('ReadOnly');

    view.rerender({ ...props, permissionMode: 'ReadOnly' });
    expect(modeButton()).toHaveTextContent('Read-only');
  });

  // A send waits only on what it names: an open chat's names no mode, and a new
  // chat's the one picked, else its cluster's.
  describe("Send's waits", () => {
    it('lets an open chat send while the permission settings watch reconnects', () => {
      clusterMode.current = undefined;
      renderComposer({ sandboxState: sandboxStateOf({ available: true }) });
      type('hello');
      expect(button('Send')).toBeEnabled();
    });

    it('lets a new chat with a mode picked send while the watch reconnects', async () => {
      const user = userEvent.setup();
      const view = renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
      await user.click(modeButton()!);
      await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
      clusterMode.current = undefined;
      view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
      type('hello');
      expect(button('Send')).toBeEnabled();
    });

    it('holds a new chat with no mode picked until the watch answers', () => {
      clusterMode.current = undefined;
      const view = renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
      type('hello');
      expect(button('Send')).toBeDisabled();
      clusterMode.current = 'Manual';
      view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
      expect(button('Send')).toBeEnabled();
    });

    it.each([
      ['an open chat', 'c1'],
      ['a new chat', null],
    ] as const)('holds %s while a set it made is unanswered', (_, chatID) => {
      renderComposer({ chatID, sandboxState: sandboxStateOf({ available: true }), switching: true });
      type('hello');
      expect(button('Send')).toBeDisabled();
    });
  });

  // A send to an open chat names no mode: Local-Server decides each action under
  // the chat's mode as it is then.
  it("draws an open chat's mode now over a held send, and lets it be set", async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer({ sandboxState: sandboxStateOf({ available: true }), permissionMode: 'ReadOnly' });
    type('hello');
    await click('Send');
    expect(screen.getByTestId('send-status')).toHaveTextContent('held');
    view.rerender({ sandboxState: sandboxStateOf({ available: true }), permissionMode: 'Manual' });
    expect(modeButton()).toHaveTextContent('Manual');
    expect(modeButton()).toBeEnabled();
  });

  // A new chat's send names its cluster's mode, so it waits on it.
  it("says the cluster's mode could not be read, and reads it again", async () => {
    clusterMode.current = undefined;
    settingsReadError.current = 'unreachable';
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
    expect(screen.getByText("The cluster's permission mode could not be read.")).toBeInTheDocument();
    await click('Try again');
    expect(retrySettings).toHaveBeenCalled();
  });

  // The pick outlives the composer and the sandbox's state, and names the mode
  // alone, so the send waits on no read of the cluster's.
  it.each([undefined, false])(
    "keeps a new chat's pick across a remount, and sends it while the cluster's mode is unread and the sandbox is %s",
    async (available) => {
      const user = userEvent.setup();
      const view = renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
      await user.click(modeButton()!);
      await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
      type('hello');

      clusterMode.current = undefined;
      settingsReadError.current = 'unreachable';
      view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available }), replaced: true });
      expect(box()).toHaveValue('hello');
      expect(screen.queryByText("The cluster's permission mode could not be read.")).toBeNull();
      await click('Send');
      expect(sendMock).toHaveBeenCalledWith(
        expect.objectContaining({ chatID: null, permissionMode: 'ReadOnly' }),
        expect.anything(),
      );
    },
  );

  it("offers a failed read of the cluster's mode again wherever the sandbox stands", async () => {
    clusterMode.current = undefined;
    settingsReadError.current = 'unreachable';
    renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: false }) });
    type('hello');
    expect(button('Send')).toBeDisabled();
    expect(screen.getByText("The cluster's permission mode could not be read.")).toBeInTheDocument();
    await click('Try again');
    expect(retrySettings).toHaveBeenCalled();
  });

  // An open chat's send names no mode, so it waits on no read of its cluster's.
  it("says nothing of a failed read on an open chat's composer", () => {
    clusterMode.current = undefined;
    settingsReadError.current = 'unreachable';
    renderComposer({ sandboxState: sandboxStateOf({ available: true }), permissionMode: 'Manual' });
    expect(screen.queryByText("The cluster's permission mode could not be read.")).toBeNull();
    expect(modeButton()).toHaveTextContent('Manual');
  });

  it("fixes the mode of a new chat's held send, which Retry resends as it is", async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
    type('hello');
    await click('Send');
    clusterMode.current = 'ReadOnly';
    view.rerender({ chatID: null, sandboxState: sandboxStateOf({ available: true }) });
    expect(modeButton()).toBeDisabled();
    expect(modeButton()).toHaveTextContent('Manual');
  });
});

describe('attachments', () => {
  const VALUES = { kind: 'File', path: '/home/me/values.yaml' };
  const CODE = { kind: 'Folder', path: '/home/me/code' };
  const HOME = { kind: 'Folder', path: '/home/me' };
  // What the host answers a pick: the attachments, and how many it could not name.
  const picked = (...attachments: { kind: string; path: string }[]) => ({ attachments, dropped: 0 });
  const chips = () =>
    within(screen.getByRole('list', { name: 'Sent with the message' }))
      .getAllByRole('listitem')
      .map((c) => c.textContent);

  // Opens the picker as the user does: off the plus button on macOS, else off its menu.
  const attach = async (item?: 'Files…' | 'Folder…') => {
    const user = userEvent.setup();
    await user.click(button('Attach files or folders'));
    if (item) await user.click(await screen.findByRole('menuitem', { name: item }));
  };
  const renderAttaching = (props: HarnessProps = {}) =>
    renderComposer({ sandboxState: sandboxStateOf({ available: true }), ...props });
  const NO_ACCESS = 'An attached folder is sent as its path alone, and gives this chat no access to it.';

  it('attaches only what the user picked, draws each as a chip, and sends its path alone', async () => {
    pickMock.mockResolvedValueOnce(picked(VALUES));
    renderAttaching({ chatID: null });
    await attach('Files…');
    expect(pickMock).toHaveBeenLastCalledWith('files');
    await waitFor(() => expect(chips()).toEqual([VALUES.path]));

    type('what is in here?');
    await click('Send');
    expect(sendMock.mock.calls[0][0].attachments).toEqual([VALUES]);
    expect(screen.queryByRole('list', { name: 'Sent with the message' })).toBeNull();
  });

  it('asks for a folder from the menu off macOS', async () => {
    pickMock.mockResolvedValueOnce(picked());
    renderAttaching();
    await attach('Folder…');
    expect(pickMock).toHaveBeenLastCalledWith('folder');
  });

  it('opens one picker for files and folders together on macOS', async () => {
    macOS.current = true;
    pickMock.mockResolvedValueOnce(picked(VALUES));
    renderAttaching();
    await attach();
    expect(pickMock).toHaveBeenLastCalledWith('filesAndFolders');
    expect(screen.queryByRole('menu')).toBeNull();
    await waitFor(() => expect(chips()).toEqual([VALUES.path]));
  });

  it('attaches nothing when the user cancels the picker', async () => {
    pickMock.mockResolvedValueOnce(picked());
    renderAttaching();
    await attach('Files…');
    await waitFor(() => expect(pickMock).toHaveBeenCalledOnce());
    expect(screen.queryByRole('list', { name: 'Sent with the message' })).toBeNull();
  });

  it('leaves out an attachment its × removes', async () => {
    const NOTES = { kind: 'File', path: '/home/me/notes.md' };
    pickMock.mockResolvedValueOnce(picked(VALUES, NOTES));
    renderAttaching();
    await attach('Files…');
    fireEvent.click(await screen.findByRole('button', { name: `Don't send ${VALUES.path}` }));
    expect(box()).toHaveFocus();
    type('and here?');
    await click('Send');
    expect(sendMock.mock.calls[0][0].attachments).toEqual([NOTES]);
  });

  it('draws a held send’s attachments with no ×, and offers no attaching until it settles', async () => {
    pickMock.mockResolvedValueOnce(picked(VALUES));
    sendMock.mockResolvedValue(dropped());
    renderAttaching();
    await attach('Files…');
    type('what is in here?');
    await click('Send');
    expect(screen.getByTestId('send-status')).toHaveTextContent('held');
    expect(screen.getByText(VALUES.path)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: `Don't send ${VALUES.path}` })).toBeNull();
    expect(button('Attach files or folders')).toBeDisabled();
  });

  it('names a refused attachment and keeps it on the draft', async () => {
    pickMock.mockResolvedValueOnce(picked(VALUES));
    const reason = 'Kubetail attaches a full path of one line, with no . or .. in it.';
    sendMock.mockResolvedValue({
      error: {
        graphQLErrors: [
          { message: reason, extensions: { code: 'KUBETAIL_CHAT_ATTACHMENT_REFUSED', path: VALUES.path } },
        ],
      },
    });
    renderAttaching();
    await attach('Files…');
    type('why?');
    await click('Send');
    expect(await screen.findByText(/cannot be attached/)).toHaveTextContent(
      `${VALUES.path} cannot be attached: ${reason} Remove it, then send again.`,
    );
    expect(screen.getByRole('button', { name: `Don't send ${VALUES.path}` })).toBeInTheDocument();
  });

  it('says how many to remove past the limit, and holds Send until they go', async () => {
    const many = Array.from({ length: 12 }, (_, i) => ({ kind: 'File', path: `/home/me/f${i}.txt` }));
    pickMock.mockResolvedValueOnce(picked(...many));
    renderAttaching();
    await attach('Files…');
    expect(
      await screen.findByText('A message carries at most 10 attachments. Remove 2 to send it.'),
    ).toBeInTheDocument();
    type('all of these?');
    expect(button('Send')).toBeDisabled();

    fireEvent.click(button(`Don't send ${many[0].path}`));
    fireEvent.click(button(`Don't send ${many[1].path}`));
    expect(screen.queryByText(/at most 10 attachments/)).toBeNull();
    expect(button('Send')).toBeEnabled();
  });

  it('says a picked path the host could not name was not attached', async () => {
    pickMock.mockResolvedValueOnce({ attachments: [VALUES], dropped: 2 });
    renderAttaching();
    await attach('Files…');
    expect(
      await screen.findByText("2 picked items weren't attached: Kubetail couldn't read them."),
    ).toBeInTheDocument();
    expect(screen.getByText(VALUES.path)).toBeInTheDocument();
  });

  // The note is the draft's: another cluster's new chat has its own, and a picker
  // that answers after the switch fills the draft it was opened for.
  it('says what a pick left out beside the draft it was picked into, wherever the picker answers', async () => {
    pickMock.mockResolvedValueOnce({ attachments: [VALUES], dropped: 1 });
    const view = renderAttaching({ chatID: null });
    await attach('Files…');
    const note = "1 picked item wasn't attached: Kubetail couldn't read it.";
    expect(await screen.findByText(note)).toBeInTheDocument();

    view.rerender({ clusterID: '2' });
    expect(screen.queryByText(note)).toBeNull();
    let answerPick!: (picked: unknown) => void;
    pickMock.mockReturnValueOnce(
      new Promise((resolve) => {
        answerPick = resolve;
      }),
    );
    await attach('Files…');
    view.rerender({ clusterID: '1' });
    await act(async () => answerPick({ attachments: [CODE], dropped: 2 }));
    expect(chips()).toEqual([VALUES.path]);
    expect(screen.getByText(note)).toBeInTheDocument();

    view.rerender({ clusterID: '2' });
    expect(chips()).toEqual([CODE.path]);
    expect(screen.getByText("2 picked items weren't attached: Kubetail couldn't read them.")).toBeInTheDocument();
    expect(screen.queryByText(note)).toBeNull();
  });

  it('opens no picker on Windows, and says why', async () => {
    windows.current = true;
    renderAttaching();
    await attach();
    expect(await screen.findByText('Attaching files and folders is not available on Windows.')).toBeInTheDocument();
    expect(screen.queryByRole('menu')).toBeNull();
    expect(pickMock).not.toHaveBeenCalled();
  });

  // An attachment is a path, which the model reads through Read's request: it needs no sandbox.
  it.each([
    ['on a machine with no sandbox', { sandboxState: sandboxStateOf({ available: false }) }],
    ['before the machine has said whether it has one', { sandboxState: sandboxStateOf() }],
    ['in a chat outside the sandbox', { sandboxState: sandboxStateOf({ available: true }), sandbox: OUTSIDE }],
  ])('attaches %s', async (_, props) => {
    pickMock.mockResolvedValueOnce(picked(CODE));
    renderComposer(props);
    await attach('Folder…');
    await waitFor(() => expect(chips()).toEqual([CODE.path]));
    expect(screen.getByText(NO_ACCESS)).toBeInTheDocument();
  });

  // Attaching grants nothing: a send carries the folder's path, wide or not, and waits on no warning.
  it('sends an attached folder as its path alone, with no grant', async () => {
    pickMock.mockResolvedValueOnce(picked(VALUES, HOME));
    renderAttaching();
    await attach('Folder…');
    await waitFor(() => expect(chips()).toEqual([VALUES.path, HOME.path]));
    expect(screen.getByText(/gives this chat no access to it/)).toBeInTheDocument();

    type('what is in here?');
    await click('Send');
    expect(sendMock).toHaveBeenCalledOnce();
    expect(sendMock.mock.calls[0][0].attachments).toEqual([VALUES, HOME]);
    expect(sendMock.mock.calls[0][0]).not.toHaveProperty('access');
  });
});

// What the dashboard shows rides a dashboard send, as its chips above the box say.
describe('the dashboard', () => {
  const PODS = { page: 'KIND' as const, label: 'Pods', apiVersion: 'v1', resource: 'pods', served: true };
  const POD = { apiVersion: 'v1', resource: 'pods', kind: 'Pod', uid: 'a1b2-c3', name: 'web-1' };
  const VIEW = { page: 'KIND', apiVersion: 'v1', resource: 'pods', namespace: 'shop', status: null, filter: '' };
  const OBJECT = { apiVersion: 'v1', resource: 'pods', uid: 'a1b2-c3' };
  const WEB_2 = { ...POD, uid: 'd4', name: 'web-2' };

  // The page the routes would write, with a pod open.
  function Shown({ object = POD }: { object?: typeof POD }) {
    useShowDashboardPage(PODS, 'shop');
    useShowDashboardObject(object);
    return null;
  }

  // An open chat is a dashboard chat unless `props` say otherwise.
  const dashboardTree = (props: Props & { replaced?: boolean } = {}, object = POD) => (
    <DashboardViewProvider>
      <Shown object={object} />
      <Harness mode="dashboard" belongsTo="Dashboard" {...props} />
    </DashboardViewProvider>
  );

  const renderDashboard = (props: Props = {}) => render(dashboardTree(props));

  const sent = async () => {
    type('what is this?');
    await click('Send');
    return sendMock.mock.calls[0][0];
  };

  it.each([
    ['a create', { chatID: null }],
    ['an open chat', { chatID: 'c1' }],
  ])('rides %s with the view and the open object', async (_, props) => {
    renderDashboard(props);
    expect(screen.getByText('Pods · shop')).toBeInTheDocument();
    expect(screen.getByText('Pod · web-1')).toBeInTheDocument();
    expect((await sent()).dashboard).toEqual({ view: VIEW, object: OBJECT });
  });

  it('sends the object alone once the view is removed', async () => {
    renderDashboard();
    fireEvent.click(button("Don't send the view"));
    expect(screen.queryByText('Pods · shop')).toBeNull();
    expect((await sent()).dashboard).toEqual({ view: null, object: OBJECT });
  });

  it('sends none with both removed', async () => {
    renderDashboard();
    fireEvent.click(button("Don't send the view"));
    fireEvent.click(button("Don't send Pod web-1"));
    expect((await sent()).dashboard).toBeNull();
  });

  it('sends the view alone once the object is removed', async () => {
    renderDashboard();
    fireEvent.click(button("Don't send Pod web-1"));
    expect((await sent()).dashboard).toEqual({ view: VIEW, object: null });
  });

  // Retry resends what the held send carried, so its chips are drawn as it left, fixed.
  it("draws a held send's chips as it left, with no ×", async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderDashboard();
    fireEvent.click(button("Don't send the view"));
    await sent();
    expect(screen.getByTestId('send-status')).toHaveTextContent('held');

    view.rerender(dashboardTree({}, WEB_2));
    expect(screen.getByText('Pod · web-1')).toBeInTheDocument();
    expect(screen.queryByText('Pod · web-2')).toBeNull();
    expect(screen.queryByText('Pods · shop')).toBeNull();
    expect(screen.queryByRole('button', { name: /^Don't send/ })).toBeNull();

    sendMock.mockResolvedValue(accepted());
    await click('Retry');
    expect(sendMock.mock.calls[1][0].dashboard).toEqual({ view: null, object: OBJECT });
  });

  it('draws the chips a send carries, with no ×, while it is in flight', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const view = renderDashboard();
    fireEvent.click(button("Don't send the view"));
    await sent();

    view.rerender(dashboardTree({}, WEB_2));
    expect(screen.getByText('Pod · web-1')).toBeInTheDocument();
    expect(screen.queryByText('Pod · web-2')).toBeNull();
    expect(screen.queryByRole('button', { name: /^Don't send/ })).toBeNull();

    await act(async () => {
      resolve(accepted());
    });
    expect(screen.getByText('Pod · web-2')).toBeInTheDocument();
  });

  // Retry resends what the held send carries, whatever the composer now knows of the chat.
  it("draws a held send's chips while the list has yet to say the chat's mode", async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderDashboard();
    await sent();
    view.rerender(dashboardTree({ belongsTo: undefined }));
    expect(screen.getByText('Pods · shop')).toBeInTheDocument();
    expect(screen.getByText('Pod · web-1')).toBeInTheDocument();
  });

  // The removals are the chat's, kept with its draft above the composer.
  it('keeps a removed chip out once the composer is drawn again', async () => {
    const view = renderDashboard();
    fireEvent.click(button("Don't send Pod web-1"));
    view.rerender(dashboardTree({ replaced: true }));
    expect(screen.queryByText('Pod · web-1')).toBeNull();
    expect((await sent()).dashboard).toEqual({ view: VIEW, object: null });
  });

  it.each([
    ['chat', { chatID: 'c1' }, { chatID: 'c2' }],
    ['new chat’s cluster', { chatID: null, clusterID: '1' }, { chatID: null, clusterID: '2' }],
  ])("keeps each %s's removed chips its own", (_, first, second) => {
    const view = renderDashboard(first);
    fireEvent.click(button("Don't send the view"));
    view.rerender(dashboardTree(second));
    expect(screen.getByText('Pods · shop')).toBeInTheDocument();
    view.rerender(dashboardTree(first));
    expect(screen.queryByText('Pods · shop')).toBeNull();
  });

  // Local-Server refuses a dashboard context into a chat of chat mode, which a link can
  // open in the sidebar.
  it('draws no chip, and sends none, into an open chat of chat mode', async () => {
    renderDashboard({ belongsTo: 'Chat' });
    expect(screen.queryByText('Pods · shop')).toBeNull();
    expect(screen.queryByText('Pod · web-1')).toBeNull();
    expect((await sent()).dashboard).toBeNull();
  });

  it('draws no chip into an open chat the list has yet to deliver', () => {
    renderDashboard({ belongsTo: undefined });
    expect(screen.queryByText('Pods · shop')).toBeNull();
  });

  it('gives the box focus when a chip goes', () => {
    renderDashboard();
    fireEvent.click(button("Don't send the view"));
    expect(box()).toHaveFocus();
  });

  it('draws no chip, and sends none, in chat mode', async () => {
    render(
      <DashboardViewProvider>
        <Shown />
        <Harness />
      </DashboardViewProvider>,
    );
    expect(screen.queryByText('Pods · shop')).toBeNull();
    expect((await sent()).dashboard).toBeNull();
  });
});
