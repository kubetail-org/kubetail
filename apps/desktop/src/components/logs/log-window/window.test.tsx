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
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useState } from 'react';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type { LogFeed } from '@/components/logs/log-viewer';
import type { Chat, ChatMessage, ChatToolCall } from '@/lib/chats';
import type { Cluster } from '@/lib/clusters';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import type { ViewFilter } from '@/lib/log-source-filter';
import type { LogViewportHandle } from '@/lib/log-viewport';
import type { ViewportPush } from '@/lib/log-window-push';
import type { LogWindowSource } from '@/lib/log-windows';
import type { LogsViewAction } from '@/lib/logs-view';
import type { TimestampChoices } from '@/lib/timestamp-settings';
import {
  clusterRecord,
  mockTauriCore,
  mockTauriWindow,
  NON_MAC_USER_AGENT,
  restoreUserAgent,
  setUserAgent,
} from '@/test-utils';

const { factory } = mockTauriWindow();
vi.mock('@tauri-apps/api/window', () => factory());

const { invokeMock, factory: coreFactory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => coreFactory());

// The watches, as the route reads them. A change through `publish` re-renders their
// readers, as a frame does.
type Watched = {
  chats: { chats: Chat[]; phase: SubscriptionPhase };
  messages: { messages: ChatMessage[]; phase: SubscriptionPhase };
  clusters: { clusters: Cluster[] | null; phase: SubscriptionPhase };
};
const { state, listeners } = vi.hoisted(() => {
  const watched: Watched = {
    chats: { chats: [], phase: 'connecting' },
    messages: { messages: [], phase: 'connecting' },
    clusters: { clusters: null, phase: 'connecting' },
  };
  return { state: watched, listeners: new Set<() => void>() };
});
vi.mock('@/lib/chats', async (importOriginal) => {
  const { useSyncExternalStore } = await import('react');
  const subscribe = (l: () => void) => {
    listeners.add(l);
    return () => listeners.delete(l);
  };
  return {
    ...(await importOriginal<typeof import('@/lib/chats')>()),
    useChats: () => useSyncExternalStore(subscribe, () => state.chats),
    useChatMessages: () => useSyncExternalStore(subscribe, () => state.messages),
  };
});
vi.mock('@/lib/clusters', async (importOriginal) => {
  const { useSyncExternalStore } = await import('react');
  const subscribe = (l: () => void) => {
    listeners.add(l);
    return () => listeners.delete(l);
  };
  return {
    ...(await importOriginal<typeof import('@/lib/clusters')>()),
    useClusters: () => useSyncExternalStore(subscribe, () => state.clusters),
  };
});

function publish(change: () => void) {
  act(() => {
    change();
    listeners.forEach((l) => l());
  });
}

