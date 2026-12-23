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

// A chat wherever it is drawn: a page in chat mode, the right sidebar's panel on the
// dashboard. Each pane is a column whose last item is the composer, so the space
// above it is what scrolls. Neither navigates — the two homes answer "a chat was
// created" and "this chat is gone" differently, so they say so and the home decides.
import { Spinner } from '@kubetail/ui/elements/spinner';
import { useEffect } from 'react';
import type { ReactNode } from 'react';

import { ChatComposer } from '@/components/chat/chat-composer';
import { ChatHeader } from '@/components/chat/chat-header';
import { ChatTranscript } from '@/components/chat/chat-transcript';
import { useActiveCluster } from '@/lib/active-cluster';
import type { AppMode } from '@/lib/app-mode';
import { useAskAgainWhenLive } from '@/lib/ask-again-when-live';
import { useChatModelSwitch } from '@/lib/chat-model-switch';
import { useChatOutbox } from '@/lib/chat-outbox';
import { useChatSandboxSwitch } from '@/lib/chat-sandbox-switch';
import { approvalAnchor, chatModeOf, useChatMessages, useChats, waitingRequestsOf } from '@/lib/chats';
import type { ChatMessage } from '@/lib/chats';
import { snapshotState } from '@/lib/graphql/use-folded-subscription';
import { useKubeConfig } from '@/lib/kube-config';
import { usePermissionModeSwitch } from '@/lib/permission-mode-switch';
import { useReportRoutedChat } from '@/lib/routed-chat';
import { useSandbox } from '@/lib/sandbox';
import { startingSandbox, useSandboxDefault, useSandboxDefaultChanging } from '@/lib/sandbox-default';

type NewChatPaneProps = {
  mode: AppMode;
  /** What fills the space above the composer. */
  empty: ReactNode;
  /**
   * Draw `empty`, the composer and `below` as one stack, centred a little above
   * the middle of a flex column, which the caller scrolls as a whole.
   */
  stacked?: boolean;
  /** What a stacked pane draws under the composer. */
  below?: ReactNode;
  /** The first send created this chat. */
  onCreated: (chatID: string) => void;
  /** Draw the composer's box one line high, as an open chat's is. */
  oneLine?: boolean;
};

/** A chat that has not started. Nothing is written until the first send creates it. */
export function NewChatPane({ mode, empty, stacked = false, below, onCreated, oneLine }: NewChatPaneProps) {
  // The chat is filed under the window's cluster, so the composer waits on the
  // clusters watch: no snapshot yet means no answer to whether there is one.
  const { clusterID, phase } = useActiveCluster();
  // The sandbox popover needs the machine's word on the sandbox and full network access.
  const sandbox = useSandbox();
  useAskAgainWhenLive(sandbox.failed, phase === 'live', sandbox.retry);
  // The chat is created with its cluster's defaults, so a send names the ones shown
  // and waits for a change of any default to reach the watch.
  const { sandboxDefault, readFailed: defaultReadFailed, retry: retryDefault } = useSandboxDefault(clusterID);
  const defaultChanging = useSandboxDefaultChanging(clusterID);

  const composer = (
    <ChatComposer
      chatID={null}
      mode={mode}
      clusterID={clusterID}
      phase={phase}
      messages={[]}
      onCreated={onCreated}
      sandboxAvailable={sandbox.available}
      sandbox={sandboxDefault && startingSandbox(sandboxDefault)}
      sandboxDefaultReadFailed={defaultReadFailed}
      onRetrySandboxDefault={retryDefault}
      switching={defaultChanging}
      fullNetworkAvailable={sandbox.fullNetworkAvailable}
      fullNetworkReason={sandbox.fullNetworkReason}
      sandboxReadFailed={sandbox.failed}
      onRetrySandbox={sandbox.retry}
      oneLine={oneLine}
    />
  );

  if (stacked) {
    return (
      // `my-auto`, not `justify-center`: a stack taller than the window starts at the
      // scroll origin rather than above it. `pb-14` lifts it above the middle.
      <div className="my-auto flex flex-col gap-8 pb-14">
        {empty}
        {composer}
        {below}
      </div>
    );
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* A flex container, so an `empty` that scrolls can shrink into it. */}
      <div className="flex min-h-0 flex-1 flex-col">{empty}</div>
      <div className="px-3 pt-2 pb-3">{composer}</div>
    </div>
  );
}

