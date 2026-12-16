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

// Chat in the dashboard's right sidebar: the tab strip, then the active chat, or a chat
// not yet started. The active chat is window state, the `chat` search param
// (docs/adr/2026-08-09-url-params-as-window-state.md); the set of tabs is the window's
// chrome (docs/adr/2026-12-16-keep-the-dashboard-chats-open-tabs-per-window-outside-the-url.md).
// Only the active chat is mounted. The composer is always there, since typing is how a
// chat starts here.

import { useNavigate } from '@tanstack/react-router';

import { ChatPane, NewChatPane } from '@/components/chat/chat-pane';
import { VisibleText } from '@/components/primitives/visible-text';
import { useActiveCluster } from '@/lib/active-cluster';
import { displayName } from '@/lib/clusters';
import { useDashboardChatTabs } from '@/lib/dashboard-chat-tabs';

import { ChatTabs, PANEL_ID, SELECTED_TAB_ID } from './chat-tabs';

// What fills a chat not yet started. The cluster's name is the cluster's text.
function FirstOpen() {
  const { cluster } = useActiveCluster();
  return (
    <div className="flex flex-1 flex-col items-center justify-center gap-1.5 px-8 text-center">
      <h2 className="flex max-w-full text-[15px]/[22px] font-medium text-foreground">
        <span className="shrink-0 whitespace-pre">Ask about </span>
        {cluster ? (
          <span className="truncate">
            <VisibleText text={displayName(cluster)} />
          </span>
        ) : (
          'your cluster'
        )}
      </h2>
      <p className="text-[13px]/5 text-muted-foreground">
        To ask about a pod, node or event, pick Ask about in its menu.
      </p>
    </div>
  );
}

export function DashboardChat() {
  const { active, markDeleted, newChat } = useDashboardChatTabs();
  const navigate = useNavigate();

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <ChatTabs />
      <div role="tabpanel" id={PANEL_ID} aria-labelledby={SELECTED_TAB_ID} className="flex min-h-0 flex-1 flex-col">
        {active ? (
          <ChatPane
            chatID={active}
            mode="dashboard"
            placeholder="Reply"
            onGone={newChat}
            onDeleted={() => markDeleted(active)}
          />
        ) : (
          <NewChatPane
            mode="dashboard"
            empty={<FirstOpen />}
            placeholder="How can I help?"
            oneLine
            // Replace, so Back returns to whatever came before the new chat.
            onCreated={(chat) => navigate({ to: '.', search: (prev) => ({ ...prev, chat }), replace: true })}
          />
        )}
      </div>
    </div>
  );
}
