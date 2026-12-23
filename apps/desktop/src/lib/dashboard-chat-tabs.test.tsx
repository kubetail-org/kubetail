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

import { Outlet, createRootRoute, createRoute } from '@tanstack/react-router';
import type { AnyRouter } from '@tanstack/react-router';
import { act, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { renderWithRouter, capabilitiesOf } from '@/test-utils';

const { useChatsMock, useActiveClusterMock } = vi.hoisted(() => ({
  useChatsMock: vi.fn(),
  useActiveClusterMock: vi.fn(),
}));

vi.mock('@/lib/chats', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/chats')>()),
  useChats: useChatsMock,
}));
// A test sets the resolved cluster; `scopeID` follows it unless the test names the param.
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => {
    const cluster = useActiveClusterMock();
    return { scopeID: cluster.clusterID, ...cluster };
  },
}));

const { DASHBOARD_CHAT_TABS_STORAGE_KEY, DashboardChatTabsProvider, useDashboardChatTabs } =
  await import('./dashboard-chat-tabs');

// Helpers -------------------------------------------------------------

const chat = (id: string, clusterID = '1', mode = 'Dashboard') => ({
  id,
  title: `title ${id}`,
  mode,
  clusterID,
  createdAt: '2026-09-01T00:00:00Z',
  updatedAt: '2026-09-01T10:00:00Z',
  awaitingApproval: false,
  sandbox: { enabled: true, capabilities: capabilitiesOf(false) },
});

// One reader of the set: the strip, the History popover and the pane each are one.
function Readout({ name }: { name: string }) {
  const { tabs, active, activeChat, activeAbsence } = useDashboardChatTabs();
  return (
    <>
      <div data-testid={`tabs-${name}`}>{tabs.map((tab) => tab.chat.id).join(',')}</div>
      <div data-testid={`active-${name}`}>{active ?? '(new)'}</div>
      <div data-testid={`active-chat-${name}`}>{activeChat?.title ?? '(none)'}</div>
      <div data-testid={`active-absence-${name}`}>{activeAbsence ?? '(none)'}</div>
    </>
  );
}

function Probe() {
  const { open, markDeleted, close, newChat } = useDashboardChatTabs();
  return (
    <div>
      <Readout name="a" />
      <Readout name="b" />
      {['c1', 'c2', 'c3', 'fresh', 'gone'].map((id) => (
        <div key={id}>
          <button type="button" onClick={() => open(id)}>
            open-{id}
          </button>
          <button type="button" onClick={() => close(id)}>
            close-{id}
          </button>
          <button type="button" onClick={() => markDeleted(id)}>
            deleted-{id}
          </button>
        </div>
      ))}
      <button type="button" onClick={newChat}>
        new
      </button>
    </div>
  );
}

// The provider sits above the routes, as `AppLayout` holds it; `/elsewhere` draws no
// reader, as a window with its right sidebar closed does.
function buildTree() {
  const root = createRootRoute({
    component: () => (
      <DashboardChatTabsProvider>
        <Outlet />
      </DashboardChatTabsProvider>
    ),
  });
  const validateSearch = (s: Record<string, unknown>) => s as { chat?: string; resource?: string };
  const page = createRoute({ getParentRoute: () => root, path: '/dashboard', validateSearch, component: Probe });
  const elsewhere = createRoute({
    getParentRoute: () => root,
    path: '/elsewhere',
    validateSearch,
    component: () => null,
  });
  return root.addChildren([page, elsewhere]);
}

const tabs = () => screen.getByTestId('tabs-a').textContent;
const active = () => screen.getByTestId('active-a').textContent;
const store = (ids: unknown[]) => sessionStorage.setItem(DASHBOARD_CHAT_TABS_STORAGE_KEY, JSON.stringify(ids));
const stored = () => JSON.parse(sessionStorage.getItem(DASHBOARD_CHAT_TABS_STORAGE_KEY) ?? 'null') as unknown;
const press = (name: string) => act(async () => screen.getByText(name).click());
const searchOf = (router: AnyRouter) => router.state.location.search as Record<string, unknown>;

const absence = () => screen.getByTestId('active-absence-a').textContent;

function setChats(chats: ReturnType<typeof chat>[], phase = 'live') {
  useChatsMock.mockReturnValue({ chats, phase });
}

beforeEach(() => {
  vi.clearAllMocks();
  sessionStorage.clear();
  setChats([chat('c1'), chat('c2'), chat('c3')]);
  useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'live' });
});

