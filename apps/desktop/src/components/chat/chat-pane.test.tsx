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

import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const { useChatsMock, useChatMessagesMock } = vi.hoisted(() => ({
  useChatsMock: vi.fn(),
  useChatMessagesMock: vi.fn(),
}));
vi.mock('@/lib/chats', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/chats')>()),
  useChats: useChatsMock,
  useChatMessages: useChatMessagesMock,
}));

// The window's cluster, with the clusters watch's phase: what a new chat is filed
// under, and what the composer waits on before it can start one. The clusters
// themselves are what the out-of-scope notice looks a chat's cluster up in.
const { useActiveClusterMock, useClustersMock } = vi.hoisted(() => ({
  useActiveClusterMock: vi.fn(),
  useClustersMock: vi.fn(),
}));
// The picker's contexts are what the out-of-scope button is gated on: a cluster the
// picker does not offer is one the window could not be ready on. A test sets the resolved
// cluster; `scopeID` follows it unless the test names the param.
const { setCluster, kubeContexts, unreadClusters, kubePhase } = vi.hoisted(() => ({
  kubePhase: { current: 'live' },
  setCluster: vi.fn(),
  kubeContexts: { current: [] as { clusterID: string }[] },
  unreadClusters: { current: new Set<string>() },
}));
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => {
    const cluster = useActiveClusterMock();
    return { scopeID: cluster.clusterID, setCluster, ...cluster };
  },
}));
vi.mock('@/lib/clusters', () => ({
  useClusters: () => ({ unread: (id: string) => unreadClusters.current.has(id), ...useClustersMock() }),
}));
vi.mock('@/lib/kube-config', () => ({
  useKubeConfig: () => ({
    canSwitchTo: (id: string) =>
      kubePhase.current === 'live' &&
      kubeContexts.current.some((c) => c.clusterID === id && !unreadClusters.current.has(id)),
  }),
}));
// Whether the machine offers a sandbox, which the composer's switch and the
// transcript's headings both follow.
const { useSandboxMock, sandboxRetry, switchState, networkSwitchState, modeSwitchState, sandboxDefault } = vi.hoisted(
  () => ({
    useSandboxMock: vi.fn(),
    sandboxRetry: vi.fn(),
    switchState: { switching: false, setSandboxDisabled: vi.fn() },
    networkSwitchState: { switching: false, setNetworkEnabled: vi.fn() },
    modeSwitchState: { switching: false, setPermissionMode: vi.fn(), watchedRevision: undefined as number | undefined },
    sandboxDefault: {
      value: undefined as { sandboxDisabled: boolean; clusterOverride: boolean } | undefined,
      changing: false,
      clusterID: undefined as string | null | undefined,
    },
  }),
);
vi.mock('@/lib/sandbox', () => ({ useSandbox: useSandboxMock }));
vi.mock('@/lib/sandbox-switch', () => ({ useSandboxSwitch: () => switchState }));
vi.mock('@/lib/network-switch', () => ({ useNetworkSwitch: () => networkSwitchState }));
vi.mock('@/lib/permission-mode-switch', () => ({
  usePermissionModeSwitch: (_chatID: string, watchedRevision: number | undefined) => {
    modeSwitchState.watchedRevision = watchedRevision;
    return modeSwitchState;
  },
}));
vi.mock('@/lib/sandbox-default', () => ({
  useSandboxDefault: (clusterID: string | null | undefined) => {
    sandboxDefault.clusterID = clusterID;
    return sandboxDefault.value;
  },
  useSandboxDefaultChanging: () => sandboxDefault.changing,
}));
// The outbox's mutation, so a send can be accepted before a pane opens.
const { sendMock } = vi.hoisted(() => ({ sendMock: vi.fn() }));
vi.mock('urql', () => ({ useMutation: () => [{}, sendMock] }));
vi.mock('@/gql', () => ({ graphql: () => ({}) }));

// Both have suites of their own; here they report what they were handed. The
// composer reads the real outbox, as it does in the app, so a draft moving between
// chats is observable through it.
vi.mock('@/components/chat/chat-composer', async () => {
  const { useChatOutbox } = await import('@/lib/chat-outbox');
  return {
    ChatComposer: (props: {
      chatID: string | null;
      mode: 'chat' | 'dashboard';
      clusterID?: string;
      onShowWaiting?: () => void;
      onSwitchSandbox?: (disabled: boolean) => void;
      onSwitchPermissionMode?: (mode: 'ReadOnly') => void;
    }) => {
      const { chatID, mode, clusterID, onShowWaiting, onSwitchSandbox, onSwitchPermissionMode } = props;
      const { draft, setDraft, askAgain } = useChatOutbox(mode, chatID, clusterID);
      const ask = () =>
        askAgain(
          'hi',
          { model: { providerID: 'fake', id: 'fake' }, effort: 'high' },
          { sandboxDisabled: false, networkEnabled: false, permissionMode: null },
        );
      return (
        <>
          <div data-testid="composer">
            {JSON.stringify(props)}
            <input aria-label="draft" value={draft} onChange={(e) => setDraft(e.target.value)} />
            {onShowWaiting && (
              <button type="button" onClick={onShowWaiting}>
                show
              </button>
            )}
          </div>
          <button type="button" onClick={() => void ask()}>
            ask
          </button>
          {onSwitchSandbox && (
            <button type="button" onClick={() => onSwitchSandbox(true)}>
              leave the sandbox
            </button>
          )}
          {onSwitchPermissionMode && (
            <button type="button" onClick={() => onSwitchPermissionMode('ReadOnly')}>
              make it read-only
            </button>
          )}
        </>
      );
    },
  };
});
vi.mock('@/components/chat/chat-transcript/transcript', () => ({
  // The footer is the composer, drawn as the transcript draws it, under the props.
  ChatTranscript: ({ footer, ...props }: { footer?: ReactNode }) => (
    <>
      <div data-testid="transcript">{JSON.stringify(props)}</div>
      {footer}
    </>
  ),
}));