// The viewer has a suite of its own; here it says what it was handed, and counts its
// mounts, since a remount loses its scroll, pause and selection. It writes its viewport
// as the real one does: a fresh selection on mount, the empty viewport on unmount.
const { viewerMounts } = vi.hoisted(() => ({ viewerMounts: { count: 0 } }));
vi.mock('@/components/logs/log-viewer', async () => {
  const { useEffect } = await import('react');
  const { createPortal } = await import('react-dom');
  const { EMPTY_LOG_VIEWPORT } = await import('@/lib/log-viewport');
  return {
    LogViewer: ({
      clusterId,
      query,
      viewport,
      onGrepApplied,
      filters,
      onFiltersApplied,
      onFilterSummary,
      timestampChoices,
      onTimestampChoicesChange,
      toolbarSlot,
      toolbarEnd,
      onFeed,
    }: {
      clusterId: string;
      query: { grep: string; sources: { uid?: string }[] };
      viewport: LogViewportHandle;
      onGrepApplied: (grep: string) => void;
      filters?: ViewFilter[];
      onFiltersApplied: (filters: ViewFilter[]) => void;
      onFilterSummary: (summary: { shown: number; total: number } | null) => void;
      timestampChoices: TimestampChoices;
      onTimestampChoicesChange: (choices: TimestampChoices) => void;
      toolbarSlot?: HTMLElement | null;
      toolbarEnd?: ReactNode;
      onFeed?: (feed: LogFeed) => void;
    }) => {
      useEffect(() => {
        viewerMounts.count += 1;
        viewport.set({ ...EMPTY_LOG_VIEWPORT, grep: query.grep, selection: [] });
        return () => viewport.set(EMPTY_LOG_VIEWPORT);
        // oxlint-disable-next-line react/exhaustive-deps -- the real viewer writes its grep as it changes; a mount's is enough here
      }, [viewport]);
      const select = (messages: string[]) => {
        const selection = messages.map((message) => ({
          timestamp: '2026-10-08T14:04:00Z',
          stream: {
            namespace: 'prod',
            podName: 'web-0',
            containerName: 'app',
            previous: false,
            instance: 'containerd://1',
            uid: '',
          },
          message,
        }));
        viewport.set({ ...viewport.get(), selection, selectedCount: selection.length });
      };
      return (
        <div
          data-testid="log-viewer"
          data-cluster={clusterId}
          data-grep={query.grep}
          data-filters={JSON.stringify(filters ?? null)}
          data-uid={query.sources[0].uid}
        >
          {toolbarSlot && createPortal(<span data-testid="viewer-toolbar">{toolbarEnd}</span>, toolbarSlot)}
          <button type="button" onClick={() => onFeed?.({ state: 'live', notices: 0 })}>
            feed
          </button>
          <button type="button" onClick={() => onGrepApplied('panic')}>
            apply panic
          </button>
          <button
            type="button"
            onClick={() => {
              onFiltersApplied([{ field: 'Node', values: ['n1'] }]);
              onFilterSummary({ shown: 1, total: 3 });
            }}
          >
            filter n1
          </button>
          <button type="button" onClick={() => onTimestampChoicesChange({ timezone: 'Asia/Tokyo' })}>
            zone {timestampChoices.timezone ?? 'saved'}
          </button>
          <button type="button" onClick={() => select(['boom', 'bang'])}>
            select two
          </button>
          <button type="button" onClick={() => select(['again'])}>
            select one
          </button>
          <button
            type="button"
            onClick={() => viewport.set({ ...viewport.get(), visible: viewport.get().visible + 1 })}
          >
            scroll
          </button>
        </div>
      );
    },
  };
});

const { onError } = await import('@/lib/error-bus');
const { LogsWindow } = await import('./window');

// The page as its route draws it: the URL's grep and filters, replaced by each the user applies.
function Page({ grep: initialGrep, filters: initialFilters }: { grep?: string; filters?: ViewFilter[] }) {
  const [grep, setGrep] = useState(initialGrep);
  const [filters, setFilters] = useState(initialFilters);
  return <LogsWindow grep={grep} onGrepApplied={setGrep} filters={filters} onFiltersApplied={setFilters} />;
}

const action: LogsViewAction = {
  sources: [
    {
      namespace: 'prod',
      kind: 'Deployment',
      name: 'web',
      containers: [],
      allContainers: false,
      previous: false,
      uid: '',
    },
  ],
  filters: [],
  grep: 'error',
  anchor: { kind: 'Tail', at: null },
  pinToEnd: true,
  resolvedAt: '2026-10-08T14:04:00Z',
};

const prod = clusterRecord({ context: 'prod' });

const call = (id: string, logsView: LogsViewAction | null) =>
  ({
    id,
    action: { logsView, logsRead: null, logsWatch: logsView ? null : {} },
    background: null,
  }) as unknown as ChatToolCall;

const chat = (title = 'Why is web down') => ({ id: 'chat-1', title, clusterID: prod.id }) as unknown as Chat;

function live({ calls = [call('call-1', action)], title }: { calls?: ChatToolCall[]; title?: string } = {}) {
  state.chats = { chats: [chat(title)], phase: 'live' };
  state.messages = { messages: [{ id: 'm1', toolCalls: calls } as unknown as ChatMessage], phase: 'live' };
  state.clusters = { clusters: [prod], phase: 'live' };
}

