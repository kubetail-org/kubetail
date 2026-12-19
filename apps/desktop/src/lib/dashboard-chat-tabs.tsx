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

// The dashboard chat's tabs. The active chat is the `chat` search param, window state;
// the set of open tabs is the window's chrome, kept in its own `sessionStorage`.
// `AppLayout` holds the set for the window's life, so a navigation while the sidebar is
// closed still opens a tab, and every reader shares one copy.
// See docs/adr/2026-12-16-keep-the-dashboard-chats-open-tabs-per-window-outside-the-url.md
import { useNavigate, useSearch } from '@tanstack/react-router';
import { createContext, useContext, useEffect, useMemo, useState } from 'react';
import type { ReactNode } from 'react';

import { useActiveCluster } from '@/lib/active-cluster';
import { chatModeOf, useChats } from '@/lib/chats';
import type { Chat } from '@/lib/chats';
import { hasSnapshot, snapshotState } from '@/lib/graphql/use-folded-subscription';
import { storageKey } from '@/lib/storage-key';

export const DASHBOARD_CHAT_TABS_STORAGE_KEY = storageKey('dashboard-chat-tabs');

export type DashboardChatTab = { chat: Chat };

export type ActiveAbsence = 'loading' | 'failed' | 'deleted' | 'elsewhere';

type DashboardChatTabsContextValue = {
  tabs: DashboardChatTab[];
  active: string | undefined;
  /** The active chat while its tab would draw it: a dashboard chat of the window's cluster. */
  activeChat: Chat | undefined;
  /** Why an active id has no `activeChat`: the list has yet to deliver it, the read that
   * would was refused before its first delivery, it was deleted, or it is another
   * cluster's or mode's. */
  activeAbsence: ActiveAbsence | undefined;
  open: (id: string) => void;
  /** The active chat's pane found it deleted, which the set's own list can lag behind. */
  markDeleted: (id: string) => void;
  close: (id: string) => void;
  newChat: () => void;
};

const DashboardChatTabsContext = createContext<DashboardChatTabsContextValue | null>(null);

// The stored ids, in the order their tabs were opened. A bad value is an empty set.
function readStoredIDs(): string[] {
  try {
    const parsed: unknown = JSON.parse(sessionStorage.getItem(DASHBOARD_CHAT_TABS_STORAGE_KEY) ?? '[]');
    if (!Array.isArray(parsed)) return [];
    return [...new Set(parsed.filter((id): id is string => typeof id === 'string' && id !== ''))];
  } catch {
    return [];
  }
}

