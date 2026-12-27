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

// A chat that has not started. Nothing is written until the first send, which
// creates the chat and moves the window to its route — so a stray visit leaves no
// empty row in the sidebar. A user's first chat opens the right sidebar, unless they
// have opened or closed it before, so it shows its context as the answer starts. Under the composer, as wide as it, a glance at what in
// the cluster needs attention, whose Ask joins a question onto the draft, keeping what
// was typed, and sends nothing.
import { createRoute, useNavigate } from '@tanstack/react-router';

import { CenteredColumn } from '@/components/chat/centered-column';
import { NewChatPane } from '@/components/chat/chat-pane';
import { OverviewGlance } from '@/components/dashboard/overview';
import { useActiveCluster } from '@/lib/active-cluster';
import { useAppendChatDraft, useChatOutbox } from '@/lib/chat-outbox';
import { useRightSidebar } from '@/lib/right-sidebar';
import { Route as appRoute } from '@/routes/_app';

export const Route = createRoute({
  getParentRoute: () => appRoute,
  path: '/chat',
  component: Chat,
});

function Chat() {
  const navigate = useNavigate();
  const appendDraft = useAppendChatDraft();
  const { showUnlessChosen } = useRightSidebar();
  const { clusterID, ready } = useActiveCluster();
  // A send in flight or held owns the draft. Text joined onto it then is all that stays
  // for the next new chat once the send lands, and Retry resends only what it held.
  const newChatIdle = useChatOutbox('chat', null, clusterID).send.status === 'idle';

  return (
    // The page scrolls as a whole when it is taller than the window.
    <div className="flex flex-1 flex-col overflow-y-auto">
      <CenteredColumn>
        <NewChatPane
          mode="chat"
          stacked
          empty={
            // 40px above the box, against the stack's 32px under it.
            <h1 className="mb-2 text-center text-[28px]/9.5 font-normal text-foreground">Ask your cluster anything.</h1>
          }
          below={
            // The outbox asks for the box, which takes focus once it holds the question.
            <OverviewGlance
              canAsk={ready && newChatIdle}
              onAsk={(draft) => {
                if (clusterID !== undefined) appendDraft('chat', clusterID, draft);
              }}
            />
          }
          // Replace, so Back returns to whatever came before the empty page.
          onCreated={(chatId) => {
            showUnlessChosen();
            void navigate({ to: '/chat/$chatId', params: { chatId }, replace: true });
          }}
        />
      </CenteredColumn>
    </div>
  );
}