type Answer = LogWindowSource & { generation: number };
const answer: Answer = {
  type: 'call',
  clusterId: prod.id,
  chatId: 'chat-1',
  callId: 'call-1',
  generation: 1,
};
const objectAnswer: Answer = {
  type: 'object',
  clusterId: prod.id,
  apiVersion: 'v1',
  resource: 'pods',
  kind: 'Pod',
  namespace: 'prod',
  name: 'web-0',
  uid: 'u1',
  generation: 1,
};

function answering(view: () => Promise<Answer>) {
  invokeMock.mockImplementation((cmd: string) => (cmd === 'log_window_view' ? view() : Promise.resolve()));
}

// Lets the answer to `log_window_view` land.
const settle = () => act(async () => {});

// The page sends what it holds as the user leaves for the app window.
const blur = () => act(async () => window.dispatchEvent(new Event('blur')));

const pushes = () =>
  invokeMock.mock.calls.filter(([cmd]) => cmd === 'log_window_viewport').map(([, arg]) => arg as ViewportPush);

const titles = () => invokeMock.mock.calls.filter(([cmd]) => cmd === 'log_window_title').map(([, arg]) => arg);

// The viewer mounts from the answer's `then`, outside `act`, so the commit's effects can run
// after it appears. The title is one of them, sent in the same commit as the blur listener.
const viewerShown = async () => {
  await screen.findByTestId('log-viewer');
  await waitFor(() => expect(titles()).not.toHaveLength(0));
};

// The page mounts from the answer's `then`, outside `act`, so the watches can subscribe
// after it appears, and a publish before then re-renders nothing.
const subscribed = () => waitFor(() => expect(listeners.size).toBeGreaterThan(0));

beforeEach(() => {
  invokeMock.mockReset();
  answering(() => Promise.resolve(answer));
  setUserAgent(NON_MAC_USER_AGENT);
  state.chats = { chats: [], phase: 'connecting' };
  state.messages = { messages: [], phase: 'connecting' };
  state.clusters = { clusters: null, phase: 'connecting' };
});

afterEach(() => {
  restoreUserAgent();
});