export function DashboardChatTabsProvider({ children }: { children: ReactNode }) {
  const { chat: active } = useSearch({ strict: false });
  const navigate = useNavigate();
  const { chats, phase } = useChats();
  // `known` is false before the window's cluster can be named: until then every chat
  // looks like another cluster's. A window on no cluster has every chat in another. The
  // URL names the cluster before its record arrives, and the tabs only filter on it.
  const { scopeID, known: scoped, phase: clustersPhase } = useActiveCluster();

  const [ids, setIDs] = useState(readStoredIDs);
  // The `chat` param as last seen. A tab is added when the param moves to a chat, not
  // whenever it names one: closing the active tab drops its id before the navigation
  // away from it lands, and must not add it back.
  const [seen, setSeen] = useState<string | undefined>(undefined);
  // Ids the param moved to before the list held them: the list is open for the window's
  // life, so its Bookmark can predate a chat just created here or in another window. A
  // tab waiting must outlive a switch away. The wait ends when the list holds the id, or
  // when the chat's pane, whose list postdates the move, finds it deleted.
  const [awaiting, setAwaiting] = useState<ReadonlySet<string>>(() => new Set());
  // The last id the chat's pane found deleted. Only the active id reads it, and its word
  // stands while this list has nothing to say, until a move back to the id waits again.
  const [reported, setReported] = useState<string | undefined>(undefined);

  const known = useMemo(() => new Map(chats.map((chat) => [chat.id, chat])), [chats]);

  let next = ids;
  let nextAwaiting = awaiting;
  if (active !== seen) {
    setSeen(active);
    if (active && !next.includes(active)) next = [...next, active];
    if (active && !known.has(active) && !awaiting.has(active)) nextAwaiting = new Set([...awaiting, active]);
  }
  // The wait ends once the list names the id: from then on its absence is a deletion.
  if ([...nextAwaiting].some((id) => known.has(id))) {
    nextAwaiting = new Set([...nextAwaiting].filter((id) => !known.has(id)));
  }
  // Absence says a chat is gone only in a live list: one held through a replay lacks
  // what was started since.
  const live = phase === 'live';
  // The active chat stays; its pane says when it is gone.
  const kept = (id: string) => id === active || known.has(id) || nextAwaiting.has(id);
  if (live && !next.every(kept)) next = next.filter(kept);
  if (next !== ids) setIDs(next);
  if (nextAwaiting !== awaiting) setAwaiting(nextAwaiting);

  useEffect(() => {
    try {
      sessionStorage.setItem(DASHBOARD_CHAT_TABS_STORAGE_KEY, JSON.stringify(ids));
    } catch {
      // Kept in memory for this window alone.
    }
  }, [ids]);

  const value = useMemo(() => {
    const drawn = (chat: Chat | undefined) => chat?.mode === chatModeOf('dashboard') && chat.clusterID === scopeID;
    // Tabs of another cluster stay in the set, hidden, until the window is back on it.
    const tabs = ids.flatMap((id) => {
      const chat = known.get(id);
      return chat && drawn(chat) ? [{ chat }] : [];
    });
    const select = (chat: string | undefined) => {
      if (chat === active) return;
      void navigate({ to: '.', search: (prev) => ({ ...prev, chat }) });
    };
    const close = (id: string) => {
      setIDs((prev) => prev.filter((other) => other !== id));
      setAwaiting((prev) => new Set([...prev].filter((other) => other !== id)));
      if (id !== active) return;
      // An active chat with no tab is drawn after the tabs, so its neighbour is the last.
      const at = tabs.findIndex((tab) => tab.chat.id === id);
      const neighbour = at === -1 ? tabs.at(-1) : (tabs[at + 1] ?? tabs[at - 1]);
      select(neighbour?.chat.id);
    };
    const listedChat = active === undefined ? undefined : known.get(active);
    const activeChat = drawn(listedChat) ? listedChat : undefined;
    // An active id the list lacks waits from the move that named it, so one that no
    // longer waits was found deleted: by its pane, or by the list after holding it. A list
    // with no snapshot, a refused replay's, says nothing of it.
    const foundDeleted = (id: string) => !awaiting.has(id) && (reported === id || hasSnapshot(phase));
    // A read the chat waits on, refused before its first delivery, says nothing of the
    // chat: not that it is gone, nor whose it is. Which read failed is the pane's to say:
    // its chats watch is its own, and can fail where this one delivered.
    const readFailed =
      (!listedChat && snapshotState(phase) === 'failed') || (!scoped && snapshotState(clustersPhase) === 'failed');
    let activeAbsence: ActiveAbsence | undefined;
    if (active !== undefined && !activeChat) {
      if (listedChat && scoped) activeAbsence = 'elsewhere';
      else if (!listedChat && foundDeleted(active)) activeAbsence = 'deleted';
      else if (readFailed) activeAbsence = 'failed';
      else activeAbsence = 'loading';
    }
    const markDeleted = (id: string) => {
      setAwaiting((prev) => (prev.has(id) ? new Set([...prev].filter((other) => other !== id)) : prev));
      setReported(id);
    };
    return {
      tabs,
      active,
      activeChat,
      activeAbsence,
      open: select,
      markDeleted,
      close,
      newChat: () => select(undefined),
    };
  }, [ids, known, phase, scopeID, scoped, clustersPhase, active, awaiting, reported, navigate]);

  return <DashboardChatTabsContext.Provider value={value}>{children}</DashboardChatTabsContext.Provider>;
}

export function useDashboardChatTabs(): DashboardChatTabsContextValue {
  const ctx = useContext(DashboardChatTabsContext);
  if (!ctx) throw new Error('useDashboardChatTabs must be used within a DashboardChatTabsProvider');
  return ctx;
}
