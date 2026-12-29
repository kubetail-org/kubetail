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
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { stubResizeObserver } from '@/test-utils';

// The seams: the route's params, the window's cluster and its watch's phase, the cluster the
// pane draws the routed chat in, the memories watch (recording which cluster it was asked
// for) and the dialog host.
const { state, openDialog } = vi.hoisted(() => ({
  state: {
    params: { chatId: undefined as string | undefined },
    activeID: undefined as string | undefined,
    scopeID: undefined as string | undefined,
    standing: 'ready',
    clusterPhase: 'live',
    drawnIn: null as string | null,
    memories: [] as unknown[],
    phase: 'live',
    watched: [] as (string | undefined)[],
  },
  openDialog: vi.fn(),
}));
vi.mock('@tanstack/react-router', () => ({ useParams: () => state.params }));
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => ({
    clusterID: state.activeID,
    scopeID: state.scopeID ?? state.activeID,
    standing: state.standing,
    ready: state.standing === 'ready',
    phase: state.clusterPhase,
  }),
}));
vi.mock('@/lib/routed-chat', () => ({
  useRoutedChatCluster: (chatID: string | undefined) => (chatID === state.params.chatId ? state.drawnIn : null),
}));
vi.mock('@/lib/dialog', () => ({ useDialog: () => ({ openDialog }) }));
vi.mock('@/lib/memories', () => ({
  useMemories: (clusterID: string | undefined) => {
    state.watched.push(clusterID);
    return { memories: state.memories, phase: state.phase };
  },
}));

vi.mock('./context-panel-permissions', () => ({
  ContextPanelPermissions: ({ chatID, clusterID }: { chatID: string | undefined; clusterID: string | undefined }) => (
    <p>
      Permissions of {chatID ?? 'new chat'} on {clusterID}
    </p>
  ),
}));

vi.mock('./running-dock', () => ({
  RunningDock: ({ chatID }: { chatID: string | null | undefined }) => <p>Running work of {String(chatID)}</p>,
}));

stubResizeObserver();

const { ContextPanel } = await import('./context-panel');

const memoryRow = () => screen.getByRole('button', { name: /^Memory/ });
const workspaceRow = () => screen.getByText('Workspace').closest('li');
const lastWatched = () => state.watched.at(-1);

beforeEach(() => {
  state.params = { chatId: 'chat-1' };
  state.activeID = 'cluster-a';
  state.scopeID = undefined;
  state.standing = 'ready';
  state.clusterPhase = 'live';
  state.drawnIn = 'cluster-a';
  state.memories = [{ id: 'm1' }, { id: 'm2' }, { id: 'm3' }];
  state.phase = 'live';
  state.watched = [];
  openDialog.mockClear();
});