type ChatPaneProps = {
  chatID: string;
  mode: AppMode;
  /** The chat is gone and the window should leave it. */
  onGone: () => void;
  /** The pane's list, opened after the chat was named, lacks it: it was deleted. */
  onDeleted?: () => void;
};

/** One chat: its transcript over its composer. */
export function ChatPane({ chatID, mode, onGone, onDeleted }: ChatPaneProps) {
  // Keyed on the id so the watches, the scroll position and the composer start
  // fresh when one pane moves from chat to chat.
  return <OpenChat key={chatID} chatID={chatID} mode={mode} onGone={onGone} onDeleted={onDeleted} />;
}

// A chat of another cluster. It is still there, so the way out is to follow it — the
// button renders only while its cluster is current and switchable on a live list: a replay
// can delete a held row. A draft typed into it waits in its outbox entry until the window
// is back.
function OutOfScope({ clusterID }: { clusterID: string }) {
  const { canSwitchTo } = useKubeConfig();
  const { setCluster } = useActiveCluster();
  const switchable = canSwitchTo(clusterID);

  return (
    <div className="flex flex-1 flex-col items-center justify-center gap-2">
      <p className="text-sm text-muted-foreground">This chat belongs to another cluster.</p>
      {switchable && (
        <button type="button" className="text-sm underline" onClick={() => setCluster(clusterID)}>
          Switch to it
        </button>
      )}
    </div>
  );
}

// The first request waiting on the user in a message before the last: the
// transcript follows the last message down by itself, but an agent can wait
// under any answer.
function firstWaitingEarlier(messages: ChatMessage[]): string | undefined {
  const message = messages.slice(0, -1).find((m) => m.awaitingApproval);
  return message && waitingRequestsOf(message.toolCalls)[0]?.approval.id;
}

