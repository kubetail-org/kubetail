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
import { fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { AppMode } from '@/lib/app-mode';
import type { ChatToolCall } from '@/lib/chats';
import type { FetchQuery } from '@/lib/log-viewer';
import type { LogsViewAction } from '@/lib/logs-view';
import { CardResizedContext } from '@/lib/transcript-scroll';
import { fakeLogWindows, stubResizeObserver } from '@/test-utils';

stubResizeObserver();

// The seam: the client the window builds reads nothing, and says what it was asked.
const { fetched } = vi.hoisted(() => ({ fetched: [] as FetchQuery[] }));
vi.mock('urql', () => ({ useClient: () => ({}) }));
// The source filter's list of containers, which the test sets.
const { scopeStreams } = vi.hoisted(() => ({
  scopeStreams: { current: null as import('@/lib/log-source-filter').ScopeStream[] | null },
}));
vi.mock('@/lib/log-source-filter', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/log-source-filter')>()),
  useLogsStreamCollectionWatch: () => scopeStreams.current,
}));
vi.mock('@/lib/logs-client', () => ({
  createLogsClient: () => ({
    fetch: (query: FetchQuery) => {
      fetched.push(query);
      return new Promise(() => {});
    },
    tail: () => () => {},
  }),
}));

const { LogWindowsContext } = await import('@/lib/log-windows');
const { windows, value: logWindows } = fakeLogWindows();
const { LogsViewCard } = await import('./view-card');

beforeEach(() => {
  windows.length = 0;
  logWindows.open.mockReset();
  logWindows.focus.mockReset();
  fetched.length = 0;
  resized.mockReset();
  vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockImplementation(heightOf);
});

const action: LogsViewAction = {
  sources: [
    {
      namespace: 'prod',
      kind: 'Deployment',
      name: 'web‮app',
      containers: ['app'],
      allContainers: false,
      previous: false,
      uid: '',
    },
    { namespace: 'prod', kind: 'Pod', name: 'db-0', containers: [], allContainers: false, previous: true, uid: '' },
  ],
  filters: [],
  grep: 'error',
  anchor: { kind: 'At', at: '2026-10-08T14:02:00Z' },
  pinToEnd: true,
  resolvedAt: '2026-10-08T14:04:00Z',
};

const call = {
  id: 'call-1',
  runID: 'run-1',
  toolUseID: 'tu-1',
  name: 'LogsView',
  contract: 'logsview/v1',
  arguments: {},
  status: 'Succeeded',
  runsOn: 'LocalServer',
  actionKind: 'LogsView',
  action: {
    description: 'Tail the app',
    command: null,
    read: null,
    write: null,
    edit: null,
    search: null,
    fetch: null,
    memory: null,
    delegate: null,
    kubeQuery: null,
    logsView: action,
    logsRead: null,
    logsWatch: null,
  },
  approval: null,
  sandbox: null,
  output: 'Viewing deployments/webapp in prod from 2026-10-08T14:02:00Z, pinned to the end.',
  background: null,
  agentCallID: null,
  sandboxActions: [],
} as ChatToolCall;

const logWindow = {
  type: 'call' as const,
  label: 'logs-1',
  clusterId: 'cluster-1',
  chatId: 'chat-1',
  callId: 'call-1',
  focusSeq: 1,
};

const tail: LogsViewAction = { ...action, anchor: { kind: 'Tail', at: null } };

// What the card tells the transcript of its growth.
const resized = vi.fn();

// A null cluster draws the card before the list watch names the chat's.
const card = ({
  mode = 'chat',
  clusterID = 'cluster-1',
  view = action,
  until = null,
}: {
  mode?: AppMode;
  clusterID?: string | null;
  view?: LogsViewAction;
  until?: string | null;
} = {}) => (
  <LogWindowsContext.Provider value={logWindows}>
    <CardResizedContext.Provider value={resized}>
      <LogsViewCard
        call={call}
        action={view}
        chatID="chat-1"
        clusterID={clusterID ?? undefined}
        mode={mode}
        until={until}
      />
    </CardResizedContext.Provider>
  </LogWindowsContext.Provider>
);
const draw = (props?: Parameters<typeof card>[0]) => render(card(props));

const live = () => screen.queryByTestId('logs-live');
const inline = () => screen.queryByTestId('logs-inline');

// jsdom lays nothing out: a card is as high as what it draws.
const LIVE = 420;
const PREVIEW = 290;
const IN_WINDOW = 90;
function heightOf(this: HTMLElement) {
  if (this.querySelector('[data-testid=logs-live]')) return LIVE;
  return this.querySelector('[data-testid=logs-inline]') ? PREVIEW : IN_WINDOW;
}