describe('ContextPanel', () => {
  it('lists the instructions, the memories and the workspace under its heading', () => {
    render(<ContextPanel />);
    expect(screen.getByRole('region', { name: 'Context' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Instructions' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Memory 3' })).toBeInTheDocument();
    expect(workspaceRow()).toHaveTextContent('Workspace This chat');
  });

  it('opens Settings › Memory on the chat’s cluster from Instructions and from Memory', () => {
    render(<ContextPanel />);
    fireEvent.click(screen.getByRole('button', { name: 'Instructions' }));
    fireEvent.click(memoryRow());
    expect(openDialog.mock.calls).toEqual([
      ['settings', { tab: 'Memory', clusterId: 'cluster-a' }],
      ['settings', { tab: 'Memory', clusterId: 'cluster-a' }],
    ]);
  });

  // A held record is still the window's cluster, whatever stops a turn on it.
  it('opens Settings › Memory on its cluster’s ID when that cluster is disabled', () => {
    state.standing = 'disabled';
    render(<ContextPanel />);
    fireEvent.click(memoryRow());
    expect(openDialog).toHaveBeenCalledWith('settings', { tab: 'Memory', clusterId: 'cluster-a' });
  });

  // The URL names the cluster before its record arrives, and may name one that never does.
  it('subscribes no memory watch before the record is held', () => {
    state.activeID = undefined;
    state.scopeID = 'cluster-a';
    state.standing = 'connecting';
    state.clusterPhase = 'connecting';
    render(<ContextPanel />);
    expect(state.watched.every((id) => id === undefined)).toBe(true);
  });

  it('draws the workspace as a line, not a control', () => {
    render(<ContextPanel />);
    expect(screen.queryByRole('button', { name: /Workspace/ })).not.toBeInTheDocument();
  });

  it('counts the memories of the window’s cluster, the one chat mode draws the chat in', () => {
    render(<ContextPanel />);
    expect(lastWatched()).toBe('cluster-a');
  });

  it.each(['connecting', 'failed'])('hides the count until the memories watch’s first snapshot (%s)', (phase) => {
    state.phase = phase;
    render(<ContextPanel />);
    expect(memoryRow()).toHaveAccessibleName('Memory');
  });

  it('keeps the last count while the memories watch reconnects', () => {
    state.phase = 'reconnecting';
    render(<ContextPanel />);
    expect(memoryRow()).toHaveAccessibleName('Memory 3');
  });

  // On /chat, with no cluster in the window: every cluster's Settings opens only once
  // the clusters snapshot says there is none.
  it('on a new chat in a window with no cluster, opens every cluster’s Settings after a complete snapshot', () => {
    state.params = { chatId: undefined };
    state.activeID = undefined;
    state.standing = 'none-selected';
    render(<ContextPanel />);
    fireEvent.click(memoryRow());
    expect(openDialog).toHaveBeenCalledWith('settings', 'Memory');
  });

  // The URL names a cluster the list does not hold: an edit must not land on every cluster.
  it('on a new chat, opens nothing while the window’s cluster is gone', () => {
    state.params = { chatId: undefined };
    state.activeID = undefined;
    state.standing = 'gone';
    render(<ContextPanel />);
    expect(screen.queryByRole('button', { name: /Instructions|Memory/ })).not.toBeInTheDocument();
  });

  it.each(['connecting', 'failed'])('on a new chat, opens nothing until the clusters snapshot (%s)', (clusterPhase) => {
    state.params = { chatId: undefined };
    state.activeID = undefined;
    state.standing = 'connecting';
    state.clusterPhase = clusterPhase;
    render(<ContextPanel />);
    expect(screen.queryByRole('button', { name: /Instructions|Memory/ })).not.toBeInTheDocument();
  });

  it('shows nothing of a chat its pane does not draw', () => {
    state.drawnIn = null;
    render(<ContextPanel />);
    expect(screen.queryByRole('button', { name: /Instructions|Memory/ })).not.toBeInTheDocument();
    expect(screen.getByText('Memory').closest('li')).toHaveTextContent(/^Memory\s*$/);
    expect(workspaceRow()).toHaveTextContent(/^Workspace\s*$/);
  });

  // The pane's report lands a commit after the window's cluster moves: until it does, it
  // names the cluster the window left.
  it.each([
    ['resets', undefined, 'connecting'],
    ['moves to another cluster', 'cluster-b', 'live'],
  ])('opens nothing on a stale report while the window’s cluster %s', (_, activeID, clusterPhase) => {
    state.activeID = activeID;
    state.clusterPhase = clusterPhase;
    render(<ContextPanel />);
    expect(screen.queryByRole('button', { name: /Instructions|Memory/ })).not.toBeInTheDocument();
  });

  // The sidebar does not scroll, so the panel scrolls its own rows into reach.
  // The dock sits below the scroller, so a card coming or going moves nothing in it.
  it('scrolls Context and Permissions apart from the running dock pinned below them', () => {
    render(<ContextPanel />);
    const scroller = screen.getByText('Permissions of chat-1 on cluster-a').parentElement?.parentElement;
    // It keeps a floor, so the dock grown tall leaves its last rows in reach.
    expect(scroller).toHaveClass('min-h-24', 'flex-1', 'overflow-y-auto');
    expect(scroller).toContainElement(screen.getByRole('heading', { name: 'Context' }));
    const dock = screen.getByText('Running work of chat-1');
    expect(scroller).not.toContainElement(dock);
    expect(scroller?.nextElementSibling).toBe(dock);
  });

  it('draws the running dock of a new chat, which runs nothing yet', () => {
    state.params = { chatId: undefined };
    render(<ContextPanel />);
    expect(screen.getByText('Running work of null')).toBeInTheDocument();
  });

  it('draws the running dock of no chat for a chat its pane draws on another cluster', () => {
    state.drawnIn = 'cluster-b';
    render(<ContextPanel />);
    expect(screen.getByText('Running work of undefined')).toBeInTheDocument();
  });

  it('shows the permissions of an open chat drawn on the window’s cluster', () => {
    render(<ContextPanel />);
    expect(screen.getByText('Permissions of chat-1 on cluster-a')).toBeInTheDocument();
  });

  it('shows the permissions of a chat not yet started', () => {
    state.params = { chatId: undefined };
    render(<ContextPanel />);
    expect(screen.getByText('Permissions of new chat on cluster-a')).toBeInTheDocument();
  });

  it.each([
    ['a chat its pane does not draw', 'chat-1', null],
    ['a chat of another cluster', 'chat-1', 'cluster-b'],
  ])('shows no permissions for %s', (_, chatId, drawnIn) => {
    state.params = { chatId };
    state.drawnIn = drawnIn;
    render(<ContextPanel />);
    expect(screen.queryByText(/^Permissions of/)).not.toBeInTheDocument();
  });

  it('on a chat not yet started, reads the window’s cluster and names the workspace a new chat', () => {
    state.params = { chatId: undefined };
    render(<ContextPanel />);
    expect(lastWatched()).toBe('cluster-a');
    expect(workspaceRow()).toHaveTextContent('Workspace New chat');
  });

  it('opens the add-context popup from Add', async () => {
    render(<ContextPanel />);
    await userEvent.click(screen.getByRole('button', { name: 'Add context' }));
    expect(await screen.findByText(/Attach files and folders with the plus button/)).toBeInTheDocument();
  });
});