function OpenChat({ chatID, mode, onGone, onDeleted }: ChatPaneProps) {
  // The list is opened here rather than above so a pane with nothing open costs no
  // second cold list beside the sidebar's.
  const { chats, phase: listPhase } = useChats();
  const { messages, phase: messagesPhase, revision } = useChatMessages(chatID);
  const { clusterID, scopeID, known: windowKnown, standing, phase: clustersPhase } = useActiveCluster();
  const { moveDraft } = useChatOutbox(mode, chatID, clusterID);
  const sandbox = useSandbox();
  const chat = chats.find((c) => c.id === chatID);
  // A transcript and a composer draw only for a chat known to be the window's cluster's,
  // which the URL names before its record arrives. The messages watch is a stream of its
  // own, and can deliver a chat's messages before the list says whose they are.
  const inScope = chat !== undefined && windowKnown && chat.clusterID === scopeID;
  const phase = inScope ? messagesPhase : 'connecting';
  // Without the answer the switch stays hidden.
  useAskAgainWhenLive(sandbox.failed, phase === 'live', sandbox.retry);
  // Held here, since the composer's Send and the transcript's Ask again both wait
  // for any switch in flight, the permission mode's and the model's included.
  const sandboxSwitch = useChatSandboxSwitch(chatID, chat);
  const modeSwitch = usePermissionModeSwitch(chatID, chat?.revision);
  const modelSwitch = useChatModelSwitch(chatID, chat);
  const switching = sandboxSwitch.switching || modeSwitch.switching || modelSwitch.switching;
  const waiting = firstWaitingEarlier(messages);
  // Unknown while the list reconnects: the list holds its last rows through a replay,
  // and another window can loosen the mode meanwhile, which the next send runs under.
  const permissionMode = listPhase === 'live' ? chat?.permissionMode : undefined;

  // Absence is a live list's to say: a list still listing, or held through a replay,
  // lacks a chat it has yet to reach.
  const deleted = listPhase === 'live' && !chat;
  useReportRoutedChat(chatID, inScope ? chat.clusterID : null, mode === 'chat');
  // The dashboard's tabs forget a chat on this report, so only a live list makes it.
  useEffect(() => {
    if (deleted) onDeleted?.();
  }, [deleted, onDeleted]);

  if (deleted) {
    const canLeave =
      clustersPhase === 'live' &&
      (clusterID !== undefined || standing === 'none-selected' || standing === 'no-clusters');
    const leave = () => {
      // The draft was typed as deliberately as any; it goes where the window goes.
      moveDraft(null);
      onGone();
    };
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-2">
        <p className="text-sm text-muted-foreground">This chat was deleted.</p>
        {/* The draft moves to the new chat of the cluster the window names, held record or not,
            or stays in hand where the window has none to name. A list not read whole has yet to
            say which, and a replay may yet delete the held record, so it waits on a live list; the
            draft stays readable in a box that takes no text. */}
        <button type="button" className="text-sm underline" disabled={!canLeave} onClick={leave}>
          Start a new one
        </button>
      </div>
    );
  }

  // The list failed before it reached the chat. Any chat may have failed it, so the note
  // names the list.
  if (!chat && snapshotState(listPhase) === 'failed') {
    return (
      <div className="flex flex-1 items-center justify-center text-sm text-muted-foreground">
        The chats could not be loaded.
      </div>
    );
  }

  // The window's cluster failed before it was known, so no chat draws: it may be
  // another cluster's.
  if (!windowKnown && snapshotState(clustersPhase) === 'failed') {
    return (
      <div className="flex flex-1 items-center justify-center text-sm text-muted-foreground">
        The clusters could not be loaded.
      </div>
    );
  }

  // Either cluster is not known yet: every chat would look like another cluster's.
  if (!chat || !windowKnown) {
    return (
      <div className="flex flex-1 items-center justify-center gap-2 text-sm text-muted-foreground">
        <Spinner size="sm" />
        Loading the chat…
      </div>
    );
  }

  // Two known clusters that differ, the window's being none included.
  if (chat.clusterID !== scopeID) return <OutOfScope clusterID={chat.clusterID} />;

  // The title bar's chat: one the chat list would list, of this mode, since a link can
  // name any chat's id.
  const titled = chat.mode === chatModeOf(mode) ? chat : null;

  // The chat is drawn as soon as the URL names its cluster, but what acts on the cluster (a
  // log card's tail, a send's mode) waits for the record: the ID may yet prove absent. In
  // scope, the held ID is the chat's once it is set.
  const transcript = (
    <ChatTranscript
      messages={messages}
      phase={phase}
      chatID={chatID}
      mode={mode}
      clusterID={clusterID}
      sandboxAvailable={sandbox.available}
      permissionMode={permissionMode}
      switching={switching}
      footer={
        <ChatComposer
          chatID={chatID}
          mode={mode}
          belongsTo={chat?.mode}
          clusterID={clusterID}
          phase={phase}
          messages={messages}
          revision={revision}
          chatModel={modelSwitch.model}
          sandboxAvailable={sandbox.available}
          sandbox={sandboxSwitch.sandbox}
          sandboxPending={sandboxSwitch.switching || listPhase !== 'live'}
          fullNetworkAvailable={sandbox.fullNetworkAvailable}
          fullNetworkReason={sandbox.fullNetworkReason}
          permissionMode={permissionMode}
          switching={switching}
          onSwitchSandbox={sandboxSwitch.setSandbox}
          onSwitchPermissionMode={modeSwitch.setPermissionMode}
          onSwitchModel={modelSwitch.setModel}
          onShowWaiting={
            waiting
              ? () => document.getElementById(approvalAnchor(waiting))?.scrollIntoView({ block: 'center' })
              : undefined
          }
        />
      }
    />
  );
  // Chat mode's page carries the chat's title bar; the dashboard's panel does not.
  if (mode !== 'chat') return transcript;
  return (
    <>
      {titled && <ChatHeader chat={titled} />}
      {transcript}
    </>
  );
}
