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
import { Profiler, useSyncExternalStore } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { LogLine } from '@/lib/log-viewer';
import { createLogViewportHandle, EMPTY_LOG_VIEWPORT } from '@/lib/log-viewport';
import type { LogViewportHandle } from '@/lib/log-viewport';
import type { CallSource, LogWindow } from '@/lib/log-windows';
import type { LogsViewAction } from '@/lib/logs-view';
import { expectProseText, fakeLogWindows } from '@/test-utils';

// One seam: urql's hooks. The outbox is the real one, since what the composer draws
// is its entry, and so is the catalog it picks from.
const { sendMock, cancelMock, catalog, reexecute, clusterMode, settingsReadError, retrySettings } = vi.hoisted(() => {
  const mode: { current: string | undefined } = { current: 'Manual' };
  return {
    clusterMode: mode,
    settingsReadError: { current: null as string | null },
    retrySettings: vi.fn(),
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
// The cluster's permission mode, as Settings › Permissions gives it: Manual
// unless a test says otherwise, and unknown while undefined.
vi.mock('@/lib/permission-settings', () => ({
  usePermissionModes: () => ({
    readError: settingsReadError.current,
    retry: retrySettings,
    targets:
      clusterMode.current === undefined
        ? undefined
        : [{ target: 'Kubernetes', defaultMode: 'Manual', accounts: [{ clusterID: '1', mode: clusterMode.current }] }],
  }),
}));
vi.mock('@/lib/connectors', () => ({ CHATGPT_ID: 'chatgpt' }));
// What a turn waits on: the window's cluster, ready on a live list.
const { activeCluster } = vi.hoisted(() => ({ activeCluster: { ready: true, standing: 'ready', phase: 'live' } }));
vi.mock('@/lib/active-cluster', () => ({ useActiveCluster: () => activeCluster }));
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
    const {
      data,
      live = true,
      failed = false,
    } = catalog.current as {
      data?: { models: import('@/lib/models').Model[] };
      live?: boolean;
      failed?: boolean;
    };
    return {
      models: data?.models ?? [],
      snapshotComplete: data !== undefined,
      live: data !== undefined && live,
      failed,
    };
  },
}));
vi.mock('@/gql', () => ({
  graphql: (source: string) => ({ kind: source.includes('chatCancel') ? 'cancel' : 'send' }),
}));

const { ChatOutboxProvider, useAppendChatDraft, useChatOutbox } = await import('@/lib/chat-outbox');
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