// The title bar has its own suite; here it says which chat it was given.
vi.mock('./chat-header', () => ({
  ChatHeader: ({ chat }: { chat?: { title: string } }) => <div data-testid="chat-header">{chat?.title}</div>,
}));

const { ChatOutboxProvider } = await import('@/lib/chat-outbox');
const { ChatPane, NewChatPane } = await import('./chat-pane');
const { RoutedChatProvider, useRoutedChatCluster } = await import('@/lib/routed-chat');

const chat = (
  id: string,
  clusterID = '1',
  sandboxDisabled = false,
  networkEnabled = false,
  permissionMode: string | null = null,
) => ({
  id,
  title: 'A chat',
  mode: 'Chat',
  clusterID,
  sandboxDisabled,
  networkEnabled,
  permissionMode,
  revision: 1,
  createdAt: '2026-09-01T00:00:00Z',
  updatedAt: '2026-09-01T10:00:00Z',
});

const message = (over: Record<string, unknown> = {}) => ({
  id: 'm1',
  chatID: 'c1',
  seq: 1,
  role: 'Assistant',
  content: [{ type: 'text', text: 'hi' }],
  status: 'Complete',
  ...over,
});

const onGone = vi.fn();
const onCreated = vi.fn();

type Watches = {
  chats?: ReturnType<typeof chat>[];
  listPhase?: string;
  unread?: ReadonlySet<string>;
  messages?: ReturnType<typeof message>[];
  messagesPhase?: string;
  revision?: number | null;
};

function setWatches({
  chats = [chat('c1')],
  listPhase = 'live',
  unread = new Set(),
  messages = [message()],
  messagesPhase = 'live',
  revision = 1,
}: Watches) {
  useChatsMock.mockReturnValue({ chats, unread, phase: listPhase });
  useChatMessagesMock.mockReturnValue({ messages, phase: messagesPhase, revision });
}

// One provider across rerenders, as the layout's is, so a draft can be followed
// from one pane to another.
function renderPanes() {
  const view = render(<ChatOutboxProvider>{null}</ChatOutboxProvider>);
  return {
    open: (chatID: string, watches: Watches = {}) => {
      setWatches(watches);
      // A fresh callback each time: the watches are mocks, so nothing else makes a
      // pane re-read them when it is reopened on the same chat.
      view.rerender(
        <ChatOutboxProvider>
          <ChatPane chatID={chatID} mode="chat" onGone={() => onGone()} />
        </ChatOutboxProvider>,
      );
    },
    fresh: () =>
      view.rerender(
        <ChatOutboxProvider>
          <NewChatPane mode="chat" empty={<p>Ask about your cluster.</p>} onCreated={onCreated} />
        </ChatOutboxProvider>,
      ),
  };
}

// A cluster record as the window's watch serves it, for the button that follows a
// chat to the cluster it belongs to.
const cluster = (id: string, context?: string) => ({
  id,
  spec: { source: { kubeconfig: context ? { context } : null } },
});

const props = (testid: string) => JSON.parse(screen.getByTestId(testid).textContent ?? '');
const draftBox = () => screen.getByRole('textbox', { name: 'draft' });

beforeEach(() => {
  vi.clearAllMocks();
  kubePhase.current = 'live';
  useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'live' });
  useClustersMock.mockReturnValue({ clusters: [] });
  useSandboxMock.mockReturnValue({
    available: true,
    networkAvailable: true,
    networkReason: '',
    failed: false,
    retry: sandboxRetry,
  });
  switchState.switching = false;
  networkSwitchState.switching = false;
  modeSwitchState.switching = false;
  sandboxDefault.value = undefined;
  sandboxDefault.changing = false;
  kubeContexts.current = [{ clusterID: '1' }, { clusterID: '2' }];
  unreadClusters.current = new Set();
});

