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

// The tab strip at the top of the dashboard's chat: a tab per chat open in this window,
// New chat and History. The set and the active chat are `useDashboardChatTabs`'s; the
// strip only draws them and asks it to change.
//
// The tabs scroll sideways, with no bar, once they no longer fit at their smallest;
// New chat and History never scroll away.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { cn } from '@kubetail/ui/lib/utils';
import { History, MessageCircle, Plus, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import type { KeyboardEvent } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import { chatTitleOf } from '@/lib/chats';
import type { Chat } from '@/lib/chats';
import { useDashboardChatTabs } from '@/lib/dashboard-chat-tabs';
import type { ActiveAbsence } from '@/lib/dashboard-chat-tabs';
import { visibleTitle } from '@/lib/visible-text';

import { ChatNav } from './chat-nav';

// The selected tab and the panel it controls. One dashboard chat is drawn per window.
export const SELECTED_TAB_ID = 'dashboard-chat-tab';
export const PANEL_ID = 'dashboard-chat-panel';

type TabProps = {
  /** Undefined for a chat not yet started, or one the list has yet to deliver. */
  chat: Chat | undefined;
  /** What the tab reads while there is no chat to name it. */
  untitled: string;
  selected: boolean;
  closable: boolean;
  onSelect: () => void;
  onClose: () => void;
};

function Tab({ chat, untitled, selected, closable, onSelect, onClose }: TabProps) {
  const title = chat ? chatTitleOf(chat.title) : untitled;
  return (
    // The 2px rule of the active tab sits over the strip's 1px border.
    <div
      role="presentation"
      data-selected={selected || undefined}
      className={cn(
        'flex h-full max-w-40 items-center gap-1.5 border-b-2 pl-2.5 text-[13px]/5',
        closable ? 'pr-1.5' : 'pr-2.5',
        selected ? 'border-foreground font-medium text-foreground' : 'border-transparent text-muted-foreground',
      )}
    >
      <button
        type="button"
        role="tab"
        id={selected ? SELECTED_TAB_ID : undefined}
        aria-selected={selected}
        aria-controls={selected ? PANEL_ID : undefined}
        tabIndex={selected ? 0 : -1}
        className="flex h-full min-w-0 items-center gap-1.5 rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:ring-inset"
        onClick={onSelect}
      >
        {/* Points to the request; pressing the tab only opens the chat, where it is drawn. */}
        {chat?.awaitingApproval && (
          <span role="img" aria-label="Waiting on you" className="size-1.5 shrink-0 rounded-full bg-warning" />
        )}
        <MessageCircle className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
        {/* A grid whose one column starts at 0, so the tab's smallest width leaves the title out
            and the title truncates before anything else gives. */}
        <span className="grid grid-cols-[minmax(0,max-content)]">
          <span className="truncate">
            <VisibleText text={title} />
          </span>
        </span>
      </button>
      {closable && (
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-label={`Close ${visibleTitle(title)}`}
          className={cn('size-4 shrink-0 text-foreground', !selected && 'opacity-60')}
          onClick={onClose}
        >
          <X className="size-3" aria-hidden />
        </Button>
      )}
    </div>
  );
}

// A row's menu and the delete confirm portal outside the popover, so a press in them, or
// focus moving into them, reads to it as outside. Closing then would unmount the list and
// take them down mid-act.
const NESTED_POPUP = '[role="menu"], [role="dialog"], [role="alertdialog"]';

// `list` is inside the popover's own popup, which is a dialog too.
function intoNestedPopup(event: Event | undefined, list: Element | null): boolean {
  const target = event instanceof FocusEvent ? event.relatedTarget : event?.target;
  /* v8 ignore next -- a press lands on an element, and Base UI closes on focus out only for a related target; the check narrows the type */
  const popup = target instanceof Element ? target.closest(NESTED_POPUP) : null;
  return popup !== null && !popup.contains(list);
}

// The recent list behind the History button. A row opens its chat in this window, in its
// tab or a new one, through the `chat` param its link writes.
function ChatHistory() {
  const [open, setOpen] = useState(false);
  // Where focus goes when the list's last row leaves it, so it stays in the popover.
  const listRef = useRef<HTMLDivElement>(null);
  return (
    <Popover
      open={open}
      onOpenChange={(next, details) => {
        if (!next && intoNestedPopup(details.event, listRef.current)) return;
        setOpen(next);
      }}
    >
      <PopoverTrigger
        render={<Button type="button" variant="ghost" size="icon-sm" className="shrink-0 text-foreground" />}
        aria-label="Chat history"
      >
        <History className="size-4" aria-hidden />
      </PopoverTrigger>
      <PopoverContent align="end" className="flex max-h-96 w-72 flex-col overflow-y-auto p-2">
        {/* The row's link does the opening; the popover only gets out of the way. */}
        {/* oxlint-disable-next-line jsx-a11y/click-events-have-key-events, jsx-a11y/no-static-element-interactions -- it hears its row links' own clicks, which a key press on a link sends too */}
        <div
          ref={listRef}
          tabIndex={-1}
          className="flex flex-col outline-none"
          onClick={(e) => {
            if ((e.target as Element).closest('[data-row-link]')) setOpen(false);
          }}
        >
          <ChatNav mode="dashboard" focusFallback={listRef} />
        </div>
      </PopoverContent>
    </Popover>
  );
}

// What a tab with no chat reads: only the active one can lack its chat. Another cluster's
// chat reads as no chat in particular, and a failed read names no read; its pane says
// which.
function untitledOf(absence: ActiveAbsence | undefined): string {
  switch (absence) {
    case undefined:
      return 'New chat';
    case 'loading':
      return 'Loading…';
    case 'failed':
      return 'Could not load';
    case 'deleted':
      return 'Deleted chat';
    case 'elsewhere':
      return 'Chat';
  }
}

export function ChatTabs() {
  const { tabs, active, activeChat, activeAbsence, open, close, newChat } = useDashboardChatTabs();
  const listRef = useRef<HTMLDivElement>(null);
  // The tab closed while focus was in the strip, until it leaves the strip and focus can
  // move to the selected tab; the closed tab's button took focus with it.
  const closing = useRef<{ id: string | undefined } | null>(null);

  // The open chats, then the active one while it has no tab: the chat not yet started
  // (no id), one the list has yet to deliver (a reload, a chat just created), or one the
  // strip does not draw (another cluster's, another mode's).
  const items: { id: string | undefined; chat: Chat | undefined }[] = tabs.map(({ chat }) => ({ id: chat.id, chat }));
  if (!tabs.some((tab) => tab.chat.id === active)) items.push({ id: active, chat: activeChat });
  // A lone New chat has nothing to close to.
  const closable = items.length > 1 || active !== undefined;

  // Tabs can arrive before the selected one, as a reload's list lands, and push it out of view.
  const order = items.map((item) => item.id ?? '').join('\n');
  useEffect(() => {
    // The whole tab, so its close button scrolls in with its title.
    listRef.current?.querySelector('[data-selected]')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
  }, [active, order]);

  useEffect(() => {
    if (closing.current === null) return;
    const { id } = closing.current;
    if (items.some((item) => item.id === id)) return;
    closing.current = null;
    listRef.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus();
  });

  const onClose = (id: string | undefined) => {
    if (listRef.current!.contains(document.activeElement)) closing.current = { id };
    // The new chat closes to its left neighbour, the last open chat.
    if (id === undefined) open(tabs.at(-1)!.chat.id);
    else close(id);
  };

  // Arrow keys move focus between the tabs; Enter or Space opens one.
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const buttons = [...listRef.current!.querySelectorAll<HTMLElement>('[role="tab"]')];
    const at = buttons.indexOf(document.activeElement as HTMLElement);
    if (at === -1) return;
    let next;
    if (e.key === 'ArrowRight') next = (at + 1) % buttons.length;
    else if (e.key === 'ArrowLeft') next = (at - 1 + buttons.length) % buttons.length;
    else if (e.key === 'Home') next = 0;
    else if (e.key === 'End') next = buttons.length - 1;
    else return;
    e.preventDefault();
    buttons[next].focus();
  };

  return (
    // 40px, as the breadcrumb bar beside it, so the two bottom borders line up.
    <div className="flex h-10 shrink-0 items-center border-b px-1.5">
      {/* `-mb-px` lays the tabs over the strip's border, for the active one's rule to cover it. */}
      <div
        ref={listRef}
        role="tablist"
        tabIndex={-1}
        aria-label="Open chats"
        className="no-scrollbar -mb-px flex h-10 min-w-0 self-end overflow-x-auto"
        onKeyDown={onKeyDown}
      >
        {items.map((item) => (
          <Tab
            key={item.id ?? 'new'}
            chat={item.chat}
            untitled={untitledOf(activeAbsence)}
            selected={item.id === active}
            closable={closable}
            onSelect={() => (item.id === undefined ? newChat() : open(item.id))}
            onClose={() => onClose(item.id)}
          />
        ))}
      </div>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        aria-label="New chat"
        className="shrink-0 text-foreground"
        onClick={newChat}
      >
        <Plus className="size-4" aria-hidden />
      </Button>
      <div className="flex-1" />
      <ChatHistory />
    </div>
  );
}