describe('LogsWindow', () => {
  it('draws a bar that names nothing and offers no Show chat, and Loading…, before the answer', () => {
    answering(() => new Promise(() => {}));
    live();
    render(<Page />);
    expect(screen.getByTestId('logs-window-bar')).toBeInTheDocument();
    expect(screen.getByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByTestId('logs-window-chat')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Show chat' })).not.toBeInTheDocument();
  });

  it.each([
    [
      'chats',
      () => {
        state.chats = { chats: [], phase: 'connecting' };
      },
    ],
    [
      'messages',
      () => {
        state.messages = { messages: [], phase: 'connecting' };
      },
    ],
    [
      'clusters',
      () => {
        state.clusters = { clusters: null, phase: 'connecting' };
      },
    ],
  ])('draws Loading… until the %s bookmark lands', async (_, unbooked) => {
    live();
    unbooked();
    render(<Page />);
    await settle();
    expect(screen.getByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByTestId('log-viewer')).not.toBeInTheDocument();
  });

  it('offers Move back to chat in the toolbar', async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    expect(screen.getByTestId('logs-window-toolbar')).toContainElement(
      screen.getByRole('button', { name: 'Move back to chat' }),
    );
  });

  it('links the chat by its title while the messages load, and by Show chat before it has one', async () => {
    live();
    state.messages = { messages: [], phase: 'connecting' };
    const first = render(<Page />);
    await settle();
    expect(screen.getByRole('button', { name: 'Why is web down' })).toBeInTheDocument();

    first.unmount();
    state.chats = { chats: [], phase: 'connecting' };
    render(<Page />);
    await settle();
    expect(screen.getByRole('button', { name: 'Show chat' })).toBeInTheDocument();
  });

  it('keeps drawing Loading… while a watch reconnects before its bookmark', async () => {
    live();
    state.messages = { messages: [], phase: 'connecting' };
    render(<Page />);
    await settle();
    expect(screen.getByText('Loading…')).toBeInTheDocument();
  });

  it('keeps drawing the view through a reconnecting phase', async () => {
    live();
    state.chats = { ...state.chats, phase: 'reconnecting' };
    state.messages = { ...state.messages, phase: 'reconnecting' };
    render(<Page />);
    expect(await screen.findByTestId('log-viewer')).toBeInTheDocument();
  });

  it('draws a refused view, reports it, and asks again on Try again', async () => {
    live();
    const reported = vi.fn();
    const off = onError(reported);
    answering(() => Promise.reject(new Error('ipc down')));
    render(<Page />);
    expect(await screen.findByText('This log window could not load.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Show chat' })).not.toBeInTheDocument();
    expect(reported).toHaveBeenCalledWith(expect.objectContaining({ source: 'network', message: 'ipc down' }));
    off();

    answering(() => Promise.resolve(answer));
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByTestId('log-viewer')).toBeInTheDocument();
    expect(invokeMock.mock.calls.filter(([cmd]) => cmd === 'log_window_view')).toHaveLength(2);
  });

  it('drops an answer, or a refusal, that lands after the window unmounts', async () => {
    live();
    const reported = vi.fn();
    const off = onError(reported);
    let settleView!: { resolve: (a: Answer) => void; reject: (e: unknown) => void };
    answering(
      () =>
        new Promise<Answer>((resolve, reject) => {
          settleView = { resolve, reject };
        }),
    );
    const first = render(<Page />);
    const late = settleView;
    first.unmount();
    late.resolve(answer);
    await settle();

    const second = render(<Page />);
    const refused = settleView;
    second.unmount();
    refused.reject(new Error('ipc down'));
    await settle();
    expect(reported).not.toHaveBeenCalled();
    off();
  });

  it('says the chat was deleted when the map lacks it', async () => {
    live();
    state.chats = { chats: [], phase: 'live' };
    render(<Page />);
    expect(await screen.findByText('This chat was deleted.')).toBeInTheDocument();
  });

  it('says the view is not available for a call the chat lacks, or one with no view', async () => {
    live({ calls: [call('call-2', action)] });
    const { unmount } = render(<Page />);
    expect(await screen.findByText('This log view is not available.')).toBeInTheDocument();
    unmount();

    live({ calls: [call('call-1', null)] });
    render(<Page />);
    expect(await screen.findByText('This log view is not available.')).toBeInTheDocument();
  });

  it("draws the viewer with no view header, on the chat's cluster with the action's grep", async () => {
    live();
    render(<Page />);
    const viewer = await screen.findByTestId('log-viewer');
    expect(viewer).toHaveAttribute('data-cluster', prod.id);
    expect(viewer).toHaveAttribute('data-grep', 'error');
    expect(screen.queryByRole('heading')).not.toBeInTheDocument();
    expect(screen.getByTestId('logs-window-sources')).toHaveTextContent('web');
  });

  it("puts the viewer's toolbar in the bar", async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    expect(screen.getByTestId('logs-window-toolbar')).toContainElement(await screen.findByTestId('viewer-toolbar'));
  });

  it("draws the viewer's feed in the footer, with the chat it came from", async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    expect(screen.getByTestId('logs-window-feed')).toBeEmptyDOMElement();
    fireEvent.click(screen.getByRole('button', { name: 'feed' }));
    expect(screen.getByTestId('logs-window-feed')).toHaveTextContent(/^Live$/);
    expect(screen.getByText('From chat:')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Why is web down' }));
    expect(invokeMock).toHaveBeenCalledWith('log_window_show_chat');
  });

  it('draws no feed over a notice', async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    await subscribed();
    fireEvent.click(screen.getByRole('button', { name: 'feed' }));
    publish(() => {
      state.chats = { chats: [], phase: 'live' };
    });
    expect(screen.getByText('This chat was deleted.')).toBeInTheDocument();
    expect(screen.getByTestId('logs-window-feed')).toBeEmptyDOMElement();
    expect(screen.queryByText('From chat:')).not.toBeInTheDocument();
  });

  it("runs the URL's grep over the action's, and the user's over both", async () => {
    live();
    render(<Page grep="warn" />);
    expect(await screen.findByTestId('log-viewer')).toHaveAttribute('data-grep', 'warn');
    fireEvent.click(screen.getByRole('button', { name: 'apply panic' }));
    expect(screen.getByTestId('log-viewer')).toHaveAttribute('data-grep', 'panic');
  });

  it("runs no grep for an empty one in the URL, over the action's", async () => {
    live();
    render(<Page grep="" />);
    expect(await screen.findByTestId('log-viewer')).toHaveAttribute('data-grep', '');
  });

  it('draws no cluster in the bar when the map lacks it', async () => {
    live();
    state.clusters = { clusters: [], phase: 'live' };
    render(<Page />);
    await screen.findByTestId('log-viewer');
    expect(screen.queryByTestId('logs-window-cluster')).not.toBeInTheDocument();
  });
});