describe('NewChatPane', () => {
  it('opens no watch at all, and fills the space above the composer', () => {
    renderPanes().fresh();

    expect(useChatsMock).not.toHaveBeenCalled();
    expect(useChatMessagesMock).not.toHaveBeenCalled();
    expect(screen.getByText('Ask about your cluster.')).toBeInTheDocument();
    expect(props('composer')).toMatchObject({ chatID: null, mode: 'chat', clusterID: '1', messages: [] });
  });

  it('draws no title bar, since there is no chat yet', () => {
    renderPanes().fresh();
    expect(screen.queryByTestId('chat-header')).not.toBeInTheDocument();
  });

  it('draws the empty slot, the composer and what is below as one stack when stacked', () => {
    const pane = (stacked: boolean) => (
      <ChatOutboxProvider>
        <NewChatPane
          mode="chat"
          stacked={stacked}
          empty={<p>Ask about your cluster.</p>}
          below={<p>The glance</p>}
          onCreated={onCreated}
        />
      </ChatOutboxProvider>
    );
    const slotParent = () => screen.getByText('Ask about your cluster.').parentElement;
    const composerParent = () => screen.getByTestId('composer').parentElement;

    // At the bottom, the slot fills the space above the composer, and nothing is below it.
    const view = render(pane(false));
    expect(slotParent()).not.toBe(composerParent());
    expect(screen.queryByText('The glance')).not.toBeInTheDocument();
    view.rerender(pane(true));
    expect(slotParent()).toBe(composerParent());
    expect(screen.getByText('The glance').parentElement).toBe(composerParent());
  });

  it('hands the composer its caller’s one-line box', () => {
    render(
      <ChatOutboxProvider>
        <NewChatPane mode="dashboard" empty={null} onCreated={onCreated} oneLine />
      </ChatOutboxProvider>,
    );
    expect(props('composer')).toMatchObject({ oneLine: true });
  });

  // The clusters watch is what it waits on: with no snapshot yet there is no answer
  // to "is there a cluster to file this under?", so the composer stays closed.
  it('hands the composer the clusters watch’s phase, not a hardcoded one', () => {
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'connecting' });
    renderPanes().fresh();

    expect(props('composer').phase).toBe('connecting');
  });

  // A chat that has not started has the toggle, which needs the machine's word.
  it("hands the composer the machine's sandbox and network", () => {
    useSandboxMock.mockReturnValue({
      available: true,
      networkAvailable: false,
      networkReason: 'pasta not found',
      failed: false,
      retry: sandboxRetry,
    });
    renderPanes().fresh();

    expect(props('composer')).toMatchObject({
      sandboxAvailable: true,
      networkAvailable: false,
      networkReason: 'pasta not found',
    });
  });
});

describe('NewChatPane, the sandbox default', () => {
  // A chat that has not started is created with its cluster's default, which
  // the composer shows and sends, and a change to a default holds Send.
  it("hands the composer its cluster's default and a change in flight", () => {
    const panes = renderPanes();
    panes.fresh();
    expect(sandboxDefault.clusterID).toBe('1');
    expect(props('composer').sandboxDisabled).toBeUndefined();

    sandboxDefault.value = { sandboxDisabled: true, clusterOverride: false };
    sandboxDefault.changing = true;
    panes.fresh();
    expect(props('composer')).toMatchObject({ sandboxDisabled: true, switching: true });
  });
});

