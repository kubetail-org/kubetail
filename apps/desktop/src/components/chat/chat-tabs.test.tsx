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

import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

// The set and its moves have a suite of their own (`dashboard-chat-tabs.test.tsx`); here
// the strip draws what it is handed and reports what it asks for.
const { tabsState } = vi.hoisted(() => ({
  tabsState: {
    tabs: [] as { chat: Record<string, unknown> }[],
    active: undefined as string | undefined,
    activeChat: undefined as Record<string, unknown> | undefined,
    activeAbsence: undefined as string | undefined,
    open: vi.fn(),
    close: vi.fn(),
    newChat: vi.fn(),
  },
}));
vi.mock('@/lib/dashboard-chat-tabs', () => ({ useDashboardChatTabs: () => tabsState }));

// The list has a suite of its own; here it is a row whose link the popover watches for, and
// the row's real menu and delete confirm, which portal outside the popover as the list's do.
const { navProps, deleteMock } = vi.hoisted(() => ({
  navProps: { current: null as Record<string, unknown> | null },
  deleteMock: vi.fn(),
}));
vi.mock('urql', () => ({ useMutation: () => [{ fetching: false }, deleteMock] }));
vi.mock('@/gql', () => ({ graphql: () => ({}) }));
vi.mock('./chat-nav', async () => {
  const { useState } = await import('react');
  const { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } =
    await import('@kubetail/ui/elements/dropdown-menu');
  const { ChatDeleteDialog } = await import('./chat-delete-dialog');
  return {
    ChatNav: (props: Record<string, unknown>) => {
      navProps.current = props;
      const [renaming, setRenaming] = useState(false);
      const [confirming, setConfirming] = useState(false);
      return (
        <nav aria-label="Chats">
          <a href="#c2" data-row-link onClick={(e) => e.preventDefault()}>
            a row
          </a>
          <button type="button">not a row</button>
          {renaming && <p>renaming</p>}
          <DropdownMenu>
            <DropdownMenuTrigger aria-label="Actions">⋯</DropdownMenuTrigger>
            <DropdownMenuContent>
              <DropdownMenuItem onClick={() => setRenaming(true)}>Rename</DropdownMenuItem>
              <DropdownMenuItem onClick={() => setConfirming(true)}>Delete</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <ChatDeleteDialog
            chat={confirming ? { id: 'c2', title: 'title c2' } : null}
            onClose={() => setConfirming(false)}
          />
        </nav>
      );
    },
  };
});

const { ChatTabs, PANEL_ID, SELECTED_TAB_ID } = await import('./chat-tabs');

// Helpers -------------------------------------------------------------

const chat = (id: string, title = `title ${id}`, awaitingApproval = false) => ({
  chat: { id, title, mode: 'Dashboard', clusterID: '1', awaitingApproval },
});

const tabs = () => screen.getAllByRole('tab');
const tab = (name: string | RegExp) => screen.getByRole('tab', { name });
const closeButtons = () => screen.queryAllByRole('button', { name: /^Close / });

const scrolled = vi.fn();

beforeEach(() => {
  vi.clearAllMocks();
  tabsState.tabs = [];
  tabsState.active = undefined;
  tabsState.activeChat = undefined;
  tabsState.activeAbsence = undefined;
  navProps.current = null;
  Element.prototype.scrollIntoView = scrolled;
});

// Tests ---------------------------------------------------------------