describe('LogsWindow across a reconnect', () => {
  // A watch holds its last result through a replay, until the new snapshot's bookmark lands.
  const reconnect = () =>
    publish(() => {
      state.chats = { ...state.chats, phase: 'reconnecting' };
      state.messages = { ...state.messages, phase: 'reconnecting' };
      state.clusters = { ...state.clusters, phase: 'reconnecting' };
    });

  it('keeps the view mounted, with the bar, the footer and the grep applied here, until the snapshots land', async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    await subscribed();
    fireEvent.click(screen.getByRole('button', { name: 'apply panic' }));
    viewerMounts.count = 0;

    reconnect();
    expect(screen.queryByText('Loading…')).not.toBeInTheDocument();
    expect(screen.getByTestId('log-viewer')).toHaveAttribute('data-grep', 'panic');
    expect(screen.getByTestId('logs-window-sources')).toHaveTextContent('web');
    expect(screen.getByRole('button', { name: 'Why is web down' })).toBeInTheDocument();

    publish(() => live());
    expect(screen.getByTestId('log-viewer')).toHaveAttribute('data-grep', 'panic');
    expect(viewerMounts.count).toBe(0);
  });

  it('keeps an untitled chat named in the footer, and its title part empty, through a reconnect', async () => {
    live({ title: '' });
    render(<Page />);
    await viewerShown();
    reconnect();
    expect(screen.getByRole('button', { name: 'Untitled chat' })).toBeInTheDocument();
    expect(titles()).toEqual([{ parts: ['Deployment web in prod', '', 'prod'] }]);
  });

  it('unmounts the viewer and says so when the messages replay is refused', async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    await subscribed();
    fireEvent.click(screen.getByRole('button', { name: 'feed' }));

    reconnect();
    publish(() => {
      state.messages = { messages: [], phase: 'failed' };
    });
    expect(screen.getByText('This log view could not be read.')).toBeInTheDocument();
    expect(screen.queryByText('Loading…')).not.toBeInTheDocument();
    expect(screen.queryByTestId('log-viewer')).not.toBeInTheDocument();
    expect(screen.queryByTestId('logs-window-sources')).not.toBeInTheDocument();
    expect(screen.getByTestId('logs-window-feed')).toBeEmptyDOMElement();
    expect(screen.getByRole('button', { name: 'Why is web down' })).toBeInTheDocument();
  });

  it('says so, and links the chat by Show chat, when the chats replay is refused', async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    await subscribed();

    reconnect();
    publish(() => {
      state.chats = { chats: [], phase: 'failed' };
    });
    expect(screen.getByText('This log view could not be read.')).toBeInTheDocument();
    expect(screen.queryByTestId('log-viewer')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Show chat' })).toBeInTheDocument();
  });

  it('says so when the clusters replay is refused', async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    await subscribed();

    reconnect();
    publish(() => {
      state.clusters = { clusters: null, phase: 'failed' };
    });
    expect(screen.getByText('This log view could not be read.')).toBeInTheDocument();
    expect(screen.queryByTestId('log-viewer')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Why is web down' })).toBeInTheDocument();
  });

  it('draws Loading…, and still links the chat, while a list held through a replay lacks it', async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    await subscribed();

    reconnect();
    publish(() => {
      state.chats = { chats: [], phase: 'reconnecting' };
    });
    expect(screen.getByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByText('This chat was deleted.')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Show chat' })).toBeInTheDocument();
  });

  it('draws Loading…, not unavailable, while a transcript held through a replay lacks the view', async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    await subscribed();

    reconnect();
    publish(() => {
      state.messages = { messages: [{ id: 'm1', toolCalls: [] } as unknown as ChatMessage], phase: 'reconnecting' };
    });
    expect(screen.getByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByText('This log view is not available.')).not.toBeInTheDocument();

    publish(() => live());
    expect(screen.getByTestId('log-viewer')).toBeInTheDocument();
  });

  it('says a chat a live list lacks was deleted, with no link, though its messages failed', async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    await subscribed();

    publish(() => {
      state.chats = { chats: [], phase: 'live' };
      state.messages = { messages: [], phase: 'failed' };
    });
    expect(screen.getByText('This chat was deleted.')).toBeInTheDocument();
    expect(screen.queryByText('This log view could not be read.')).not.toBeInTheDocument();
    expect(screen.queryByText('From chat:')).not.toBeInTheDocument();
  });

  it('lets go of the view once the snapshots say its chat is gone', async () => {
    live();
    render(<Page />);
    await screen.findByTestId('log-viewer');
    await subscribed();
    reconnect();
    publish(() => {
      live();
      state.chats = { chats: [], phase: 'live' };
    });
    expect(screen.getByText('This chat was deleted.')).toBeInTheDocument();

    reconnect();
    expect(screen.getByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByTestId('log-viewer')).not.toBeInTheDocument();
  });
});