describe('ChatPane', () => {
  it("hands the composer the chat's sandbox switch", async () => {
    renderPanes().open('c1', { chats: [chat('c1')] });
    await userEvent.click(screen.getByRole('button', { name: 'leave the sandbox' }));
    expect(switchState.setSandboxDisabled).toHaveBeenCalledWith(true);
  });

  // The chat's switch rides the list watch, so the composer draws what every
  // window sees; the machine's sandbox is what the transcript's headings follow.
  // A send reserves its turn under the switch as it is, so both ways of sending
  // wait for a switch in flight.
  it('hands both the switch in flight', () => {
    switchState.switching = true;
    renderPanes().open('c1', { chats: [chat('c1')] });
    expect(props('composer')).toMatchObject({ switching: true });
    expect(props('transcript')).toMatchObject({ switching: true });
  });

  // The query re-runs for nobody, so a Local-Server unreachable when the pane opened
  // would leave the switch hidden until it remounts.
  it('asks for the sandbox again once the watch is live', () => {
    useSandboxMock.mockReturnValue({ available: undefined, failed: true, retry: sandboxRetry });
    const panes = renderPanes();
    panes.open('c1', { chats: [chat('c1')], messagesPhase: 'reconnecting' });
    expect(sandboxRetry).not.toHaveBeenCalled();
    panes.open('c1', { chats: [chat('c1')], messagesPhase: 'live' });
    expect(sandboxRetry).toHaveBeenCalledTimes(1);
  });

  // Either switch in flight holds both ways of sending.
  it('hands both a network switch in flight', () => {
    networkSwitchState.switching = true;
    renderPanes().open('c1', { chats: [chat('c1')] });
    expect(props('composer')).toMatchObject({ switching: true });
    expect(props('transcript')).toMatchObject({ switching: true });
  });

  // A send names the chat's mode as the list watch has it, so both ways of
  // sending wait for a set in flight, until the watch reaches its revision.
  it("hands the composer the chat's permission mode and its set, and Ask again the mode", async () => {
    renderPanes().open('c1', { chats: [{ ...chat('c1', '1', false, false, 'ReadOnly'), revision: 5 }] });
    expect(modeSwitchState.watchedRevision).toBe(5);
    expect(props('composer')).toMatchObject({ permissionMode: 'ReadOnly' });
    expect(props('transcript')).toMatchObject({ permissionMode: 'ReadOnly' });
    await userEvent.click(screen.getByRole('button', { name: 'make it read-only' }));
    expect(modeSwitchState.setPermissionMode).toHaveBeenCalledWith('ReadOnly');
  });

  // Another window can set the mode while the list reconnects, so the held row's
  // is not drawn or sent.
  it('hands neither a permission mode while the list reconnects', () => {
    const panes = renderPanes();
    panes.open('c1', { chats: [chat('c1', '1', false, false, 'ReadOnly')], listPhase: 'reconnecting' });
    expect(props('composer').permissionMode).toBeUndefined();
    expect(props('transcript').permissionMode).toBeUndefined();

    panes.open('c1', { chats: [chat('c1', '1', false, false, 'Manual')] });
    expect(props('composer')).toMatchObject({ permissionMode: 'Manual' });
    expect(props('transcript')).toMatchObject({ permissionMode: 'Manual' });
  });

  it('hands both a permission mode set in flight', () => {
    modeSwitchState.switching = true;
    renderPanes().open('c1', { chats: [chat('c1')] });
    expect(props('composer')).toMatchObject({ switching: true });
    expect(props('transcript')).toMatchObject({ switching: true });
  });

  it("hands the composer the chat's network switch and the machine's network, and Ask again the switch", () => {
    renderPanes().open('c1', { chats: [chat('c1', '1', false, true)] });
    expect(props('composer')).toMatchObject({ networkAvailable: true, networkReason: '', networkEnabled: true });
    expect(props('transcript')).toMatchObject({ networkEnabled: true });
  });

  it("hands the composer the chat's switch and both the machine's sandbox", () => {
    const panes = renderPanes();
    panes.open('c1', { chats: [chat('c1', '1', true)] });
    expect(props('composer')).toMatchObject({ sandboxAvailable: true, sandboxDisabled: true });
    // Ask again sends it as what the user saw.
    expect(props('transcript')).toMatchObject({ sandboxAvailable: true, sandboxDisabled: true });

    // Before the list answers there is no composer to hold a switch.
    panes.open('c1', { chats: [], listPhase: 'connecting' });
    expect(screen.queryByTestId('composer')).not.toBeInTheDocument();

    useSandboxMock.mockReturnValue({ available: undefined, failed: false, retry: sandboxRetry });
    panes.open('c1', { chats: [chat('c1')] });
    expect(props('composer').sandboxAvailable).toBeUndefined();
    expect(props('transcript').sandboxAvailable).toBeUndefined();
  });

  it('draws the open chat and hands the composer its messages', () => {
    const messages = [message(), message({ id: 'm2', seq: 2, status: 'Streaming' })];
    renderPanes().open('c1', { messages });

    expect(useChatMessagesMock).toHaveBeenCalledWith('c1');
    expect(props('composer')).toMatchObject({ chatID: 'c1', messages });
  });

  it('points the composer to a request waiting in an earlier message, and scrolls to it', async () => {
    const waitingCall = (id: string) => ({
      id,
      status: 'AwaitingApproval',
      approval: { id, status: 'Pending', duration: null },
      sandboxActions: [],
    });
    renderPanes().open('c1', {
      messages: [
        message({ awaitingApproval: true, toolCalls: [waitingCall('ap-2'), waitingCall('ap-1')] }),
        message({ id: 'm2', seq: 2, toolCalls: [] }),
      ],
    });
    const request = document.createElement('div');
    request.id = 'approval-ap-1';
    request.scrollIntoView = vi.fn();
    document.body.append(request);

    await userEvent.click(screen.getByRole('button', { name: 'show' }));

    expect(request.scrollIntoView).toHaveBeenCalled();
    request.remove();
  });

  it('points to no request the last message holds, which the transcript follows itself', () => {
    renderPanes().open('c1', {
      messages: [message({ awaitingApproval: true, toolCalls: [] })],
    });

    expect(screen.queryByRole('button', { name: 'show' })).toBeNull();
  });

  // The composer settles a send on the revision of the read the pane holds.
  it("hands the composer the messages watch's revision", () => {
    renderPanes().open('c1', { revision: 7 });
    expect(props('composer')).toMatchObject({ revision: 7 });
  });

  it('keeps each chat’s draft to itself', async () => {
    const panes = renderPanes();
    panes.open('c1');
    await userEvent.type(draftBox(), 'for c1');

    panes.open('c2', { chats: [chat('c2')] });
    expect(draftBox()).toHaveValue('');

    panes.open('c1');
    expect(draftBox()).toHaveValue('for c1');
  });

  // The Context panel shows what the pane reports, so the two never disagree.
  describe('reports the cluster it draws its chat in', () => {
    function DrawnIn({ chatID }: { chatID: string }) {
      return <p data-testid="drawn-in">{String(useRoutedChatCluster(chatID))}</p>;
    }
    const renderReporting = (watches: Watches, mode: 'chat' | 'dashboard' = 'chat') => {
      setWatches(watches);
      // A fresh callback each render, so the pane re-reads its mocked watches.
      const tree = () => (
        <ChatOutboxProvider>
          <RoutedChatProvider>
            <ChatPane chatID="c1" mode={mode} onGone={() => onGone()} />
            <DrawnIn chatID="c1" />
          </RoutedChatProvider>
        </ChatOutboxProvider>
      );
      const view = render(tree());
      return {
        rerender: (next: Watches) => {
          setWatches(next);
          view.rerender(tree());
        },
      };
    };
    const drawnIn = () => screen.getByTestId('drawn-in').textContent;

    it('draws a chat of the window’s cluster', () => {
      renderReporting({});
      expect(drawnIn()).toBe('1');
    });

    it.each([
      ['another cluster’s chat', { chats: [chat('c1', '2')] }],
      ['a deleted chat', { chats: [] }],
    ])('does not draw %s', (_, watches) => {
      renderReporting(watches);
      expect(drawnIn()).toBe('null');
    });

    it.each(['connecting', 'failed'])('waits for the list to deliver the chat (%s)', (listPhase) => {
      const { rerender } = renderReporting({ chats: [], listPhase });
      expect(drawnIn()).toBe('null');
      rerender({});
      expect(drawnIn()).toBe('1');
    });

    it('waits for the clusters snapshot', () => {
      useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'connecting' });
      renderReporting({});
      expect(drawnIn()).toBe('null');
    });

    it('reports nothing from the dashboard’s pane', () => {
      renderReporting({}, 'dashboard');
      expect(drawnIn()).toBe('null');
    });
  });

  it('says a chat is deleted once the list has been listed without it', () => {
    renderPanes().open('c1', { chats: [], messages: [] });

    expect(screen.getByText('This chat was deleted.')).toBeInTheDocument();
    expect(screen.queryByTestId('transcript')).not.toBeInTheDocument();
  });

  it('waits for the list’s snapshot before calling a chat deleted', () => {
    renderPanes().open('c1', { chats: [], listPhase: 'connecting', messages: [] });

    expect(screen.queryByText('This chat was deleted.')).not.toBeInTheDocument();
    expect(screen.getByText('Loading the chat…')).toBeInTheDocument();
  });

  // A held list lacks a chat started since, and the messages watch is a stream of its
  // own: it can deliver before the list says which cluster the chat belongs to.
  it('draws no message of a chat whose cluster is not known, and calls it deleted only on a live list', () => {
    const { open } = renderPanes();
    open('c1', { chats: [], listPhase: 'reconnecting' });
    expect(screen.queryByText('This chat was deleted.')).not.toBeInTheDocument();
    expect(screen.queryByTestId('transcript')).not.toBeInTheDocument();
    expect(screen.queryByTestId('composer')).not.toBeInTheDocument();

    open('c1', { chats: [chat('c1', '2')], listPhase: 'reconnecting' });
    expect(screen.getByText('This chat belongs to another cluster.')).toBeInTheDocument();
    expect(screen.queryByTestId('transcript')).not.toBeInTheDocument();

    open('c1', { chats: [] });
    expect(screen.getByText('This chat was deleted.')).toBeInTheDocument();
  });

  // Back to staging while the clusters list replays: prod's chat is still on show.
  it('draws no message of another cluster’s chat while the clusters list replays', () => {
    useActiveClusterMock.mockReturnValue({ clusterID: '2', known: true, phase: 'reconnecting' });
    renderPanes().open('c1', { chats: [chat('c1', '1')] });

    expect(screen.getByText('This chat belongs to another cluster.')).toBeInTheDocument();
    expect(screen.queryByTestId('transcript')).not.toBeInTheDocument();
  });

  it('says a chat belongs to another cluster while the window is on none', () => {
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: true, phase: 'live' });
    renderPanes().open('c1');

    expect(screen.getByText('This chat belongs to another cluster.')).toBeInTheDocument();
    expect(screen.queryByTestId('transcript')).not.toBeInTheDocument();
  });

  // A chat belongs to a cluster: a deep link, Back, or a cluster switch in chat mode
  // can leave the window on one cluster with another's chat open. The chat is still
  // there, so the way out is to follow it — not to start a new one.
  it('says a chat belongs to another cluster, and follows it there', async () => {
    useClustersMock.mockReturnValue({ clusters: [cluster('2', 'staging')] });
    renderPanes().open('c1', { chats: [chat('c1', '2')] });

    expect(screen.getByText('This chat belongs to another cluster.')).toBeInTheDocument();
    expect(screen.queryByTestId('transcript')).not.toBeInTheDocument();
    expect(screen.queryByTestId('composer')).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: 'Switch to it' }));
    expect(setCluster).toHaveBeenCalledWith('2');
  });

  // Its retained row may say it is switchable when its current one cannot be read.
  it('offers no way back to a cluster whose row is unread', () => {
    unreadClusters.current = new Set(['2']);
    useClustersMock.mockReturnValue({ clusters: [cluster('2', 'staging')] });
    renderPanes().open('c1', { chats: [chat('c1', '2')] });

    expect(screen.getByText('This chat belongs to another cluster.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Switch to it' })).not.toBeInTheDocument();
  });

  // A replay can delete the held row, and the window would fall back from the switch.
  it('offers no way back while the clusters list reconnects', () => {
    kubePhase.current = 'reconnecting';
    useClustersMock.mockReturnValue({ clusters: [cluster('2', 'staging')] });
    renderPanes().open('c1', { chats: [chat('c1', '2')] });
    expect(screen.queryByRole('button', { name: 'Switch to it' })).not.toBeInTheDocument();
  });

  // A list that is not settled may hold a stale row of the default the window opens on.
  it('calls no chat another cluster’s while the default waits', () => {
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'live' });
    renderPanes().open('c1', { chats: [chat('c1', '2')] });

    expect(screen.queryByText('This chat belongs to another cluster.')).not.toBeInTheDocument();
  });

  // A chat is filed under a cluster, so an unanswered clusters watch makes every chat
  // look like another cluster's — the pane waits for that snapshot exactly as it waits
  // for the list's before calling a chat deleted.
  it('waits for the clusters snapshot before calling a chat out of scope', () => {
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'connecting' });
    renderPanes().open('c1', { chats: [chat('c1', '2')] });

    expect(screen.queryByText('This chat belongs to another cluster.')).not.toBeInTheDocument();
    expect(screen.getByText('Loading the chat…')).toBeInTheDocument();
    expect(screen.queryByTestId('transcript')).not.toBeInTheDocument();
    expect(screen.queryByTestId('composer')).not.toBeInTheDocument();
  });

  // A disabled cluster, or one the kubeconfig no longer declares: the picker does not
  // offer it, so the window would follow the chat to a cluster it cannot use.
  it('offers no way back to a cluster the picker does not offer', () => {
    kubeContexts.current = [{ clusterID: '1' }];
    useClustersMock.mockReturnValue({ clusters: [cluster('2', 'staging')] });
    renderPanes().open('c1', { chats: [chat('c1', '2')] });

    expect(screen.getByText('This chat belongs to another cluster.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Switch to it' })).not.toBeInTheDocument();
  });

  // Nothing to switch to: the record is gone, or it is not a kubeconfig cluster.
  it('offers no way back to a cluster it cannot name', () => {
    kubeContexts.current = [{ clusterID: '1' }];
    useClustersMock.mockReturnValue({ clusters: [cluster('2')] });
    renderPanes().open('c1', { chats: [chat('c1', '2')] });

    expect(screen.getByText('This chat belongs to another cluster.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Switch to it' })).not.toBeInTheDocument();
  });

  it('draws a chat of the window’s own cluster', () => {
    renderPanes().open('c1', { chats: [chat('c1', '1')] });

    expect(screen.queryByText('This chat belongs to another cluster.')).not.toBeInTheDocument();
    expect(screen.getByTestId('transcript')).toBeInTheDocument();
  });

  // A button rather than a link: the pane does not know where "new" is. The draft
  // goes along, since a chat that no longer exists has no send to carry it.
  it('leaves a deleted chat for the unstarted one, draft in hand', async () => {
    const panes = renderPanes();
    panes.open('c1');
    await userEvent.type(draftBox(), 'half a question');

    panes.open('c1', { chats: [], messages: [] });
    await userEvent.click(screen.getByRole('button', { name: 'Start a new one' }));
    expect(onGone).toHaveBeenCalled();

    panes.fresh();
    expect(draftBox()).toHaveValue('half a question');
  });

  // A window whose cluster is removed falls back to the default, and the chat goes
  // with it; the draft still waits on the cluster it was typed on.
  it('moves a deleted chat’s draft to the new chat on the cluster it was typed on', async () => {
    useActiveClusterMock.mockReturnValue({ clusterID: '2', known: true, phase: 'live' });
    const panes = renderPanes();
    panes.open('c1', { chats: [chat('c1', '2')] });
    await userEvent.type(draftBox(), 'half a question');

    useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'live' });
    panes.open('c1', { chats: [], messages: [] });
    await userEvent.click(screen.getByRole('button', { name: 'Start a new one' }));

    panes.fresh();
    expect(draftBox()).toHaveValue('');
    useActiveClusterMock.mockReturnValue({ clusterID: '2', known: true, phase: 'live' });
    panes.fresh();
    expect(draftBox()).toHaveValue('half a question');
  });

  // The clusters watch names no cluster through a reconnect, and the new chat the
  // button leaves for would have none to open on.
  it('holds Start a new one until the window has a cluster, then moves the draft', async () => {
    const panes = renderPanes();
    panes.open('c1');
    await userEvent.type(draftBox(), 'half a question');

    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'reconnecting' });
    useClustersMock.mockReturnValue({ clusters: null });
    panes.open('c1', { chats: [], messages: [] });
    expect(screen.getByRole('button', { name: 'Start a new one' })).toBeDisabled();

    useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'live' });
    useClustersMock.mockReturnValue({ clusters: [] });
    panes.open('c1', { chats: [], messages: [] });
    await userEvent.click(screen.getByRole('button', { name: 'Start a new one' }));
    panes.fresh();
    expect(draftBox()).toHaveValue('half a question');
  });

  // A held clusters list that lacks the window's context leaves the window's cluster unknown.
  it('holds Start a new one while a held clusters list cannot name the window’s cluster', async () => {
    const panes = renderPanes();
    panes.open('c1');

    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'reconnecting' });
    useClustersMock.mockReturnValue({ clusters: [] });
    panes.open('c1', { chats: [], messages: [] });
    expect(screen.getByRole('button', { name: 'Start a new one' })).toBeDisabled();
  });

  // A window draws a chat its URL names before the cluster's record arrives; the draft
  // is still the chat's cluster's.
  it('moves a draft typed before the cluster’s record arrived to the chat’s cluster', async () => {
    useActiveClusterMock.mockReturnValue({ scopeID: '2', clusterID: undefined, known: true, phase: 'connecting' });
    const panes = renderPanes();
    panes.open('c1', { chats: [chat('c1', '2')] });
    await userEvent.type(draftBox(), 'half a question');

    useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'live' });
    panes.open('c1', { chats: [], messages: [] });
    await userEvent.click(screen.getByRole('button', { name: 'Start a new one' }));

    panes.fresh();
    expect(draftBox()).toHaveValue('');
    useActiveClusterMock.mockReturnValue({ clusterID: '2', known: true, phase: 'live' });
    panes.fresh();
    expect(draftBox()).toHaveValue('half a question');
  });

  // A window with no cluster has no new chat to start: the draft waits on its own
  // cluster's, for when the window is back there.
  it('leaves a deleted chat’s draft on its cluster when the window has none', async () => {
    const panes = renderPanes();
    panes.open('c1');
    await userEvent.type(draftBox(), 'half a question');

    useActiveClusterMock.mockReturnValue({
      clusterID: undefined,
      known: true,
      phase: 'live',
      standing: 'none-selected',
    });
    panes.open('c1', { chats: [], messages: [] });
    await userEvent.click(screen.getByRole('button', { name: 'Start a new one' }));
    expect(onGone).toHaveBeenCalled();
    panes.fresh();
    expect(draftBox()).toHaveValue('');

    useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'live' });
    panes.fresh();
    expect(draftBox()).toHaveValue('half a question');
  });

  // A held record names the window's cluster whatever its standing; a gone one names
  // none, and the window falls back to the default before it can leave.
  it.each([
    ['connecting', '1', true],
    ['disabled', '1', true],
    ['unreadable', '1', true],
    ['gone', undefined, false],
  ])('offers Start a new one at %s: %s', (standing, clusterID, offered) => {
    const panes = renderPanes();
    panes.open('c1');
    useActiveClusterMock.mockReturnValue({ clusterID, scopeID: '1', known: true, phase: 'live', standing });
    panes.open('c1', { chats: [], messages: [] });
    expect(screen.getByRole('button', { name: 'Start a new one' }).hasAttribute('disabled')).toBe(!offered);
  });

  // A list Kubetail cannot read whole picks no cluster to move the draft to.
  // A replay may yet delete the held record, and the draft would move under it.
  it('holds Start a new one while the clusters list reconnects', () => {
    const panes = renderPanes();
    panes.open('c1');
    useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'reconnecting', standing: 'ready' });
    panes.open('c1', { chats: [], messages: [] });
    expect(screen.getByRole('button', { name: 'Start a new one' })).toBeDisabled();
  });

  it('holds Start a new one while the list is unsettled', () => {
    const panes = renderPanes();
    panes.open('c1');
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: true, phase: 'live', standing: 'unsettled' });
    panes.open('c1', { chats: [], messages: [] });
    expect(screen.getByRole('button', { name: 'Start a new one' })).toBeDisabled();
  });

  // The URL names the window's cluster before its record arrives.
  it('names the chat in its title bar before any clusters frame', () => {
    useActiveClusterMock.mockReturnValue({ scopeID: '1', clusterID: undefined, known: true, phase: 'connecting' });
    renderPanes().open('c1');
    expect(screen.getByTestId('chat-header')).toHaveTextContent('A chat');
  });

  // The URL's ID may prove absent: a log card's tail or a send's mode waits for the record.
  it('hands the transcript no cluster until the record is held', () => {
    useActiveClusterMock.mockReturnValue({ scopeID: '1', clusterID: undefined, known: true, phase: 'connecting' });
    const { open } = renderPanes();
    open('c1');
    expect(JSON.parse(screen.getByTestId('transcript').textContent ?? '{}').clusterID).toBeUndefined();

    useActiveClusterMock.mockReturnValue({ scopeID: '1', clusterID: '1', known: true, phase: 'live' });
    open('c1');
    expect(JSON.parse(screen.getByTestId('transcript').textContent ?? '{}').clusterID).toBe('1');
  });

  it('draws the chat’s title bar over the transcript in chat mode', () => {
    const { open } = renderPanes();
    open('c1');
    const header = screen.getByTestId('chat-header');
    expect(header).toHaveTextContent('A chat');
    expect(
      header.compareDocumentPosition(screen.getByTestId('transcript')) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  // The bar holds an open rename's draft and a delete's confirm: it stays mounted, so they
  // ride a reconnect out.
  it.each([
    // `useChats` holds the chat through its replay.
    ['chats', { listPhase: 'reconnecting' }, 'live'],
    // The clusters list holds the window's cluster through its replay.
    ['clusters', {}, 'reconnecting'],
  ])('keeps the same title bar through a reconnect of the %s watch', (_, watches, clusterPhase) => {
    const { open } = renderPanes();
    open('c1');
    const header = screen.getByTestId('chat-header');

    useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: clusterPhase });
    open('c1', watches);
    expect(screen.getByTestId('chat-header')).toBe(header);
    expect(header).toHaveTextContent('A chat');

    useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'live' });
    open('c1');
    expect(screen.getByTestId('chat-header')).toBe(header);
  });

  it('leaves for the out-of-scope notice once the clusters watch settles on another cluster', () => {
    const { open } = renderPanes();
    open('c1');
    useActiveClusterMock.mockReturnValue({ clusterID: '2', known: true, phase: 'live' });
    open('c1', { listPhase: 'reconnecting' });
    expect(screen.queryByTestId('chat-header')).not.toBeInTheDocument();
    expect(screen.getByText('This chat belongs to another cluster.')).toBeInTheDocument();
  });

  // Its Rename and Delete would reach a chat that may be another cluster's.
  it('draws no title bar before the clusters snapshot', () => {
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'connecting' });
    renderPanes().open('c1');
    expect(screen.queryByTestId('chat-header')).not.toBeInTheDocument();
  });

  // A link to /chat/$chatId can carry a dashboard chat's id; the chat list would not list it.
  it('draws no title bar over another mode’s chat', () => {
    renderPanes().open('c1', { chats: [{ ...chat('c1'), mode: 'Dashboard' }] });
    expect(screen.queryByTestId('chat-header')).not.toBeInTheDocument();
  });

  it('reports a deletion once its list has been listed without the chat', () => {
    const onDeleted = vi.fn();
    // A fresh element each time, so the pane re-reads its mocked watches.
    const pane = () => (
      <ChatOutboxProvider>
        <ChatPane chatID="c1" mode="dashboard" onGone={() => onGone()} onDeleted={() => onDeleted()} />
      </ChatOutboxProvider>
    );
    setWatches({ chats: [], listPhase: 'connecting', messages: [] });
    const view = render(pane());
    expect(onDeleted).not.toHaveBeenCalled();

    setWatches({ chats: [], messages: [] });
    view.rerender(pane());
    expect(onDeleted).toHaveBeenCalled();
  });

  // Its cluster is unknown, so neither its transcript nor its approvals may draw.
  it('reports no deletion of a chat its list names but could not read, and draws none of it', () => {
    const onDeleted = vi.fn();
    setWatches({ chats: [], unread: new Set(['c1']), messages: [message()] });
    render(
      <ChatOutboxProvider>
        <ChatPane chatID="c1" mode="dashboard" onGone={() => onGone()} onDeleted={() => onDeleted()} />
      </ChatOutboxProvider>,
    );
    expect(onDeleted).not.toHaveBeenCalled();
    expect(screen.queryByText('This chat was deleted.')).not.toBeInTheDocument();
    expect(screen.getByText('This chat cannot be read right now.')).toBeInTheDocument();
    expect(screen.queryByText('hi')).not.toBeInTheDocument();
  });

  it('draws no title bar in the dashboard’s panel', () => {
    setWatches({});
    render(
      <ChatOutboxProvider>
        <ChatPane chatID="c1" mode="dashboard" onGone={() => onGone()} />
      </ChatOutboxProvider>,
    );
    expect(screen.queryByTestId('chat-header')).not.toBeInTheDocument();
  });
});
