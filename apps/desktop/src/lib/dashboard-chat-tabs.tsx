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
import { hasSnapshot } from '@/lib/graphql/use-folded-subscription';
import { useLastSettled } from '@/lib/graphql/use-last-settled';
import { storageKey } from '@/lib/storage-key';

export const DASHBOARD_CHAT_TABS_STORAGE_KEY = storageKey('dashboard-chat-tabs');

export type DashboardChatTab = { chat: Chat };

type DashboardChatTabsContextValue = {
  tabs: DashboardChatTab[];
  active: string | undefined;
  open: (id: string) => void;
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
  const { chats, phase, dropped } = useChats();
  const { clusterID, phase: clusterPhase } = useActiveCluster();
  const scope = useLastSettled(clusterID, hasSnapshot(clusterPhase));

  const [ids, setIDs] = useState(readStoredIDs);
  // The `chat` param as last seen. A tab is added when the param moves to a chat, not
  // whenever it names one: closing the active tab drops its id before the navigation
  // away from it lands, and must not add it back.
  const [seen, setSeen] = useState<string | undefined>(undefined);
  // Ids the param moved to before the list held them: a chat just created reaches the
  // URL before its Added frame, and its tab must outlive a switch away in between.
  const [awaiting, setAwaiting] = useState<ReadonlySet<string>>(() => new Set());

  const known = useMemo(() => new Map(chats.map((chat) => [chat.id, chat])), [chats]);

  let next = ids;
  let nextAwaiting = awaiting;
  if (active !== seen) {
    setSeen(active);
    if (active && !next.includes(active)) next = [...next, active];
    if (active && !known.has(active) && !awaiting.has(active)) nextAwaiting = new Set([...awaiting, active]);
  }
  // The wait ends once the list holds the id: from then on its absence is a deletion.
  if ([...nextAwaiting].some((id) => known.has(id))) {
    nextAwaiting = new Set([...nextAwaiting].filter((id) => !known.has(id)));
  }
  // Absence says a chat is gone only in a whole list: after its Bookmark, with no change
  // dropped. The active chat stays; its pane says when it is gone.
  const kept = (id: string) => id === active || known.has(id) || nextAwaiting.has(id);
  if (hasSnapshot(phase) && !dropped && !next.every(kept)) next = next.filter(kept);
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
    // Tabs of another cluster stay in the set, hidden, until the window is back on it.
    const tabs = ids.flatMap((id) => {
      const chat = known.get(id);
      return chat && chat.mode === chatModeOf('dashboard') && chat.clusterID === scope ? [{ chat }] : [];
    });
    const select = (chat: string | undefined) => {
      if (chat === active) return;
      void navigate({ to: '.', search: (prev) => ({ ...prev, chat }) });
    };
    const close = (id: string) => {
      setIDs((prev) => prev.filter((other) => other !== id));
      setAwaiting((prev) => new Set([...prev].filter((other) => other !== id)));
      if (id !== active) return;
      const at = tabs.findIndex((tab) => tab.chat.id === id);
      const neighbour = at === -1 ? undefined : (tabs[at + 1] ?? tabs[at - 1]);
      select(neighbour?.chat.id);
    };
    return { tabs, active, open: select, close, newChat: () => select(undefined) };
  }, [ids, known, scope, active, navigate]);

  return <DashboardChatTabsContext.Provider value={value}>{children}</DashboardChatTabsContext.Provider>;
}

export function useDashboardChatTabs(): DashboardChatTabsContextValue {
  const ctx = useContext(DashboardChatTabsContext);
  if (!ctx) throw new Error('useDashboardChatTabs must be used within a DashboardChatTabsProvider');
  return ctx;
}