describe('ChatTabs', () => {
  it('starts with one New chat tab, active, with nothing to close', () => {
    render(<ChatTabs />);

    expect(tabs()).toHaveLength(1);
    expect(tab('New chat')).toHaveAttribute('aria-selected', 'true');
    expect(closeButtons()).toHaveLength(0);
  });

  it('draws a tab per open chat, in order, the New chat last and closable among them', async () => {
    tabsState.tabs = [chat('c1'), chat('c2')];
    render(<ChatTabs />);

    expect(tabs().map((t) => t.textContent)).toEqual(['title c1', 'title c2', 'New chat']);
    expect(closeButtons()).toHaveLength(3);

    // It closes to its left neighbour, the last open chat.
    await userEvent.click(screen.getByRole('button', { name: 'Close New chat' }));
    expect(tabsState.open).toHaveBeenCalledWith('c2');
    expect(tabsState.close).not.toHaveBeenCalled();
  });

  it('marks the active tab, and leaves the new chat out while a chat is active', () => {
    tabsState.tabs = [chat('c1'), chat('c2')];
    tabsState.active = 'c2';
    render(<ChatTabs />);

    expect(tabs()).toHaveLength(2);
    expect(tab('title c2')).toHaveAttribute('aria-selected', 'true');
    expect(tab('title c2')).toHaveAttribute('tabindex', '0');
    expect(tab('title c1')).toHaveAttribute('aria-selected', 'false');
    expect(tab('title c1')).toHaveAttribute('tabindex', '-1');
    // The inactive tab's × is dimmed.
    expect(screen.getByRole('button', { name: 'Close title c1' })).toHaveClass('opacity-60');
    expect(screen.getByRole('button', { name: 'Close title c2' })).not.toHaveClass('opacity-60');
  });

  // A reload, or a chat just created: the chat exists, so it is no new chat.
  it('keeps a loading tab for the active chat the list has yet to deliver', async () => {
    tabsState.tabs = [chat('c1')];
    tabsState.active = 'c9';
    tabsState.activeAbsence = 'loading';
    render(<ChatTabs />);

    expect(tab('Loading…')).toHaveAttribute('aria-selected', 'true');
    expect(screen.queryByRole('tab', { name: 'New chat' })).toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Close Loading…' }));
    expect(tabsState.close).toHaveBeenCalledWith('c9');
  });

  it('names the active chat deleted once the list says it is gone', () => {
    tabsState.tabs = [chat('c1')];
    tabsState.active = 'c9';
    tabsState.activeAbsence = 'deleted';
    render(<ChatTabs />);
    expect(tab('Deleted chat')).toHaveAttribute('aria-selected', 'true');
  });

  // A read refused before its first delivery: the tab names the read, and calls the chat
  // neither deleted nor anything the list may hold of another cluster.
  // A read refused before its first delivery: the tab calls the chat neither deleted nor
  // anything the list may hold of another cluster.
  it('says the active chat could not be loaded when its read fails', async () => {
    tabsState.tabs = [chat('c1')];
    tabsState.active = 'c9';
    tabsState.activeAbsence = 'failed';
    render(<ChatTabs />);
    expect(tab('Could not load')).toHaveAttribute('aria-selected', 'true');
    await userEvent.click(screen.getByRole('button', { name: 'Close Could not load' }));
    expect(tabsState.close).toHaveBeenCalledWith('c9');
  });

  it('ties the selected tab, and it alone, to the chat’s panel', () => {
    tabsState.tabs = [chat('c1'), chat('c2')];
    tabsState.active = 'c2';
    const view = render(<ChatTabs />);
    expect(tab('title c2')).toHaveAttribute('id', SELECTED_TAB_ID);
    expect(tab('title c2')).toHaveAttribute('aria-controls', PANEL_ID);
    expect(tab('title c1')).not.toHaveAttribute('id');
    expect(tab('title c1')).not.toHaveAttribute('aria-controls');

    tabsState.active = undefined;
    view.rerender(<ChatTabs />);
    expect(tab('New chat')).toHaveAttribute('id', SELECTED_TAB_ID);
    expect(tab('New chat')).toHaveAttribute('aria-controls', PANEL_ID);
  });

  // Another cluster's chat, or another mode's, opened by the URL: its title and status
  // stay out of this cluster's strip.
  it('keeps a neutral, closable tab for an active chat the strip does not draw', async () => {
    tabsState.tabs = [chat('c1')];
    tabsState.active = 'c7';
    tabsState.activeAbsence = 'elsewhere';
    render(<ChatTabs />);

    expect(tab('Chat')).toHaveAttribute('aria-selected', 'true');
    expect(screen.queryByRole('img', { name: 'Waiting on you' })).toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Close Chat' }));
    expect(tabsState.close).toHaveBeenCalledWith('c7');
  });

  // The chat a tab was closed on stays drawn until the navigation away from it lands.
  it('names the active chat it has with no tab', () => {
    tabsState.active = 'c7';
    tabsState.activeChat = chat('c7', 'just closed', true).chat;
    render(<ChatTabs />);
    expect(tab(/just closed/)).toHaveAttribute('aria-selected', 'true');
    expect(within(tab(/just closed/)).getByRole('img', { name: 'Waiting on you' })).toBeInTheDocument();
  });

  // Only the new chat has nothing to close to; a lone chat closes to it.
  it('closes a lone tab that names a chat', async () => {
    tabsState.active = 'c9';
    tabsState.activeAbsence = 'loading';
    render(<ChatTabs />);
    await userEvent.click(screen.getByRole('button', { name: 'Close Loading…' }));
    expect(tabsState.close).toHaveBeenCalledWith('c9');
  });

  it('opens a chat from its tab', async () => {
    tabsState.tabs = [chat('c1'), chat('c2')];
    tabsState.active = 'c1';
    render(<ChatTabs />);

    await userEvent.click(tab('title c2'));
    expect(tabsState.open).toHaveBeenCalledWith('c2');
  });

  it('pressing the New chat tab starts no other chat', async () => {
    render(<ChatTabs />);
    await userEvent.click(tab('New chat'));
    expect(tabsState.newChat).toHaveBeenCalled();
    expect(tabsState.open).not.toHaveBeenCalled();
  });

  // The neighbour it falls to is the set's to pick.
  it('closes a tab without opening it', async () => {
    tabsState.tabs = [chat('c1'), chat('c2')];
    tabsState.active = 'c1';
    render(<ChatTabs />);

    await userEvent.click(screen.getByRole('button', { name: 'Close title c1' }));
    expect(tabsState.close).toHaveBeenCalledWith('c1');
    expect(tabsState.open).not.toHaveBeenCalled();
  });

  // The dot only points to the request: the tab opens the chat, where it is drawn.
  it('dots a tab whose chat waits on the user, and pressing it only opens the chat', async () => {
    tabsState.tabs = [chat('c1'), chat('c2', 'title c2', true)];
    tabsState.active = 'c1';
    render(<ChatTabs />);

    expect(within(tab('title c1')).queryByRole('img', { name: 'Waiting on you' })).toBeNull();
    const dot = within(tab(/title c2/)).getByRole('img', { name: 'Waiting on you' });
    expect(dot).toHaveClass('bg-warning');

    await userEvent.click(dot);
    expect(tabsState.open).toHaveBeenCalledTimes(1);
    expect(tabsState.open).toHaveBeenCalledWith('c2');
    expect(screen.queryByRole('button', { name: /approve/i })).toBeNull();
  });

  // A title is model- and user-written text.
  it('spells a title through VisibleText, truncates it, and names it plainly to close', () => {
    tabsState.tabs = [chat('c1', 'pay​ments')];
    tabsState.active = 'c1';
    render(<ChatTabs />);

    const mark = within(tabs()[0]).getByTitle('An invisible character');
    expect(mark.parentElement).toHaveClass('truncate');
    expect(screen.getByRole('button', { name: /^Close pay.+ments$/ })).toBeInTheDocument();
    expect(closeButtons()[0].getAttribute('aria-label')).not.toContain('​');
  });

  // jsdom lays nothing out, so this pins the classes the fit is made of.
  it('fits at the sidebar’s 240px minimum: tabs shrink and scroll, + and History stay', () => {
    tabsState.tabs = [chat('c1', 'a very long title that will not fit'), chat('c2')];
    tabsState.active = 'c1';
    render(<ChatTabs />);

    const list = screen.getByRole('tablist');
    expect(list).toHaveClass('min-w-0', 'overflow-x-auto', 'no-scrollbar');
    expect(tabs()[0].parentElement).toHaveClass('max-w-40');
    expect(tabs()[0]).toHaveClass('min-w-0');
    expect(screen.getByRole('button', { name: 'New chat' })).toHaveClass('shrink-0');
    expect(screen.getByRole('button', { name: 'Chat history' })).toHaveClass('shrink-0');
    expect(list).not.toContainElement(screen.getByRole('button', { name: 'New chat' }));
    expect(list).not.toContainElement(screen.getByRole('button', { name: 'Chat history' }));
  });

  // The whole tab, its close button with it, not the title alone.
  it('scrolls the active tab into view as it changes', () => {
    tabsState.tabs = [chat('c1'), chat('c2')];
    tabsState.active = 'c1';
    const view = render(<ChatTabs />);
    expect(scrolled.mock.contexts.at(-1)).toBe(tab('title c1').parentElement);

    tabsState.active = 'c2';
    view.rerender(<ChatTabs />);
    const scrolledTab = scrolled.mock.contexts.at(-1) as Element;
    expect(scrolledTab).toContainElement(tab('title c2'));
    expect(scrolledTab).toContainElement(screen.getByRole('button', { name: 'Close title c2' }));
  });

  // A reload draws the active chat alone, then its earlier tabs as the list lands.
  it('scrolls the active tab back into view as tabs arrive before it', () => {
    tabsState.active = 'c3';
    const view = render(<ChatTabs />);
    scrolled.mockClear();

    tabsState.tabs = [chat('c1'), chat('c2'), chat('c3')];
    view.rerender(<ChatTabs />);
    expect(scrolled.mock.contexts.at(-1)).toBe(tab('title c3').parentElement);
  });

  it('moves focus to the selected tab when the focused tab closes', async () => {
    tabsState.tabs = [chat('c1'), chat('c2')];
    tabsState.active = 'c1';
    const view = render(<ChatTabs />);
    const user = userEvent.setup();
    screen.getByRole('button', { name: 'Close title c1' }).focus();
    await user.keyboard('{Enter}');
    expect(tabsState.close).toHaveBeenCalledWith('c1');

    // The closed tab stays until the set drops it.
    view.rerender(<ChatTabs />);
    expect(screen.getByRole('button', { name: 'Close title c1' })).toHaveFocus();

    tabsState.tabs = [chat('c2')];
    tabsState.active = 'c2';
    view.rerender(<ChatTabs />);
    expect(tab('title c2')).toHaveFocus();

    // The last chat closes to the lone New chat.
    await user.keyboard('{Tab}{Enter}');
    expect(tabsState.close).toHaveBeenCalledWith('c2');
    tabsState.tabs = [];
    tabsState.active = undefined;
    view.rerender(<ChatTabs />);
    expect(tab('New chat')).toHaveFocus();
  });

  it('leaves focus alone when a tab closes from outside the strip', () => {
    tabsState.tabs = [chat('c1'), chat('c2')];
    tabsState.active = 'c1';
    const view = render(<ChatTabs />);
    screen.getByRole('button', { name: 'Close title c1' }).click();

    tabsState.tabs = [chat('c2')];
    tabsState.active = 'c2';
    view.rerender(<ChatTabs />);
    expect(document.body).toHaveFocus();
  });

  it('moves focus between tabs with the arrow keys, Home and End', async () => {
    tabsState.tabs = [chat('c1'), chat('c2'), chat('c3')];
    tabsState.active = 'c1';
    render(<ChatTabs />);
    const user = userEvent.setup();

    tab('title c1').focus();
    await user.keyboard('{ArrowRight}');
    expect(tab('title c2')).toHaveFocus();
    await user.keyboard('{End}');
    expect(tab('title c3')).toHaveFocus();
    await user.keyboard('{ArrowRight}');
    expect(tab('title c1')).toHaveFocus();
    await user.keyboard('{ArrowLeft}');
    expect(tab('title c3')).toHaveFocus();
    await user.keyboard('{Home}');
    expect(tab('title c1')).toHaveFocus();
    // Other keys, and keys from a ×, are left alone.
    await user.keyboard('a');
    expect(tab('title c1')).toHaveFocus();
    screen.getByRole('button', { name: 'Close title c1' }).focus();
    await user.keyboard('{ArrowRight}');
    expect(screen.getByRole('button', { name: 'Close title c1' })).toHaveFocus();
    expect(tabsState.open).not.toHaveBeenCalled();
  });

  it('starts a new chat from +', async () => {
    tabsState.tabs = [chat('c1')];
    tabsState.active = 'c1';
    render(<ChatTabs />);

    await userEvent.click(screen.getByRole('button', { name: 'New chat' }));
    expect(tabsState.newChat).toHaveBeenCalled();
  });

  it('lists the dashboard’s chats behind History, and closes once a row is opened', async () => {
    render(<ChatTabs />);
    const user = userEvent.setup();

    await user.click(screen.getByRole('button', { name: 'Chat history' }));
    const nav = await screen.findByRole('navigation', { name: 'Chats' });
    expect(navProps.current).toMatchObject({ mode: 'dashboard' });
    // The list's last row going leaves focus in the popover.
    expect((navProps.current!.focusFallback as { current: HTMLElement }).current).toContainElement(nav);

    await user.click(screen.getByRole('button', { name: 'not a row' }));
    expect(screen.getByRole('navigation', { name: 'Chats' })).toBeInTheDocument();

    await user.click(screen.getByRole('link', { name: 'a row' }));
    await waitFor(() => expect(screen.queryByRole('navigation', { name: 'Chats' })).toBeNull());
  });

  // The menu and the confirm portal outside the popover: a press in them must not close it,
  // which would unmount the list and the confirm with it.
  describe('History, a row’s menu and its delete confirm', () => {
    const nav = () => screen.queryByRole('navigation', { name: 'Chats', hidden: true });
    async function openActions(user: ReturnType<typeof userEvent.setup>) {
      await user.click(screen.getByRole('button', { name: 'Chat history' }));
      await screen.findByRole('navigation', { name: 'Chats' });
      await user.click(screen.getByRole('button', { name: 'Actions' }));
    }

    it('confirms Delete from History', async () => {
      render(<ChatTabs />);
      const user = userEvent.setup();
      await openActions(user);
      await user.click(await screen.findByRole('menuitem', { name: 'Delete' }));

      const dialog = await screen.findByRole('dialog', { name: 'Delete chat?' });
      expect(nav()).toBeInTheDocument();
      await user.click(within(dialog).getByRole('button', { name: 'Delete chat' }));

      expect(deleteMock).toHaveBeenCalledWith({ id: 'c2' });
      expect(nav()).toBeInTheDocument();
    });

    it('completes Rename from History', async () => {
      render(<ChatTabs />);
      const user = userEvent.setup();
      await openActions(user);
      await user.click(await screen.findByRole('menuitem', { name: 'Rename' }));

      expect(await screen.findByText('renaming')).toBeInTheDocument();
      expect(nav()).toBeInTheDocument();
    });

    // Pinned apart from the menu and dialog above, which may hold the popover by themselves.
    it('stays open for a press in a popup outside it, and closes for any other', async () => {
      render(
        <>
          <ChatTabs />
          <div role="menu">
            <button type="button">in another popup</button>
          </div>
          <button type="button">elsewhere</button>
        </>,
      );
      const user = userEvent.setup();
      await user.click(screen.getByRole('button', { name: 'Chat history' }));
      await screen.findByRole('navigation', { name: 'Chats' });

      await user.click(screen.getByRole('button', { name: 'in another popup' }));
      expect(nav()).toBeInTheDocument();

      await user.click(screen.getByRole('button', { name: 'elsewhere' }));
      await waitFor(() => expect(nav()).toBeNull());
    });
  });
});