describe("LogsWindow's title", () => {
  it('takes the generic title when a refused replay replaces the view', async () => {
    live();
    render(<Page />);
    await viewerShown();
    await subscribed();

    publish(() => {
      state.messages = { messages: [], phase: 'failed' };
    });
    expect(screen.getByText('This log view could not be read.')).toBeInTheDocument();
    expect(titles()).toEqual([{ parts: ['Deployment web in prod', 'Why is web down', 'prod'] }, { parts: [] }]);
  });

  it('sends the first source, the chat title and the cluster name, and again when one changes', async () => {
    live();
    render(<Page />);
    await viewerShown();
    expect(titles()).toEqual([{ parts: ['Deployment web in prod', 'Why is web down', 'prod'] }]);

    publish(() => {
      state.chats = { chats: [chat('Web is down')], phase: 'live' };
    });
    expect(titles().at(-1)).toEqual({ parts: ['Deployment web in prod', 'Web is down', 'prod'] });
    expect(titles()).toHaveLength(2);
  });

  it('sends an empty part for a missing cluster', async () => {
    live();
    state.clusters = { clusters: [], phase: 'live' };
    render(<Page />);
    await viewerShown();
    expect(titles()).toEqual([{ parts: ['Deployment web in prod', 'Why is web down', ''] }]);
  });

  // The host's contract: an empty part for a missing title.
  it('sends an empty part for a chat with no title, which the footer names Untitled chat', async () => {
    live({ title: '' });
    render(<Page />);
    await viewerShown();
    expect(titles()).toEqual([{ parts: ['Deployment web in prod', '', 'prod'] }]);
    expect(screen.getByRole('button', { name: 'Untitled chat' })).toBeInTheDocument();
  });

  it('names a chat with no title Untitled chat in the footer over a notice', async () => {
    live({ calls: [call('call-2', action)], title: '' });
    render(<Page />);
    expect(await screen.findByText('This log view is not available.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Untitled chat' })).toBeInTheDocument();
  });

  it('sends none from a notice', async () => {
    live();
    state.chats = { chats: [], phase: 'live' };
    render(<Page />);
    await screen.findByText('This chat was deleted.');
    expect(titles()).toEqual([]);
  });
});