// Tests ---------------------------------------------------------------

describe('useDashboardChatTabs', () => {
  it('starts with no tabs and the new chat active', async () => {
    await renderWithRouter(buildTree(), '/dashboard');
    expect(tabs()).toBe('');
    expect(active()).toBe('(new)');
    expect(stored()).toEqual([]);
  });

  it('adds a tab for the chat the URL names', async () => {
    await renderWithRouter(buildTree(), '/dashboard?chat=c2');
    expect(tabs()).toBe('c2');
    expect(active()).toBe('c2');
    expect(stored()).toEqual(['c2']);
  });

  it('keeps the set from the window session, in the order the tabs were opened', async () => {
    store(['c3', 'c1']);
    await renderWithRouter(buildTree(), '/dashboard?chat=c2');
    expect(tabs()).toBe('c3,c1,c2');
  });

  it.each([
    ['bad JSON', '{'],
    ['an object', '{"c1":true}'],
    ['a number', '7'],
  ])('reads %s as an empty set', async (_, value) => {
    sessionStorage.setItem(DASHBOARD_CHAT_TABS_STORAGE_KEY, value);
    await renderWithRouter(buildTree(), '/dashboard');
    expect(tabs()).toBe('');
  });

  it('drops entries that are not ids, and repeats', async () => {
    store(['c1', 3, '', null, 'c1', 'c2']);
    await renderWithRouter(buildTree(), '/dashboard');
    expect(tabs()).toBe('c1,c2');
  });

  it('opens a tab by pushing the chat param, keeping the rest of the search', async () => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard?resource=pods');
    await press('open-c1');
    expect(searchOf(router)).toEqual({ resource: 'pods', chat: 'c1' });
    expect(tabs()).toBe('c1');

    await press('open-c2');
    expect(tabs()).toBe('c1,c2');
    expect(active()).toBe('c2');

    // A pushed navigation: Back returns to the first chat, whose tab stays.
    await act(async () => router.history.back());
    expect(active()).toBe('c1');
    expect(tabs()).toBe('c1,c2');
  });

  it('opening the active tab navigates nowhere', async () => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    const before = router.history.length;
    await press('open-c1');
    expect(router.history.length).toBe(before);
  });

  it('clears the chat param for a new chat, and keeps the tabs', async () => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard?chat=c1&resource=pods');
    await press('new');
    expect(searchOf(router)).toEqual({ resource: 'pods' });
    expect(active()).toBe('(new)');
    expect(tabs()).toBe('c1');

    // Already on the new chat: nothing to do.
    const before = router.history.length;
    await press('new');
    expect(router.history.length).toBe(before);
  });

  it('closing the active tab activates its right neighbour', async () => {
    store(['c1', 'c2', 'c3']);
    await renderWithRouter(buildTree(), '/dashboard?chat=c2');
    await press('close-c2');
    expect(tabs()).toBe('c1,c3');
    expect(active()).toBe('c3');
    expect(stored()).toEqual(['c1', 'c3']);
  });

  it('closing the last tab while active activates its left neighbour', async () => {
    store(['c1', 'c2']);
    await renderWithRouter(buildTree(), '/dashboard?chat=c2');
    await press('close-c2');
    expect(tabs()).toBe('c1');
    expect(active()).toBe('c1');
  });

  it('closing the only tab leaves the new chat', async () => {
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('close-c1');
    expect(tabs()).toBe('');
    expect(active()).toBe('(new)');
  });

  // The strip draws it after the tabs, so the last tab is its neighbour.
  it('closing the active chat whose tab is not drawn activates the last tab', async () => {
    setChats([chat('c1'), chat('c2'), chat('c3', '2')]);
    store(['c1', 'c2']);
    await renderWithRouter(buildTree(), '/dashboard?chat=c3');
    expect(tabs()).toBe('c1,c2');
    await press('close-c3');
    expect(tabs()).toBe('c1,c2');
    expect(active()).toBe('c2');
    expect(stored()).toEqual(['c1', 'c2']);
  });

  it('closing the active chat whose tab is not drawn, with no tabs, leaves the new chat', async () => {
    setChats([chat('c2', '2')]);
    await renderWithRouter(buildTree(), '/dashboard?chat=c2');
    await press('close-c2');
    expect(active()).toBe('(new)');
    expect(stored()).toEqual([]);
  });

  // Deleted from another window: the tab says so when the pane does, after the list's Bookmark.
  it('says the active chat is deleted once a listed snapshot lacks it', async () => {
    setChats([], 'connecting');
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    expect(absence()).toBe('loading');

    setChats([chat('c1'), chat('c2')]);
    await press('close-c3');
    expect(absence()).toBe('(none)');

    setChats([chat('c2')]);
    await press('close-c3');
    expect(absence()).toBe('deleted');
  });

  // A refused replay drops the list: it no longer says the chat exists, nor that it is gone.
  it('says the read failed, not that the chat is deleted, while a refused replay holds no list', async () => {
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    expect(absence()).toBe('(none)');

    setChats([], 'failed');
    await press('close-c3');
    expect(absence()).toBe('failed');
  });

  it('says the chats read failed when it is refused before the Bookmark, and loads once it answers', async () => {
    setChats([], 'failed');
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    expect(absence()).toBe('failed');

    setChats([chat('c1')]);
    await press('close-c3');
    expect(absence()).toBe('(none)');
  });

  // The URL names a chat deleted while the window was closed.
  it('says a reloaded chat is deleted once its pane finds it so', async () => {
    setChats([], 'connecting');
    await renderWithRouter(buildTree(), '/dashboard?chat=gone');
    expect(absence()).toBe('loading');

    setChats([chat('c1')]);
    await press('close-c3');
    expect(absence()).toBe('loading');

    await press('deleted-gone');
    expect(absence()).toBe('deleted');
  });

  // The pane's own list answered; this one failed before its Bookmark.
  it('takes the pane’s word on a deletion before its own list answers', async () => {
    setChats([], 'failed');
    await renderWithRouter(buildTree(), '/dashboard?chat=gone');
    expect(absence()).toBe('failed');

    await press('deleted-gone');
    expect(absence()).toBe('deleted');
  });

  it('closing an inactive tab leaves the active chat alone', async () => {
    store(['c1', 'c2']);
    const { router } = await renderWithRouter(buildTree(), '/dashboard?chat=c2');
    const before = router.history.length;
    await press('close-c1');
    expect(tabs()).toBe('c2');
    expect(active()).toBe('c2');
    expect(router.history.length).toBe(before);
  });

  it('Back to a chat whose tab was closed opens it again', async () => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('open-c2');
    await press('close-c1');
    expect(tabs()).toBe('c2');

    await act(async () => router.history.back());
    expect(active()).toBe('c1');
    expect(tabs()).toBe('c2,c1');
  });

  it('waits for the list before dropping a tab whose chat is missing', async () => {
    store(['c1', 'gone']);
    setChats([], 'connecting');
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    expect(stored()).toEqual(['c1', 'gone']);

    // The Bookmark lands; any navigation draws the hook again.
    setChats([chat('c1')]);
    await press('new');
    expect(tabs()).toBe('c1');
    expect(stored()).toEqual(['c1']);
  });

  it('keeps every saved tab through a list watch that fails before its Bookmark', async () => {
    store(['c1', 'c2', 'c3']);
    setChats([chat('c1')], 'failed');
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('new');
    expect(stored()).toEqual(['c1', 'c2', 'c3']);

    // The retry's snapshot lands whole.
    setChats([chat('c1'), chat('c2'), chat('c3')]);
    await press('open-c2');
    expect(tabs()).toBe('c1,c2,c3');
    expect(stored()).toEqual(['c1', 'c2', 'c3']);
  });

  it('keeps the tab of a chat that reaches the URL before the list, through a switch away', async () => {
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('open-fresh');
    await press('open-c1');
    expect(stored()).toEqual(['c1', 'fresh']);

    // Its Added frame lands after the switch.
    setChats([chat('c1'), chat('c2'), chat('c3'), chat('fresh')]);
    await press('new');
    expect(tabs()).toBe('c1,fresh');
  });

  it("keeps an inactive tab its list's snapshot predates", async () => {
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('open-fresh');
    await press('open-c1');
    // The same list, whole and still without the chat, draws again.
    await press('open-c2');
    expect(stored()).toEqual(['c1', 'fresh', 'c2']);
  });

  it('keeps a waiting tab through a list with its snapshot still arriving', async () => {
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('open-fresh');
    await press('open-c1');

    setChats([chat('c1')], 'connecting');
    await press('new');
    expect(stored()).toEqual(['c1', 'fresh']);
  });

  // Once the list has held a chat, its absence is a deletion again.
  it('drops the tab of a chat deleted after its wait ended', async () => {
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('open-fresh');
    await press('open-c1');
    expect(stored()).toEqual(['c1', 'fresh']);

    // Its Added frame, then its Deleted frame, on the same connection.
    setChats([chat('c1'), chat('fresh')]);
    await press('new');
    expect(tabs()).toBe('c1,fresh');
    setChats([chat('c1')]);
    await press('open-c1');
    expect(tabs()).toBe('c1');
    expect(stored()).toEqual(['c1']);
  });

  it('closing a waiting tab takes it out of the set', async () => {
    await renderWithRouter(buildTree(), '/dashboard');
    await press('open-fresh');
    await press('close-fresh');
    expect(active()).toBe('(new)');
    expect(stored()).toEqual([]);

    await press('open-c1');
    expect(stored()).toEqual(['c1']);
  });

  // Created here or in another window: the list's Bookmark predates the chat, and its
  // Added frame lands after the URL.
  it('says a chat the list lags behind is loading, not deleted, until the list holds it', async () => {
    await renderWithRouter(buildTree(), '/dashboard');
    await press('open-fresh');
    expect(absence()).toBe('loading');

    setChats([chat('c1'), chat('fresh')]);
    await press('close-c3');
    expect(absence()).toBe('(none)');
  });

  // A History row names a chat another window just created, before this list's Added.
  it('keeps the tab of a chat the list lags behind through a switch away, until it lands', async () => {
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('open-fresh');
    await press('open-c1');
    expect(stored()).toEqual(['c1', 'fresh']);

    setChats([chat('c1'), chat('fresh')]);
    await press('new');
    expect(tabs()).toBe('c1,fresh');
  });

  // Back to a chat deleted meanwhile.
  it('ends the wait when the pane finds the chat deleted, and drops its tab after a switch away', async () => {
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('open-gone');
    expect(absence()).toBe('loading');

    await press('deleted-gone');
    expect(absence()).toBe('deleted');
    await press('open-c1');
    expect(stored()).toEqual(['c1']);

    // Back to it waits again, until its pane says so again.
    await press('open-gone');
    expect(absence()).toBe('loading');
    await press('deleted-gone');
    expect(absence()).toBe('deleted');
  });

  it('ignores a deletion for an id that is not waiting', async () => {
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('deleted-c2');
    expect(absence()).toBe('(none)');
    expect(stored()).toEqual(['c1']);
  });

  // The wait is the window's memory, so a stored id starts with none.
  it('drops a stored id that never reached the list, after a reload', async () => {
    store(['c1', 'never']);
    await renderWithRouter(buildTree(), '/dashboard');
    expect(tabs()).toBe('c1');
    expect(stored()).toEqual(['c1']);
  });

  it('keeps the active chat until its pane says it is gone', async () => {
    // A chat just created can reach the URL before it reaches the list.
    await renderWithRouter(buildTree(), '/dashboard?chat=fresh');
    expect(stored()).toEqual(['fresh']);
    expect(tabs()).toBe('');
  });

  it('shows only the dashboard chats of the window cluster, and keeps the rest', async () => {
    setChats([chat('c1'), chat('c2', '2'), chat('c3', '1', 'Chat')]);
    store(['c1', 'c2', 'c3']);
    const { unmount } = await renderWithRouter(buildTree(), '/dashboard');
    expect(tabs()).toBe('c1');
    expect(stored()).toEqual(['c1', 'c2', 'c3']);
    unmount();

    useActiveClusterMock.mockReturnValue({ clusterID: '2', known: true, phase: 'live' });
    await renderWithRouter(buildTree(), '/dashboard');
    expect(tabs()).toBe('c2');
  });

  // A chat of another cluster or mode keeps its title and status out of the strip.
  it('gives the active chat only while its tab would draw it', async () => {
    setChats([chat('c1'), chat('c2', '2'), chat('c3', '1', 'Chat')]);
    const { router } = await renderWithRouter(buildTree(), '/dashboard');
    const activeChat = () => screen.getByTestId('active-chat-a').textContent;
    expect(activeChat()).toBe('(none)');
    expect(absence()).toBe('(none)');

    await act(async () => router.history.push('/dashboard?chat=c1'));
    expect(activeChat()).toBe('title c1');
    expect(absence()).toBe('(none)');

    await act(async () => router.history.push('/dashboard?chat=c2'));
    expect(activeChat()).toBe('(none)');
    expect(absence()).toBe('elsewhere');

    await act(async () => router.history.push('/dashboard?chat=c3'));
    expect(activeChat()).toBe('(none)');
    expect(absence()).toBe('elsewhere');
  });

  // The URL names the window's cluster before its record arrives.
  it("draws the param's cluster's tabs before any clusters frame", async () => {
    setChats([chat('c1'), chat('c2', '2')]);
    store(['c1', 'c2']);
    useActiveClusterMock.mockReturnValue({ scopeID: '2', clusterID: undefined, known: true, phase: 'connecting' });
    await renderWithRouter(buildTree(), '/dashboard');
    expect(tabs()).toBe('c2');
  });

  // Before the clusters watch answers, every chat looks like another cluster's.
  it('says a listed chat is loading until the clusters watch answers', async () => {
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'connecting' });
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    expect(absence()).toBe('loading');

    useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'live' });
    await press('close-c3');
    expect(absence()).toBe('(none)');
  });

  // The chat is listed, but no cluster can be named to say whether it is the window's.
  it('says the clusters read failed for a listed chat when it is refused before the Bookmark', async () => {
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'failed' });
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    expect(absence()).toBe('failed');
    expect(screen.getByTestId('active-chat-a').textContent).toBe('(none)');
  });

  it('says the read failed for a chat the chats read has yet to deliver once the clusters read fails', async () => {
    setChats([], 'connecting');
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'failed' });
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    expect(absence()).toBe('failed');

    await press('deleted-c1');
    expect(absence()).toBe('deleted');
  });

  // Its kube context removed, with no default: the pane says the chat is another cluster's.
  it('says a listed chat is elsewhere in a window the clusters watch gives no cluster', async () => {
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: true, phase: 'live' });
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    expect(absence()).toBe('elsewhere');
  });

  // The clusters list holds the window's cluster through its replay.
  it('keeps its tabs through a reconnect of the clusters watch', async () => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard');
    await press('open-c1');
    useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'reconnecting' });
    await press('open-c2');
    expect(tabs()).toBe('c1,c2');
    expect(searchOf(router)).toEqual({ chat: 'c2' });
  });

  // A refused replay holds no cluster, so no chat can be said to be the window's.
  it('draws no tab while a refused clusters replay names no cluster, and keeps the set', async () => {
    store(['c1', 'c2']);
    await renderWithRouter(buildTree(), '/dashboard');
    expect(tabs()).toBe('c1,c2');
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, known: false, phase: 'failed' });
    await press('open-c2');
    expect(tabs()).toBe('');
    useActiveClusterMock.mockReturnValue({ clusterID: '1', known: true, phase: 'live' });
    await press('new');
    expect(tabs()).toBe('c1,c2');
  });

  it('gives every reader the same set', async () => {
    const both = () => [tabs(), screen.getByTestId('tabs-b').textContent];
    await renderWithRouter(buildTree(), '/dashboard');
    await press('open-c1');
    await press('open-c2');
    expect(both()).toEqual(['c1,c2', 'c1,c2']);

    await press('close-c1');
    expect(both()).toEqual(['c2', 'c2']);
    expect(screen.getByTestId('active-b')).toHaveTextContent('c2');
    expect(stored()).toEqual(['c2']);
  });

  it('opens tabs for navigations made while nothing draws them', async () => {
    const { router } = await renderWithRouter(buildTree(), '/elsewhere');
    await act(async () => router.history.push('/elsewhere?chat=c1'));
    await act(async () => router.history.push('/elsewhere?chat=c2'));
    await act(async () => router.history.back());
    expect(stored()).toEqual(['c1', 'c2']);

    await act(async () => router.history.push('/dashboard?chat=c1'));
    expect(tabs()).toBe('c1,c2');
  });

  it('keeps the set in memory when the session store refuses a write', async () => {
    const setItem = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('full', 'QuotaExceededError');
    });
    try {
      await renderWithRouter(buildTree(), '/dashboard');
      await press('open-c1');
      await press('open-c2');
      expect(tabs()).toBe('c1,c2');
      expect(sessionStorage.getItem(DASHBOARD_CHAT_TABS_STORAGE_KEY)).toBeNull();
    } finally {
      setItem.mockRestore();
    }
  });

  it('refuses a reader outside the provider', () => {
    // React logs the throw before rethrowing it.
    const error = vi.spyOn(console, 'error').mockImplementation(() => {});
    expect(() => render(<Readout name="a" />)).toThrow(/DashboardChatTabsProvider/);
    error.mockRestore();
  });
});