describe('LogsViewCard', () => {
  it('names the view, where it opened, the description and the receipt, every name spelled out', () => {
    const { container } = draw();
    expect(container).toHaveTextContent('Logs: Deployment web');
    expect(container).toHaveTextContent('app in prod (app) and 1 more');
    expect(container).toHaveTextContent('from 2026-10-08T14:02:00.000Z, pinned to the end, matching /error/');
    expect(container).toHaveTextContent('“Tail the app”');
    expect(container).toHaveTextContent(call.output);
    expect(container.querySelector('mark')).not.toBeNull();
  });

  it('Expand opens the call in a window', () => {
    draw();
    fireEvent.click(screen.getByRole('button', { name: 'Expand' }));
    expect(logWindows.open).toHaveBeenCalledWith({
      clusterId: 'cluster-1',
      chatId: 'chat-1',
      callId: 'call-1',
    });
  });

  it('is one row naming what it reads while a window shows its call', () => {
    windows.push(logWindow);
    draw();
    expect(screen.getByTestId('logs-moved')).toHaveTextContent(/^Deployment web.* and 1 more$/);
    expect(screen.queryByRole('button', { name: 'Expand' })).not.toBeInTheDocument();
    expect(inline()).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Move back to chat' }));
    expect(logWindows.close).toHaveBeenCalledWith('chat-1', 'call-1');
  });

  it('holds Expand until the chat’s cluster is known', () => {
    draw({ clusterID: null });
    expect(screen.getByRole('button', { name: 'Expand' })).toBeDisabled();
  });

  it('has no Expand on the dashboard', () => {
    draw({ mode: 'dashboard' });
    expect(screen.queryByRole('button', { name: 'Expand' })).not.toBeInTheDocument();
    expect(inline()).toBeInTheDocument();
  });

  it('draws the viewer on the newest pinned tail', () => {
    draw({ view: tail });
    expect(live()).toBeInTheDocument();
    expect(inline()).not.toBeInTheDocument();
    expect(fetched).toEqual([{ kind: 'Last', limit: 300 }]);
  });

  it('is the viewer alone, with Expand in its toolbar and one line under it naming what it reads', () => {
    const { container } = draw({ view: tail });
    const root = container.firstElementChild!;
    expect(root).not.toHaveClass('border');
    expect([...root.children].map((el) => el === live())).toEqual([true, false]);
    expect(root.lastElementChild).toHaveTextContent(/^Deployment web.* and 1 more$/);
    expect(root.lastElementChild!.querySelector('svg')).toBeInTheDocument();
    expect(root.querySelector('p')).toHaveClass('truncate');
    expect(root).not.toHaveTextContent('Tail the app');
    expect(root).not.toHaveTextContent(call.output);
    expect(live()).toContainElement(screen.getByRole('button', { name: 'Expand' }));
  });

  it('says on its source line how much of the view the filter shows', async () => {
    scopeStreams.current = [
      {
        namespace: 'prod',
        podName: 'web-0',
        containerName: 'app',
        source: 0,
        place: { nodeName: 'n1', region: '', zone: '', os: 'linux', arch: 'arm64' },
      },
      {
        namespace: 'prod',
        podName: 'web-0',
        containerName: 'sidecar',
        source: 0,
        place: { nodeName: 'n1', region: '', zone: '', os: 'linux', arch: 'arm64' },
      },
    ];
    const { container } = draw({ view: tail });
    const line = container.firstElementChild!.lastElementChild!;
    expect(line).not.toHaveTextContent('containers');
    fireEvent.click(screen.getByRole('button', { name: 'Filter' }));
    fireEvent.click(await screen.findByRole('checkbox', { name: 'app' }));
    expect(line).toHaveTextContent(/and 1 more · 1 of 2 containers$/);
    scopeStreams.current = null;
  });

  it.each([
    ['an older view', { view: tail, until: '2026-10-08T14:09:00Z' }],
    ['a tail that never ran', { view: { ...tail, pinToEnd: false } }],
    ['a view from the start', { view: { ...action, anchor: { kind: 'Head' as const, at: null } } }],
    ['a view at a moment', { view: action }],
  ])('draws the preview on %s', (_, props) => {
    draw(props);
    expect(inline()).toBeInTheDocument();
    expect(live()).not.toBeInTheDocument();
  });

  it('draws the preview on the dashboard, the newest pinned tail reading live', () => {
    draw({ view: tail, mode: 'dashboard' });
    expect(live()).not.toBeInTheDocument();
    expect(inline()).toBeInTheDocument();
    expect(fetched).toEqual([{ kind: 'Last', limit: 8 }]);
  });

  it('reads an older card up to the next view’s moment', () => {
    draw({ view: tail, until: '2026-10-08T14:09:00Z' });
    expect(fetched).toEqual([{ kind: 'At', at: '2026-10-08T14:09:00Z', limit: 8 }]);
  });

  it('draws the window empty until the chat’s cluster is known', () => {
    draw({ clusterID: null });
    expect(inline()).toBeInTheDocument();
    expect(fetched).toEqual([]);
  });

  it('reserves the viewer’s height until the chat’s cluster is known, reading nothing', () => {
    const { rerender } = draw({ view: tail, clusterID: null });
    expect(live()).toHaveStyle({ height: '360px' });
    expect(fetched).toEqual([]);
    rerender(card({ view: tail }));
    expect(live()).toHaveStyle({ height: '360px' });
    expect(resized).not.toHaveBeenCalled();
  });

  it('goes back to the preview, frozen, when a newer view arrives, and says how much it shrank', () => {
    const { rerender } = draw({ view: tail });
    rerender(card({ view: tail, until: '2026-10-08T14:09:00Z' }));
    expect(live()).not.toBeInTheDocument();
    expect(inline()).toBeInTheDocument();
    expect(fetched.at(-1)).toEqual({ kind: 'At', at: '2026-10-08T14:09:00Z', limit: 8 });
    expect(resized).toHaveBeenCalledExactlyOnceWith(inline()!.parentElement, PREVIEW - LIVE);
  });

  it('mounts a fresh viewer once its log window closes', () => {
    const { rerender } = draw({ view: tail });
    const first = live();
    windows.push(logWindow);
    rerender(card({ view: tail }));
    expect(live()).not.toBeInTheDocument();
    windows.length = 0;
    rerender(card({ view: tail }));
    expect(live()).toBeInTheDocument();
    expect(live()).not.toBe(first);
    expect(resized.mock.calls.map(([, grewBy]) => grewBy)).toEqual([IN_WINDOW - LIVE, LIVE - IN_WINDOW]);
  });
});