describe("LogsWindow's viewport push", () => {
  it("pushes the viewer's selection and the action's grep with the answer's generation", async () => {
    live();
    answering(() => Promise.resolve({ ...answer, generation: 4 }));
    render(<Page />);
    await viewerShown();
    fireEvent.click(screen.getByRole('button', { name: 'select two' }));
    await blur();

    // The viewer's mount writes an empty selection, whose push may go out on the next
    // frame, before the click.
    expect(pushes().at(-1)).toEqual(
      expect.objectContaining({
        generation: 4,
        viewport: expect.objectContaining({
          grep: 'error',
          selection: [expect.objectContaining({ message: 'boom' }), expect.objectContaining({ message: 'bang' })],
          selectedCount: 2,
        }),
      }),
    );
  });

  it("pushes the URL's grep, which the viewer runs", async () => {
    live();
    render(<Page grep="warn" />);
    await viewerShown();
    await blur();
    expect(pushes().at(-1)!.viewport.grep).toBe('warn');
  });

  it("runs the URL's filters, pushes the ones applied here, and names how much they show", async () => {
    live();
    const kept = [{ field: 'Stream' as const, values: ['prod/web-0/app'] }];
    render(<Page filters={kept} />);
    await viewerShown();
    expect(screen.getByTestId('log-viewer')).toHaveAttribute('data-filters', JSON.stringify(kept));
    expect(screen.queryByTestId('logs-filtered')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'filter n1' }));
    expect(screen.getByTestId('log-viewer')).toHaveAttribute(
      'data-filters',
      JSON.stringify([{ field: 'Node', values: ['n1'] }]),
    );
    expect(screen.getByTestId('logs-filtered')).toHaveTextContent('1 of 3 containers');
  });

  it('empties the push when a notice replaces the viewer, and keeps the grep and the revision across a remount', async () => {
    live();
    render(<Page />);
    await viewerShown();
    fireEvent.click(screen.getByRole('button', { name: 'apply panic' }));
    fireEvent.click(screen.getByRole('button', { name: 'select two' }));
    await blur();
    const before = pushes().at(-1)!.viewport.selectionRevision;

    publish(() => {
      state.chats = { chats: [], phase: 'live' };
    });
    await blur();
    expect(pushes().at(-1)).toMatchObject({ viewport: { selection: [], selectedCount: 0 } });

    publish(() => live());
    expect(screen.getByTestId('log-viewer')).toHaveAttribute('data-grep', 'panic');
    fireEvent.click(screen.getByRole('button', { name: 'select one' }));
    await blur();
    expect(pushes().at(-1)!.viewport.selectionRevision).toBeGreaterThan(before + 1);
  });

  it('writes the bar’s start time in the timestamp choices made here', async () => {
    live({ calls: [call('call-1', { ...action, anchor: { kind: 'At', at: '2026-10-08T14:02:00Z' } })] });
    render(<Page />);
    await settle();
    fireEvent.click(screen.getByRole('button', { name: 'zone saved' }));
    fireEvent.click(screen.getByTestId('logs-window-sources'));
    expect(await screen.findByText(/^from /)).toHaveTextContent('from 2026-10-08T23:02:00.000+09:00');
  });

  it('keeps the timestamp choices made here when a notice replaces the viewer for a while', async () => {
    live();
    render(<Page />);
    await viewerShown();
    fireEvent.click(screen.getByRole('button', { name: 'zone saved' }));
    publish(() => {
      state.chats = { chats: [], phase: 'live' };
    });
    expect(screen.queryByTestId('log-viewer')).not.toBeInTheDocument();
    publish(() => live());
    expect(screen.getByRole('button', { name: 'zone Asia/Tokyo' })).toBeInTheDocument();
  });

  it('sends a scroll alone after 250 ms', async () => {
    live();
    render(<Page />);
    await viewerShown();
    await blur();
    vi.useFakeTimers();
    try {
      fireEvent.click(screen.getByRole('button', { name: 'scroll' }));
      await act(() => vi.advanceTimersByTimeAsync(249));
      expect(pushes()).toHaveLength(1);
      await act(() => vi.advanceTimersByTimeAsync(1));
      expect(pushes()).toHaveLength(2);
      expect(pushes()[1].viewport.visible).toBe(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('reports a refused push', async () => {
    live();
    const reported = vi.fn();
    const off = onError(reported);
    invokeMock.mockImplementation((cmd: string) => {
      if (cmd === 'log_window_view') return Promise.resolve(answer);
      if (cmd === 'log_window_viewport') return Promise.reject(new Error('a push over its bound'));
      return Promise.resolve();
    });
    render(<Page />);
    await viewerShown();
    await blur();
    expect(reported).toHaveBeenCalledWith(expect.objectContaining({ message: 'a push over its bound' }));
    off();
  });
});

describe('LogsWindow on an object', () => {
  beforeEach(() => {
    answering(() => Promise.resolve(objectAnswer));
    state.clusters = { clusters: [prod], phase: 'live' };
  });

  it('offers no Move back to chat, having no chat', async () => {
    render(<Page />);
    await screen.findByTestId('log-viewer');
    expect(screen.queryByRole('button', { name: 'Move back to chat' })).not.toBeInTheDocument();
  });

  it('tails the object on its cluster, naming it in the bar, with no chat in the footer', async () => {
    render(<Page />);
    const viewer = await screen.findByTestId('log-viewer');
    expect(viewer).toHaveAttribute('data-cluster', prod.id);
    expect(viewer).toHaveAttribute('data-grep', '');
    expect(viewer).toHaveAttribute('data-uid', 'u1');
    expect(screen.queryByRole('heading')).not.toBeInTheDocument();
    expect(screen.getByTestId('logs-window-sources')).toHaveTextContent('web-0');
    expect(screen.queryByText('From chat:')).not.toBeInTheDocument();
  });

  it("puts the viewer's toolbar in the bar and its feed in the footer", async () => {
    render(<Page />);
    await screen.findByTestId('log-viewer');
    expect(screen.getByTestId('logs-window-toolbar')).toContainElement(await screen.findByTestId('viewer-toolbar'));
    fireEvent.click(screen.getByRole('button', { name: 'feed' }));
    expect(screen.getByTestId('logs-window-feed')).toHaveTextContent(/^Live$/);
  });

  it('sends the source and the cluster name as its title, with no chat part', async () => {
    render(<Page />);
    await viewerShown();
    expect(titles()).toEqual([{ parts: ['Pod web-0 in prod', 'prod'] }]);
  });

  it("runs the URL's filters and the user's, and names how much they show", async () => {
    render(<Page filters={[{ field: 'Os', values: ['linux'] }]} />);
    expect(await screen.findByTestId('log-viewer')).toHaveAttribute(
      'data-filters',
      JSON.stringify([{ field: 'Os', values: ['linux'] }]),
    );
    fireEvent.click(screen.getByRole('button', { name: 'filter n1' }));
    expect(screen.getByTestId('logs-filtered')).toHaveTextContent('1 of 3 containers');
  });

  it("runs the URL's grep", async () => {
    render(<Page grep="warn" />);
    expect(await screen.findByTestId('log-viewer')).toHaveAttribute('data-grep', 'warn');
  });

  it("runs the user's grep, and pushes no viewport, since no chat reads it", async () => {
    render(<Page />);
    await viewerShown();
    fireEvent.click(screen.getByRole('button', { name: 'apply panic' }));
    expect(screen.getByTestId('log-viewer')).toHaveAttribute('data-grep', 'panic');
    fireEvent.click(screen.getByRole('button', { name: 'select two' }));
    await blur();
    expect(pushes()).toEqual([]);
  });

  it('draws no cluster for one the map lacks', async () => {
    state.clusters = { clusters: [], phase: 'live' };
    render(<Page />);
    await viewerShown();
    expect(screen.queryByTestId('logs-window-cluster')).not.toBeInTheDocument();
    expect(titles()).toEqual([{ parts: ['Pod web-0 in prod', ''] }]);
  });

  it('says the view is not available for a kind with no logs', async () => {
    answering(() => Promise.resolve({ ...objectAnswer, resource: 'nodes', kind: 'Node' }));
    render(<Page />);
    expect(await screen.findByText('This log view is not available.')).toBeInTheDocument();
    expect(screen.queryByTestId('log-viewer')).not.toBeInTheDocument();
    expect(screen.getByTestId('logs-window-sources')).toHaveTextContent(/^web-0$/);
  });
});