// The providers outlive the composer, as the layout's do. `replaced` swaps the
// key, so the composer unmounts and a fresh one opens on the same chat.
function Harness({ replaced = false, ...props }: Props & { replaced?: boolean }) {
  return (
    <RightSidebarProvider mode={props.mode ?? 'chat'}>
      <LogsViewProvider>
        <ViewControls />
        <LogWindowsContext.Provider value={logWindows}>
          <ChatOutboxProvider>
            <Profiler id="composer" onRender={composerRendered}>
              <ChatComposer
                key={replaced ? 'second' : 'first'}
                chatID="c1"
                mode="chat"
                clusterID="1"
                phase="live"
                messages={TRANSCRIPT}
                onCreated={onCreated}
                sandboxDisabled={false}
                networkEnabled={false}
                permissionMode={null}
                {...props}
              />
            </Profiler>
            {/* The entry the composer writes into, which the transcript's Ask again reads. */}
            <SendStatus chatID={props.chatID ?? 'c1'} />
            <AppendDraft />
            <Resend />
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

// Asks again from a question with an edit, as the transcript's Edit does, under
// the switches the transcript saw.
function Resend() {
  const { resend } = useChatOutbox('chat', 'c1', '1');
  return (
    <button
      type="button"
      onClick={() =>
        void resend(
          'm1',
          'edited',
          { model: { providerID: 'fake', id: 'fake' }, effort: 'high' },
          { sandboxDisabled: false, networkEnabled: false, permissionMode: 'ReadOnly' },
          true,
        )
      }
    >
      Resend
    </button>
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

function renderComposer(props: Props & { replaced?: boolean } = {}) {
  const view = render(<Harness {...props} />);
  return {
    ...view,
    rerender: (next: Props & { replaced?: boolean }) => view.rerender(<Harness {...props} {...next} />),
  };
}

// An open chat's box, or a new chat's.
const box = () => screen.getByRole('textbox');
const button = (name: string) => screen.getByRole('button', { name });

const type = (text: string) => fireEvent.change(box(), { target: { value: text } });

const picker = () => screen.getByRole('button', { name: /^Model:/ });

// The line under the box saying why Send is held.
const holdLine = () => screen.getByRole('status');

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

// Clicks a model or an effort level in the open menu, which closes it.
async function clickOption(user: ReturnType<typeof userEvent.setup>, group: 'Model' | 'Effort', name: string) {
  const options = await screen.findByRole('group', { name: group });
  const option = within(options).getByRole('menuitemradio', { name });
  await (group === 'Effort' ? clickInSubmenu(option) : user.click(option));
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

// Sets what the window's cluster reads as; `ready` only at 'ready' on a live list.
const standAt = (standing: string, phase = 'live') => {
  activeCluster.standing = standing;
  activeCluster.phase = phase;
  activeCluster.ready = standing === 'ready' && phase === 'live';
};

beforeEach(() => {
  vi.clearAllMocks();
  standAt('ready');
  inWindow.current = null;
  clusterMode.current = 'Manual';
  settingsReadError.current = null;
  catalog.current = answered;
  sendMock.mockResolvedValue(accepted());
  cancelMock.mockResolvedValue({ data: { chatCancel: true } });
});

describe('ChatComposer', () => {
  const sandboxButton = () => screen.queryByRole('button', { name: /sandbox/i });

  it('draws the add-context button on a new chat and an open one', () => {
    const view = renderComposer({ chatID: null });
    expect(screen.getByRole('button', { name: 'Add context' })).toBeInTheDocument();
    view.rerender({ chatID: 'c1' });
    expect(screen.getByRole('button', { name: 'Add context' })).toBeInTheDocument();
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
    const view = renderComposer({ sandboxAvailable: true, sandboxDisabled: true });
    expect(sandboxButton()).toHaveTextContent('Outside the sandbox');
    view.rerender({ sandboxAvailable: true, sandboxDisabled: false });
    expect(sandboxButton()).toHaveTextContent('Sandbox');
    // A chat that has not started names the default it starts with, once known.
    view.rerender({ chatID: null, sandboxAvailable: true, sandboxDisabled: true });
    expect(sandboxButton()).toHaveTextContent('Outside the sandbox');
    view.rerender({ chatID: null, sandboxAvailable: true, sandboxDisabled: undefined });
    expect(sandboxButton()).toBeDisabled();

    view.rerender({ sandboxAvailable: false, sandboxDisabled: false });
    expect(sandboxButton()).toBeNull();
    view.rerender({ sandboxAvailable: undefined, sandboxDisabled: false });
    expect(sandboxButton()).toBeNull();
  });

  // A send reserves its turn under the switches as they are, so it waits for a
  // switch in flight to land.
  it('holds Send while a switch is in flight', () => {
    renderComposer({ sandboxAvailable: true, sandboxDisabled: true, switching: true });
    type('hello');
    expect(button('Send')).toBeDisabled();
    fireEvent.keyDown(box(), { key: 'Enter' });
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

  const networkButton = () => screen.queryByRole('button', { name: /^(no network|network on)$/i });

  // Outside the sandbox the switch changes nothing. Nothing turns network on from
  // here, but a chat that has it can still turn it off.
  it('draws the network switch only while an open chat in the sandbox has network on', () => {
    const view = renderComposer({ sandboxAvailable: true, networkAvailable: true });
    expect(networkButton()).toBeNull();
    view.rerender({ sandboxAvailable: true, networkAvailable: true, networkEnabled: undefined });
    expect(networkButton()).toBeNull();

    view.rerender({ sandboxAvailable: true, networkAvailable: true, networkEnabled: true });
    expect(networkButton()).toHaveTextContent('Network on');

    view.rerender({ sandboxAvailable: true, networkAvailable: true, networkEnabled: true, sandboxDisabled: true });
    expect(networkButton()).toBeNull();
    view.rerender({ sandboxAvailable: false, networkAvailable: true, networkEnabled: true });
    expect(networkButton()).toBeNull();
    view.rerender({ chatID: null, sandboxAvailable: true, networkAvailable: true, networkEnabled: true });
    expect(networkButton()).toBeNull();
  });

  // A turn outside the sandbox has the machine's network, so the chat's switch
  // says nothing about it.
  it("hides the network switch while the message's toggle runs the turn outside", async () => {
    const user = userEvent.setup();
    renderComposer({ sandboxAvailable: true, sandboxDisabled: false, networkAvailable: true, networkEnabled: true });
    expect(networkButton()).toHaveTextContent('Network on');

    await user.click(sandboxButton()!);
    await user.click(await screen.findByRole('button', { name: 'Run this message outside the sandbox' }));
    await user.click(screen.getByRole('button', { name: 'Run outside for this message' }));
    await waitFor(() => expect(networkButton()).toBeNull());
  });

  it('hands a press of the network switch to the pane', async () => {
    const onSwitchNetwork = vi.fn();
    renderComposer({ sandboxAvailable: true, networkAvailable: true, networkEnabled: true, onSwitchNetwork });
    await act(async () => {
      fireEvent.click(networkButton()!);
    });
    expect(onSwitchNetwork).toHaveBeenCalledWith(false);
  });

  // Local-Server refuses a send whose network switch differs from the chat's too.
  it('sends the network switch it shows, and holds Send until the list delivers it', async () => {
    const view = renderComposer({ sandboxAvailable: true, networkAvailable: true, networkEnabled: undefined });
    type('hello');
    expect(button('Send')).toBeDisabled();

    view.rerender({ sandboxAvailable: true, networkAvailable: true, networkEnabled: true });
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ networkEnabled: true, networkThisTurn: false });
  });

  it('says why network is unavailable only beside a switch that is on', () => {
    const view = renderComposer({ sandboxAvailable: true, networkAvailable: false, networkReason: 'pasta not found' });
    expect(screen.queryByText(/No network on this machine/)).toBeNull();

    view.rerender({
      sandboxAvailable: true,
      networkAvailable: false,
      networkReason: 'pasta not found',
      networkEnabled: true,
    });
    // Off is always allowed, so a switch left on where network is gone can still go.
    expect(networkButton()).toBeEnabled();
    expect(screen.getByText('No network on this machine: pasta not found')).toBeInTheDocument();
  });

  it('says when the network switch changed under a send, and keeps the draft', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_NETWORK_CHANGED'));
    renderComposer({ sandboxAvailable: true, networkAvailable: true });
    type('hello');
    await click('Send');
    expect(screen.getByText("This chat's network switch changed. Check it, then send again.")).toBeInTheDocument();
    expect(box()).toHaveValue('hello');
  });

  it('says when the permission mode changed under a send, and keeps the draft', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_PERMISSION_MODE_CHANGED'));
    renderComposer({ sandboxAvailable: true });
    type('hello');
    await click('Send');
    expect(screen.getByText("This chat's permission mode changed. Check it, then send again.")).toBeInTheDocument();
    expect(box()).toHaveValue('hello');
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

  it('does not send an empty message', async () => {
    renderComposer();
    type('   ');
    expect(button('Send')).toBeDisabled();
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

  // A turn needs a record that is ready, not one the URL names before it arrives.
  it('holds Send until the record is ready, keeping the draft', () => {
    standAt('connecting');
    const view = renderComposer();
    type('a question');
    expect(button('Send')).toBeDisabled();
    expect(holdLine()).toHaveTextContent('Waiting for this cluster…');

    standAt('disabled');
    view.rerender({});
    expect(button('Send')).toBeDisabled();
    expect(box()).toHaveValue('a question');

    standAt('ready');
    view.rerender({});
    expect(button('Send')).toBeEnabled();
    expect(holdLine()).toBeEmptyDOMElement();
  });

  // An open chat belongs to its cluster, so the words name it and offer no other.
  it.each([
    { standing: 'disabled', reason: 'This cluster is disabled' },
    { standing: 'context-gone', reason: 'This cluster isn’t in your kubeconfig' },
    { standing: 'not-from-kubeconfig', reason: 'This cluster isn’t in your kubeconfig' },
    { standing: 'unreadable', reason: 'Kubetail can’t read this cluster’s settings' },
  ])('says why an open chat at $standing holds Send, with and without a draft', ({ standing, reason }) => {
    standAt(standing);
    renderComposer();
    expect(box()).toHaveAttribute('placeholder', reason);
    expect(holdLine()).toBeEmptyDOMElement();

    type('hello');
    expect(button('Send')).toBeDisabled();
    expect(holdLine()).toHaveTextContent(reason);
    expect(box()).toHaveAccessibleDescription(reason);
  });

  // A new chat on a cluster reported unreadable before its record arrived has no id.
  it('says an unreadable cluster with no record yet cannot be read', () => {
    standAt('unreadable');
    renderComposer({ chatID: null, clusterID: undefined });
    expect(box()).toHaveAttribute(
      'placeholder',
      'Kubetail can’t read this cluster’s settings. Pick another to start a chat',
    );
  });

  // What the cluster and the catalog say needs no last answer, so it is said while
  // the messages are still on their way; only the pick waits for them.
  it.each([
    { what: 'a disabled cluster', set: () => standAt('disabled'), reason: 'This cluster is disabled' },
    {
      what: 'an empty catalog',
      set: () => {
        catalog.current = { fetching: false, data: { models: [] } };
      },
      reason: 'Connect ChatGPT, or set an API key and restart Kubetail',
    },
    {
      what: 'a failed models watch',
      set: () => {
        catalog.current = { failed: true };
      },
      reason: 'The models could not be read',
    },
    { what: 'nothing yet', set: () => {}, reason: 'Reply' },
  ])('says what $what holds before the messages answer', ({ set, reason }) => {
    set();
    renderComposer({ phase: 'connecting' });
    expect(box()).toHaveAttribute('placeholder', reason);
  });

  // A held record says what the cluster was: another window may have enabled it since.
  it('only waits for a cluster the list holds through a reconnect', () => {
    standAt('disabled', 'reconnecting');
    renderComposer();
    type('hello');
    expect(button('Send')).toBeDisabled();
    expect(holdLine()).toHaveTextContent('Waiting for this cluster…');
  });

  // A send that cannot run on the cluster says so before a pick it cannot run on.
  it('names the cluster before the pick', () => {
    standAt('disabled');
    catalog.current = { fetching: false, data: { models: [] } };
    renderComposer();
    expect(box()).toHaveAttribute('placeholder', 'This cluster is disabled');
  });

  // The new chat's draft is filed under the window's cluster, which may yet prove absent.
  it.each([
    { standing: 'connecting', placeholder: 'Waiting for this cluster…' },
    { standing: 'disabled', placeholder: 'This cluster is disabled. Pick another to start a chat' },
    { standing: 'context-gone', placeholder: 'This cluster isn’t in your kubeconfig. Pick another to start a chat' },
  ])('takes no text in a new chat at $standing, and says why', ({ standing, placeholder }) => {
    standAt(standing);
    renderComposer({ chatID: null });
    const empty = screen.getByPlaceholderText(placeholder);
    expect(empty).toHaveAttribute('readonly');
    expect(button('Send')).toBeDisabled();
  });

  it.each(['connecting', 'disabled', 'unreadable', 'gone'])('stops a running turn at %s', async (standing) => {
    standAt(standing);
    renderComposer({ messages: landed('Streaming') });
    await click('Cancel');
    expect(cancelMock).toHaveBeenCalledWith({ chatID: 'c1' });
  });

  it('keeps Discard for a held send and gates Retry on the record', async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer();
    type('hello');
    await click('Send');

    standAt('disabled');
    view.rerender({});
    expect(button('Retry')).toBeDisabled();

    standAt('ready');
    view.rerender({});
    sendMock.mockResolvedValue(accepted());
    await click('Retry');
    expect(sendMock).toHaveBeenCalledTimes(2);
    expect(sendMock.mock.calls[1][0]).toEqual(sendMock.mock.calls[0][0]);
  });

  it('drops a held send while the record is not ready', async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer();
    type('hello');
    await click('Send');

    standAt('disabled');
    view.rerender({});
    // Retry waits on the cluster too, so the line says why.
    expect(holdLine()).toHaveTextContent('This cluster is disabled');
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
    expect(button('Send')).toBeDisabled();

    view.rerender({ clusterID: '1', phase: 'live' });
    expect(box()).not.toHaveAttribute('readonly');
    expect(picker()).toBeInTheDocument();
  });

  // The placeholders that say why nothing can be sent keep their place over the prompt.
  it('says how it can help while no other placeholder applies', () => {
    const view = renderComposer({ chatID: null });
    expect(screen.getByRole('textbox')).toHaveAttribute('placeholder', 'How can I help?');

    view.rerender({ clusterID: undefined });
    expect(screen.getByRole('textbox')).toHaveAttribute('placeholder', 'Pick a cluster to start a chat');
  });

  it('draws a new chat’s box one line high when asked, with the add-context button before the text', () => {
    const view = renderComposer({ chatID: null });
    const addContextFirst = () =>
      Boolean(
        screen.getByRole('button', { name: 'Add context' }).compareDocumentPosition(screen.getByRole('textbox')) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      );
    expect(addContextFirst()).toBe(false);
    // 123px empty: an 84px text area over a 37px toolbar.
    expect(screen.getByRole('textbox')).toHaveClass('min-h-21');
    expect(screen.getByRole('button', { name: 'Add context' }).parentElement).toHaveClass('h-9.25');

    view.rerender({ oneLine: true });
    expect(addContextFirst()).toBe(true);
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

  // Local-Server refuses a send whose switch differs from the chat's, so the send
  // says which one the composer showed.
  it('sends the switch it shows', async () => {
    renderComposer({ sandboxAvailable: true, sandboxDisabled: true });
    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandboxDisabled: true });
  });

  it('holds Send for an open chat until the list delivers its switch', () => {
    renderComposer({ sandboxAvailable: true, sandboxDisabled: undefined });
    type('hello');
    expect(button('Send')).toBeDisabled();
  });

  // A create names the default it shows, which Local-Server checks against the
  // one it copies.
  it('starts a chat with the default it shows, once it knows it', async () => {
    const view = renderComposer({ chatID: null, sandboxDisabled: undefined });
    type('hello');
    expect(button('Send')).toBeDisabled();

    view.rerender({ chatID: null, sandboxDisabled: true });
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandboxDisabled: true, networkEnabled: false });
  });

  it('says when the default changed under a create', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_SANDBOX_CHANGED'));
    renderComposer({ chatID: null, sandboxAvailable: true });
    type('hello');
    await click('Send');
    expect(
      screen.getByText('The sandbox default for new chats changed. Check it, then send again.'),
    ).toBeInTheDocument();
  });

  // The message's toggle rides the next send alone, set from the popup behind
  // its dialog.
  it("sends the message's toggle, then clears it", async () => {
    const user = userEvent.setup();
    renderComposer({ sandboxAvailable: true, sandboxDisabled: false });
    await user.click(sandboxButton()!);
    await user.click(await screen.findByRole('button', { name: 'Run this message outside the sandbox' }));
    await user.click(screen.getByRole('button', { name: 'Run outside for this message' }));
    await user.keyboard('{Escape}');
    await waitFor(() =>
      expect(screen.getAllByRole('button', { name: /sandbox|this message/i })[0]).toHaveTextContent(
        'Outside for this message',
      ),
    );

    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandboxDisabledThisTurn: true, networkThisTurn: false });
    await waitFor(() => expect(screen.getAllByRole('button', { name: /sandbox/i })[0]).toHaveTextContent('Sandbox'));
  });

  // The popup hides the toggle while the chat runs outside, so a switch back
  // inside must not bring it back armed.
  it("clears the message's toggle when the chat's switch is pressed", async () => {
    const user = userEvent.setup();
    const onSwitchSandbox = vi.fn();
    const view = renderComposer({ sandboxAvailable: true, sandboxDisabled: false, onSwitchSandbox });
    await user.click(sandboxButton()!);
    await user.click(await screen.findByRole('button', { name: 'Run this message outside the sandbox' }));
    await user.click(screen.getByRole('button', { name: 'Run outside for this message' }));
    await user.click(await screen.findByRole('button', { name: 'Sandboxed' }));
    await user.click(screen.getByRole('button', { name: 'Run outside the sandbox' }));
    expect(onSwitchSandbox).toHaveBeenCalledWith(true);

    view.rerender({ sandboxAvailable: true, sandboxDisabled: true, onSwitchSandbox });
    view.rerender({ sandboxAvailable: true, sandboxDisabled: false, onSwitchSandbox });
    await user.keyboard('{Escape}');
    await waitFor(() => expect(screen.getAllByRole('button', { name: /sandbox/i })[0]).toHaveTextContent('Sandbox'));
    type('hello');
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandboxDisabledThisTurn: false });
  });

  // Retry resends the held send as it left, so its toggle is shown and fixed.
  it("holds the message's toggle with a held send", async () => {
    const user = userEvent.setup();
    sendMock.mockResolvedValue(dropped());
    renderComposer({ sandboxAvailable: true, sandboxDisabled: false });
    await user.click(sandboxButton()!);
    await user.click(await screen.findByRole('button', { name: 'Run this message outside the sandbox' }));
    await user.click(screen.getByRole('button', { name: 'Run outside for this message' }));
    await user.keyboard('{Escape}');
    type('hello');
    await click('Send');
    expect(button('Retry')).toBeInTheDocument();

    await user.click(screen.getAllByRole('button', { name: /this message/i })[0]);
    expect(await screen.findByRole('button', { name: 'Keep this message in the sandbox' })).toBeDisabled();
  });

  // Retry resends the held send under the cluster and default it left with,
  // so that is what the composer draws, whatever the window shows by now.
  it("draws a held send's sandbox as it left", async () => {
    sendMock.mockResolvedValue(dropped());
    const view = renderComposer({ chatID: null, sandboxAvailable: true, sandboxDisabled: true });
    type('hello');
    await click('Send');
    expect(button('Retry')).toBeInTheDocument();

    view.rerender({ chatID: null, sandboxAvailable: true, sandboxDisabled: false });
    expect(sandboxButton()).toHaveTextContent('Outside the sandbox');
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
    renderComposer({ chatID: null, sandboxAvailable: undefined, sandboxDisabled: true });
    expect(sandboxButton()).toHaveTextContent('Outside the sandbox');
  });

  it('says when the switch changed under a send, and keeps the draft', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_SANDBOX_CHANGED'));
    renderComposer({ sandboxAvailable: true });
    type('hello');
    await click('Send');
    expect(screen.getByText("This chat's sandbox switch changed. Check it, then send again.")).toBeInTheDocument();
    expect(box()).toHaveValue('hello');
    expect(button('Send')).toBeEnabled();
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
    expect(button('Send')).toBeDisabled();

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

  // A catalog held through a reconnect may list a model another window's change took away.
  it('holds Send while the catalog is reconnecting, and keeps its pick on show', async () => {
    catalog.current = { fetching: false, data: { models: [fake] } };
    const view = renderComposer();
    type('hello');
    expect(button('Send')).toBeEnabled();

    catalog.current = { fetching: false, data: { models: [fake] }, live: false };
    view.rerender({ replaced: true });
    expect(picker()).toHaveAccessibleName('Model: Fake model, effort: high');
    expect(button('Send')).toBeDisabled();
    expect(holdLine()).toHaveTextContent('Waiting for the models…');

    catalog.current = { fetching: false, data: { models: [fake] } };
    view.rerender({ replaced: true });
    expect(button('Send')).toBeEnabled();
  });

  const EFFORT_GONE = 'This model no longer offers this effort. Pick another effort';
  const NO_EFFORTS = 'This model no longer offers effort levels. Pick it again';
  const MODEL_GONE = 'This model is unavailable. Pick another model';

  // Local-Server refuses a send whose model no longer offers its effort, and another
  // level would cost another amount, so the pick stays and Send waits for a new one.
  it('holds Send while the live catalog no longer offers the picked effort', async () => {
    const user = userEvent.setup();
    catalog.current = { fetching: false, data: { models: [fake] } };
    const view = renderComposer();
    await pickOption(user, 'Effort', 'low');
    type('hello');
    expect(button('Send')).toBeEnabled();

    catalog.current = { fetching: false, data: { models: [{ ...fake, efforts: ['high'] }] } };
    view.rerender({ replaced: true });
    expect(picker()).toHaveAccessibleName('Model: Fake model, effort: low, unavailable');
    expect(button('Send')).toBeDisabled();
    expect(box()).toHaveAttribute('placeholder', EFFORT_GONE);
    // The draft hides the placeholder, so the line under the box says it.
    expect(holdLine()).toHaveTextContent(EFFORT_GONE);

    await pickOption(user, 'Effort', 'high');
    expect(button('Send')).toBeEnabled();
    expect(holdLine()).toBeEmptyDOMElement();
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ modelID: 'fake', effort: 'high' });
  });

  // The model lists no levels to pick from, so picking it again is how the user
  // takes the pick back, though it is the only model.
  it('holds Send under a draft once the model lists no efforts, until it is picked again', async () => {
    const user = userEvent.setup();
    catalog.current = { fetching: false, data: { models: [fake] } };
    const view = renderComposer();
    await pickOption(user, 'Effort', 'low');
    type('hello');

    catalog.current = { fetching: false, data: { models: [{ ...fake, efforts: [], defaultEffort: '' }] } };
    view.rerender({});
    expect(picker()).toHaveAccessibleName('Model: Fake model, effort: low, unavailable');
    expect(button('Send')).toBeDisabled();
    expect(holdLine()).toHaveTextContent(NO_EFFORTS);

    await pickOption(user, 'Model', 'Fake model');
    expect(picker()).toHaveAccessibleName('Model: Fake model');
    expect(button('Send')).toBeEnabled();
    await click('Send');
    expect(sendMock.mock.calls[0][0]).toMatchObject({ modelID: 'fake', effort: '' });
  });

  // No action in a session stores a pick the list lacks, so the state is set
  // directly: a pick made under one catalog, then a composer mounted under another.
  // The guard is what makes the composer correct whatever the outbox holds.
  describe('a stored pick the catalog no longer has', () => {
    const picked = async (view: ReturnType<typeof renderComposer>) => {
      const user = userEvent.setup();
      await pickOption(user, 'Model', 'Plain model');
      expect(screen.getByTestId('pick')).toHaveTextContent('plain');
      return view;
    };

    // Erasing the draft writes nothing either: the pick stays the user's to change.
    it('stays, unavailable, holding Send with and without a draft until picked again', async () => {
      const user = userEvent.setup();
      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      const view = await picked(renderComposer());
      type('hello');

      catalog.current = { fetching: false, data: { models: [fake] } };
      view.rerender({ replaced: true });
      expect(picker()).toHaveAccessibleName('Model: plain, unavailable');
      expect(button('Send')).toBeDisabled();
      expect(holdLine()).toHaveTextContent(MODEL_GONE);

      type('');
      expect(screen.getByTestId('pick')).toHaveTextContent('plain');
      expect(box()).toHaveAttribute('placeholder', MODEL_GONE);

      await pickOption(user, 'Model', 'Fake model');
      type('hello');
      expect(button('Send')).toBeEnabled();
      await click('Send');
      expect(sendMock.mock.calls[0][0]).toMatchObject({ providerID: 'fake', modelID: 'fake', effort: 'high' });
    });

    it('is left alone while the catalog is reconnecting', async () => {
      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      const view = await picked(renderComposer());

      catalog.current = { fetching: false, data: { models: [fake] }, live: false };
      view.rerender({ replaced: true });
      expect(screen.getByTestId('pick')).toHaveTextContent('plain');

      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      view.rerender({ replaced: true });
      expect(screen.getByTestId('pick')).toHaveTextContent('plain');
    });

    it('leaves Send disabled and the pick alone with nothing to seed', async () => {
      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      const view = await picked(renderComposer());

      catalog.current = { fetching: false, data: { models: [] } };
      view.rerender({ replaced: true });
      type('hello');

      expect(button('Send')).toBeDisabled();
      expect(picker()).toHaveAccessibleName('Model: plain, unavailable');
      expect(screen.getByTestId('pick')).toHaveTextContent('plain');
    });

    // Retry resends the pick the send left with, so nothing asks for another.
    it('retries a held send with the model it holds, asking for no other', async () => {
      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      const view = await picked(renderComposer());
      sendMock.mockResolvedValue(dropped());
      type('hello');
      await click('Send');

      catalog.current = { fetching: false, data: { models: [fake] } };
      view.rerender({ replaced: true });
      expect(holdLine()).toBeEmptyDOMElement();
      expect(box()).toHaveAttribute('placeholder', 'Reply');
      sendMock.mockResolvedValue(accepted());
      await click('Retry');

      expect(sendMock).toHaveBeenCalledTimes(2);
      expect(sendMock.mock.calls[1][0]).toEqual(sendMock.mock.calls[0][0]);
      expect(sendMock.mock.calls[1][0]).toMatchObject({ modelID: 'plain' });
    });
  });

  // A chat starts on its last answer as it ran: a catalog that dropped its model or
  // its effort leaves the pick where it was and holds Send, never moving it unasked.
  describe("a last answer's pick the catalog dropped", () => {
    it.each([
      {
        what: 'model',
        lastAnswer: { provider: plain.provider, model: 'plain', effort: '' },
        name: 'Model: plain, unavailable',
        reason: MODEL_GONE,
        menu: 'Model' as const,
        option: 'Fake model',
      },
      {
        what: 'unleveled effort',
        lastAnswer: { provider: fake.provider, model: 'fake', effort: '' },
        name: 'Model: Fake model, unavailable',
        reason: 'This model now offers effort levels. Pick one',
        menu: 'Effort' as const,
        option: 'low',
      },
      {
        what: 'effort',
        lastAnswer: { provider: fake.provider, model: 'fake', effort: 'medium' },
        name: 'Model: Fake model, effort: medium, unavailable',
        reason: EFFORT_GONE,
        menu: 'Effort' as const,
        option: 'low',
      },
    ])(
      'stays on its $what, holding Send with and without a draft',
      async ({ lastAnswer, name, reason, menu, option }) => {
        catalog.current = { fetching: false, data: { models: [fake] } };
        renderComposer({ lastAnswer });
        expect(picker()).toHaveAccessibleName(name);
        expect(box()).toHaveAttribute('placeholder', reason);
        expect(holdLine()).toBeEmptyDOMElement();

        type('hello');
        expect(button('Send')).toBeDisabled();
        expect(holdLine()).toHaveTextContent(reason);

        await pickOption(userEvent.setup(), menu, option);
        expect(button('Send')).toBeEnabled();
        expect(holdLine()).toBeEmptyDOMElement();
      },
    );

    // The draft was typed for the effort on show, so dropping it moves nothing.
    it('holds Send under a draft typed without touching the picker', () => {
      const lastAnswer = { provider: fake.provider, model: 'fake', effort: 'low' };
      catalog.current = { fetching: false, data: { models: [fake] } };
      const view = renderComposer({ lastAnswer });
      type('hello');
      expect(button('Send')).toBeEnabled();

      catalog.current = { fetching: false, data: { models: [{ ...fake, efforts: ['high'] }] } };
      view.rerender({});
      expect(picker()).toHaveAccessibleName('Model: Fake model, effort: low, unavailable');
      expect(button('Send')).toBeDisabled();
      expect(holdLine()).toHaveTextContent(EFFORT_GONE);
    });
  });

  // Only the user's pick is stored, so until there is one the picker shows the seed,
  // which follows its source, and Send sends what the picker shows.
  describe('a draft typed under the seed', () => {
    it("shows and sends a new chat's next first model once its provider leaves", async () => {
      catalog.current = { fetching: false, data: { models: [opus, fake] } };
      const view = renderComposer({ chatID: null });
      type('hello');
      catalog.current = { fetching: false, data: { models: [fake] } };
      view.rerender({});
      expect(picker()).toHaveAccessibleName('Model: Fake model, effort: high');
      await click('Send');
      expect(sendMock.mock.calls[0][0]).toMatchObject({ modelID: 'fake', effort: 'high' });
    });

    it("follows an open chat's last answer to another model", async () => {
      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      const view = renderComposer({ lastAnswer: { provider: fake.provider, model: 'fake', effort: 'low' } });
      type('hello');
      view.rerender({ lastAnswer: { provider: plain.provider, model: 'plain', effort: '' } });
      expect(picker()).toHaveAccessibleName('Model: Plain model');
      await click('Send');
      expect(sendMock.mock.calls[0][0]).toMatchObject({ modelID: 'plain', effort: '' });
    });

    // Picking the model on show makes it the user's, so it no longer follows.
    it('stays once the model on show is picked again', async () => {
      catalog.current = { fetching: false, data: { models: [fake, plain] } };
      const view = renderComposer({ lastAnswer: { provider: fake.provider, model: 'fake', effort: 'low' } });
      await pickOption(userEvent.setup(), 'Model', 'Fake model');
      view.rerender({ lastAnswer: { provider: plain.provider, model: 'plain', effort: '' } });
      expect(picker()).toHaveAccessibleName('Model: Fake model, effort: low');
    });
  });

  // The last answer is the seed whatever the catalog holds, and before it answers.
  it("shows an open chat's last answer through an empty or unanswered catalog", () => {
    catalog.current = {};
    const view = renderComposer({ lastAnswer: { provider: fake.provider, model: 'fake', effort: 'low' } });
    expect(picker()).toHaveAccessibleName('Model: fake');
    expect(box()).toHaveAttribute('placeholder', 'Waiting for the models…');

    catalog.current = { fetching: false, data: { models: [] } };
    view.rerender({});
    expect(picker()).toHaveAccessibleName('Model: fake, unavailable');
    type('hello');
    expect(button('Send')).toBeDisabled();
  });

  // A watch that failed before its first frame holds no catalog to wait on.
  it('says the models could not be read when the watch failed', () => {
    catalog.current = { failed: true };
    renderComposer();
    expect(box()).toHaveAttribute('placeholder', 'The models could not be read');
    type('hello');
    expect(holdLine()).toHaveTextContent('The models could not be read');
  });

  // A screen reader announces a live region's change, not its arrival: the line is
  // there before its first reason and keeps its node as the reason changes.
  it('keeps the line under the box mounted as its reason comes and changes', () => {
    catalog.current = { fetching: false, data: { models: [fake] } };
    const view = renderComposer({ lastAnswer: { provider: fake.provider, model: 'fake', effort: 'low' } });
    type('hello');
    const line = holdLine();
    expect(line).toBeEmptyDOMElement();
    expect(box()).not.toHaveAttribute('aria-describedby');

    catalog.current = { fetching: false, data: { models: [{ ...fake, efforts: ['high'] }] } };
    view.rerender({});
    expect(holdLine()).toBe(line);
    expect(line).toHaveTextContent(EFFORT_GONE);
    expect(box()).toHaveAccessibleDescription(EFFORT_GONE);

    catalog.current = { fetching: false, data: { models: [plain] } };
    view.rerender({});
    expect(holdLine()).toBe(line);
    expect(line).toHaveTextContent(MODEL_GONE);
  });

  // A catalog held through a reconnect may be the setup's last state, so it asks the
  // user for nothing, though Send still says why it waits.
  it('gives no setup instructions while the catalog reconnects, and says Send waits', () => {
    catalog.current = { fetching: false, data: { models: [] } };
    const view = renderComposer();
    expect(box()).toHaveAttribute('placeholder', 'Connect ChatGPT, or set an API key and restart Kubetail');

    catalog.current = { fetching: false, data: { models: [] }, live: false };
    view.rerender({});
    expect(box()).toHaveAttribute('placeholder', 'Waiting for the models…');
    type('hello');
    expect(button('Send')).toBeDisabled();
    expect(holdLine()).toHaveTextContent('Waiting for the models…');
    expect(screen.queryByText(/Connect ChatGPT/)).toBeNull();
  });

  // An empty catalog means no key is set and no local daemon answered at startup,
  // and the box says so — both, and the restart, since discovery does not run again.
  it('says what would fill the catalog when it is empty', () => {
    catalog.current = { fetching: false, data: { models: [] } };
    renderComposer();

    const textarea = screen.getByRole('textbox');
    expect(textarea).toHaveAttribute('placeholder', 'Connect ChatGPT, or set an API key and restart Kubetail');
    fireEvent.change(textarea, { target: { value: 'hello' } });
    expect(button('Send')).toBeDisabled();
    expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull();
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

  const DISCONNECTED = 'ChatGPT isn’t connected. Connect it in Settings, or pick another model';

  // Disconnected, the plan lists no models: the pick stays, so a send never moves
  // to another provider unasked, and it is the pick again once the plan returns.
  const pickSol = async (user: ReturnType<typeof userEvent.setup>) => {
    await openPicker(user);
    await browse(user, 'ChatGPT plan');
    await clickOption(user, 'Model', 'GPT-6.1 Sol');
  };

  it('keeps its pick while the plan lists nothing, and Send shut', async () => {
    catalog.current = { fetching: false, data: { models: [fake, sol] } };
    const view = renderComposer();
    await pickSol(userEvent.setup());

    catalog.current = { fetching: false, data: { models: [fake] } };
    view.rerender({ replaced: true });
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'hello' } });

    expect(screen.getByTestId('pick')).toHaveTextContent('gpt-6.1-sol');
    expect(picker()).toHaveAccessibleName('Model: gpt-6.1-sol, unavailable');
    expect(button('Send')).toBeDisabled();
    expect(box()).toHaveAttribute('placeholder', DISCONNECTED);
    expect(holdLine()).toHaveTextContent(DISCONNECTED);

    catalog.current = { fetching: false, data: { models: [fake, sol] } };
    view.rerender({ replaced: true });
    expect(picker()).toHaveAccessibleName('Model: GPT-6.1 Sol');
    expect(button('Send')).toBeEnabled();
  });

  it('says only that Send waits while the catalog reconnects', async () => {
    catalog.current = { fetching: false, data: { models: [fake, sol] } };
    const view = renderComposer();
    await pickSol(userEvent.setup());
    type('hello');

    catalog.current = { fetching: false, data: { models: [fake] }, live: false };
    view.rerender({ replaced: true });
    expect(button('Send')).toBeDisabled();
    expect(holdLine()).toHaveTextContent('Waiting for the models…');
  });

  it('lets another model be picked while the plan lists nothing', async () => {
    const user = userEvent.setup();
    catalog.current = { fetching: false, data: { models: [fake, sol] } };
    const view = renderComposer();
    await pickSol(user);
    catalog.current = { fetching: false, data: { models: [fake] } };
    view.rerender({ replaced: true });

    await pickOption(user, 'Model', 'Fake model');

    expect(screen.getByTestId('pick')).toHaveTextContent('fake');
  });

  it('says only that the model is unavailable for another provider', async () => {
    catalog.current = { fetching: false, data: { models: [fake, opus] } };
    const view = renderComposer();
    const user = userEvent.setup();
    await openPicker(user);
    await browse(user, 'Anthropic');
    await clickOption(user, 'Model', 'Opus 5');
    catalog.current = { fetching: false, data: { models: [fake] } };
    view.rerender({ replaced: true });

    expect(screen.getByRole('textbox')).toHaveAttribute('placeholder', 'This model is unavailable. Pick another model');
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
    const view = renderComposer({ sandboxAvailable: true });
    expect(modeButton()).toHaveTextContent('Manual');
    view.rerender({ sandboxAvailable: false });
    expect(modeButton()).toBeNull();
  });

  it("sends the chat's mode as the list watch has it", async () => {
    renderComposer({ sandboxAvailable: true, permissionMode: 'ReadOnly' });
    type('hello');
    await click('Send');
    expect(sendMock).toHaveBeenCalledWith(expect.objectContaining({ chatID: 'c1', permissionMode: 'ReadOnly' }));
  });

  it('holds Send until the list delivers the mode', () => {
    renderComposer({ permissionMode: undefined });
    type('hello');
    expect(button('Send')).toBeDisabled();
  });

  it("sets an open chat's mode, and holds the button while a set is in flight", async () => {
    const user = userEvent.setup();
    const onSwitchPermissionMode = vi.fn();
    const view = renderComposer({ sandboxAvailable: true, onSwitchPermissionMode });
    await user.click(modeButton()!);
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
    expect(onSwitchPermissionMode).toHaveBeenCalledWith('ReadOnly');

    view.rerender({ sandboxAvailable: true, onSwitchPermissionMode, switching: true });
    expect(modeButton()).toBeDisabled();
  });

  // A chat not yet started holds the pick in its outbox entry, and its first
  // send creates the chat with it.
  it("sends a new chat's pick with the send that creates it", async () => {
    const user = userEvent.setup();
    const onSwitchPermissionMode = vi.fn();
    renderComposer({ chatID: null, sandboxAvailable: true, onSwitchPermissionMode });
    await user.click(modeButton()!);
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
    expect(onSwitchPermissionMode).not.toHaveBeenCalled();
    expect(modeButton()).toHaveTextContent('Read-only');

    type('hello');
    await click('Send');
    expect(sendMock).toHaveBeenCalledWith(expect.objectContaining({ chatID: null, permissionMode: 'ReadOnly' }));
  });

  // The Local Server refuses a create looser than the cluster, which can have
  // tightened since the pick: the send names the mode the menu draws.
  it("sends a new chat's pick no looser than its cluster's mode now", async () => {
    const user = userEvent.setup();
    clusterMode.current = 'Auto';
    const view = renderComposer({ chatID: null, sandboxAvailable: true });
    await user.click(modeButton()!);
    await user.click(await screen.findByRole('button', { name: /^Manual/ }));
    expect(modeButton()).toHaveTextContent('Manual');

    clusterMode.current = 'ReadOnly';
    view.rerender({ chatID: null, sandboxAvailable: true });
    expect(modeButton()).toHaveTextContent('Read-only');
    type('hello');
    await click('Send');
    expect(sendMock).toHaveBeenCalledWith(expect.objectContaining({ chatID: null, permissionMode: 'ReadOnly' }));
  });

  it("holds a new chat's send with a pick until its cluster's mode is known", async () => {
    const user = userEvent.setup();
    const view = renderComposer({ chatID: null, sandboxAvailable: true });
    await user.click(modeButton()!);
    await user.click(await screen.findByRole('button', { name: /^Read-only/ }));

    clusterMode.current = undefined;
    view.rerender({ chatID: null, sandboxAvailable: true });
    type('hello');
    expect(button('Send')).toBeDisabled();
  });

  // The send's answer clears the new chat's pick, so a pick made meanwhile would be lost.
  it("holds the button while a new chat's send is in flight", async () => {
    sendMock.mockReturnValue(new Promise(() => {}));
    renderComposer({ chatID: null, sandboxAvailable: true });
    type('hello');
    await click('Send');
    expect(modeButton()).toBeDisabled();
  });

  // Modes decide only what sandboxed commands send.
  it('hides the mode while the chat or the message runs outside the sandbox', async () => {
    const user = userEvent.setup();
    const view = renderComposer({ sandboxAvailable: true, sandboxDisabled: true });
    expect(modeButton()).toBeNull();

    view.rerender({ sandboxAvailable: true, sandboxDisabled: false });
    expect(modeButton()).not.toBeNull();
    await user.click(screen.getByRole('button', { name: /sandbox/i }));
    await user.click(await screen.findByRole('button', { name: 'Run this message outside the sandbox' }));
    await user.click(screen.getByRole('button', { name: 'Run outside for this message' }));
    expect(modeButton()).toBeNull();
  });

  // A resend names no mode: Local-Server decides each action under the chat's
  // mode as it is then.
  it("draws the chat's mode now over a held Edit's", async () => {
    sendMock.mockResolvedValue(dropped());
    renderComposer({ sandboxAvailable: true, permissionMode: null });
    await click('Resend');
    expect(screen.getByTestId('send-status')).toHaveTextContent('held');
    expect(modeButton()).toHaveTextContent('Manual');
  });

  // A new chat's pick waits on its cluster's mode, so its Send does too.
  it("says the cluster's mode could not be read, and reads it again", async () => {
    clusterMode.current = undefined;
    settingsReadError.current = 'unreachable';
    renderComposer({ chatID: null, sandboxAvailable: true });
    expect(screen.getByText("The cluster's permission mode could not be read.")).toBeInTheDocument();
    await click('Try again');
    expect(retrySettings).toHaveBeenCalled();
  });

  // The pick outlives the composer, and the menu is drawn only in the sandbox, so
  // the read Send waits on says how to recover wherever the sandbox stands.
  it.each([undefined, false])(
    "keeps a new chat's pick across a remount, and offers the failed read again while the sandbox is %s",
    async (sandboxAvailable) => {
      const user = userEvent.setup();
      const view = renderComposer({ chatID: null, sandboxAvailable: true });
      await user.click(modeButton()!);
      await user.click(await screen.findByRole('button', { name: /^Read-only/ }));
      type('hello');

      clusterMode.current = undefined;
      settingsReadError.current = 'unreachable';
      view.rerender({ chatID: null, sandboxAvailable, replaced: true });
      expect(box()).toHaveValue('hello');
      expect(button('Send')).toBeDisabled();
      expect(screen.getByText("The cluster's permission mode could not be read.")).toBeInTheDocument();
      await click('Try again');
      expect(retrySettings).toHaveBeenCalled();

      clusterMode.current = 'Manual';
      settingsReadError.current = null;
      view.rerender({ chatID: null, sandboxAvailable, replaced: true });
      expect(screen.queryByText("The cluster's permission mode could not be read.")).toBeNull();
      await click('Send');
      expect(sendMock).toHaveBeenCalledWith(expect.objectContaining({ chatID: null, permissionMode: 'ReadOnly' }));
    },
  );

  // A chat that follows its cluster waits on nothing the menu would show.
  it('says nothing of a failed read outside the sandbox while no pick waits on it', () => {
    clusterMode.current = undefined;
    settingsReadError.current = 'unreachable';
    renderComposer({ chatID: null, sandboxAvailable: false });
    expect(screen.queryByText("The cluster's permission mode could not be read.")).toBeNull();
  });

  it('fixes the mode of a held send, which Retry resends as it is', async () => {
    sendMock.mockResolvedValue(dropped());
    renderComposer({ sandboxAvailable: true, permissionMode: 'ReadOnly' });
    type('hello');
    await click('Send');
    expect(modeButton()).toBeDisabled();
    expect(modeButton()).toHaveTextContent('Read-only');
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
