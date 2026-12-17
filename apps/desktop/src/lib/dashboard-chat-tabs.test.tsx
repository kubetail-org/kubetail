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

import { renderWithRouter } from '@/test-utils';

const { useChatsMock, useActiveClusterMock } = vi.hoisted(() => ({
  useChatsMock: vi.fn(),
  useActiveClusterMock: vi.fn(),
}));

vi.mock('@/lib/chats', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/chats')>()),
  useChats: useChatsMock,
}));
vi.mock('@/lib/active-cluster', () => ({ useActiveCluster: useActiveClusterMock }));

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
  sandboxDisabled: false,
  networkEnabled: false,
});

// One reader of the set: the strip, the History popover and the pane each are one.
function Readout({ name }: { name: string }) {
  const { tabs, active } = useDashboardChatTabs();
  return (
    <>
      <div data-testid={`tabs-${name}`}>{tabs.map((tab) => tab.chat.id).join(',')}</div>
      <div data-testid={`active-${name}`}>{active ?? '(new)'}</div>
    </>
  );
}

function Probe() {
  const { open, close, newChat } = useDashboardChatTabs();
  return (
    <div>
      <Readout name="a" />
      <Readout name="b" />
      {['c1', 'c2', 'c3', 'fresh'].map((id) => (
        <div key={id}>
          <button type="button" onClick={() => open(id)}>
            open-{id}
          </button>
          <button type="button" onClick={() => close(id)}>
            close-{id}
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

function setChats(chats: ReturnType<typeof chat>[], phase = 'live', dropped = false) {
  useChatsMock.mockReturnValue({ chats, phase, dropped });
}

beforeEach(() => {
  vi.clearAllMocks();
  sessionStorage.clear();
  setChats([chat('c1'), chat('c2'), chat('c3')]);
  useActiveClusterMock.mockReturnValue({ clusterID: '1', phase: 'live' });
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

  it('closing the active chat whose tab is not drawn leaves the new chat', async () => {
    setChats([chat('c1'), chat('c2', '2')]);
    store(['c1']);
    await renderWithRouter(buildTree(), '/dashboard?chat=c2');
    expect(tabs()).toBe('c1');
    await press('close-c2');
    expect(tabs()).toBe('c1');
    expect(active()).toBe('(new)');
    expect(stored()).toEqual(['c1']);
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

  // A dropped row looks like a deleted chat; only a replay with nothing dropped can say.
  it('keeps a saved tab missing from a list that dropped a change, until a whole replay', async () => {
    store(['c1', 'c2']);
    setChats([chat('c1')], 'live', true);
    await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await press('new');
    expect(stored()).toEqual(['c1', 'c2']);

    setChats([chat('c1'), chat('c2')]);
    await press('open-c1');
    expect(tabs()).toBe('c1,c2');

    setChats([chat('c1')]);
    await press('new');
    expect(stored()).toEqual(['c1']);
  });

  it('keeps the tab of a chat that reaches the URL before the list, through a switch away', async () => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await act(async () => router.history.push('/dashboard?chat=fresh'));
    await press('open-c1');
    expect(stored()).toEqual(['c1', 'fresh']);

    // Its Added frame lands after the switch.
    setChats([chat('c1'), chat('c2'), chat('c3'), chat('fresh')]);
    await press('new');
    expect(tabs()).toBe('c1,fresh');
  });

  it("keeps an inactive tab its list's snapshot predates", async () => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await act(async () => router.history.push('/dashboard?chat=fresh'));
    await press('open-c1');
    // The same list, whole and still without the chat, draws again.
    await press('open-c2');
    expect(stored()).toEqual(['c1', 'fresh', 'c2']);
  });

  it.each([
    ['its snapshot still arriving', 'connecting', false],
    ['a change dropped', 'live', true],
  ])('keeps a waiting tab through a list with %s', async (_, phase, dropped) => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await act(async () => router.history.push('/dashboard?chat=fresh'));
    await press('open-c1');

    setChats([chat('c1')], phase, dropped);
    await press('new');
    expect(stored()).toEqual(['c1', 'fresh']);
  });

  // Once the list has held a chat, its absence is a deletion again.
  it('drops the tab of a chat deleted after its wait ended', async () => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard?chat=c1');
    await act(async () => router.history.push('/dashboard?chat=fresh'));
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
    await renderWithRouter(buildTree(), '/dashboard?chat=fresh');
    await press('close-fresh');
    expect(active()).toBe('(new)');
    expect(stored()).toEqual([]);

    await press('open-c1');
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

    useActiveClusterMock.mockReturnValue({ clusterID: '2', phase: 'live' });
    await renderWithRouter(buildTree(), '/dashboard');
    expect(tabs()).toBe('c2');
  });

  it('holds the cluster through a reconnect of the clusters watch', async () => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard');
    await press('open-c1');
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, phase: 'connecting' });
    await press('open-c2');
    expect(tabs()).toBe('c1,c2');
    expect(searchOf(router)).toEqual({ chat: 'c2' });
  });

  it('holds the cluster through a failed replay of the clusters watch', async () => {
    store(['c1', 'c2']);
    await renderWithRouter(buildTree(), '/dashboard');
    expect(tabs()).toBe('c1,c2');
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, phase: 'connecting' });
    await press('open-c1');
    useActiveClusterMock.mockReturnValue({ clusterID: undefined, phase: 'failed' });
    await press('open-c2');
    expect(tabs()).toBe('c1,c2');
    useActiveClusterMock.mockReturnValue({ clusterID: '1', phase: 'live' });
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
