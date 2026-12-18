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

// The message box. Sending is a save: `chatSend` returns once the turn is accepted,
// and the answer arrives on the messages watch. The draft and the send are the
// outbox's, so this only draws them — and decides the one thing a send leaves to
// its caller, which is whether the window should follow a chat it created.
import { Button } from '@kubetail/ui/elements/button';
import { ArrowUp, Square, X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { useMutation } from 'urql';

import { ContextPopover } from '@/components/chat/context-popover';
import { ModelPicker } from '@/components/primitives/model-picker';
import { PROSE_TEXT } from '@/components/primitives/text-entry';
import { VisibleText } from '@/components/primitives/visible-text';
import { graphql } from '@/gql';
import type { ChatMode, PermissionMode } from '@/gql/graphql';
import { useActiveCluster } from '@/lib/active-cluster';
import type { ClusterStanding } from '@/lib/active-cluster';
import type { AppMode } from '@/lib/app-mode';
import type { Created } from '@/lib/chat-outbox';
import { useChatOutbox } from '@/lib/chat-outbox';
import { chatModeOf, inFlight } from '@/lib/chats';
import type { ChatMessage, ChatToolCall } from '@/lib/chats';
import { displayName, useClusters } from '@/lib/clusters';
import { CHATGPT_ID } from '@/lib/connectors';
import { useDashboardContext } from '@/lib/dashboard-view';
import { hasSnapshot } from '@/lib/graphql/use-folded-subscription';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import type { LogViewportHandle, SelectedLine } from '@/lib/log-viewport';
import { useLogWindows } from '@/lib/log-windows';
import { MAX_SELECTED, snapshotOf } from '@/lib/logs-snapshot';
import { useLogsView } from '@/lib/logs-view';
import { catalogRuns, modelOf, seedPick, useModels } from '@/lib/models';
import { stricter } from '@/lib/permission-modes';
import { useRightSidebar } from '@/lib/right-sidebar';

import { ContextChips } from './context-chips';
import { ChatGrants } from './grants';
import { ModePopover, useClusterMode } from './mode-popover';
import { NetworkSwitch } from './network-switch';
import { SandboxPopover } from './sandbox-popover';

const ChatCancelMutation = graphql(`
  mutation ChatCancel($chatID: ChatID!) {
    chatCancel(chatID: $chatID)
  }
`);

/** What the composer reads of a message. */
type ComposerMessage = Pick<ChatMessage, 'id' | 'status'> & { toolCalls: readonly Pick<ChatToolCall, 'id'>[] };

type ChatComposerProps = {
  /** Null for a chat that has not started: the first send creates it. */
  chatID: string | null;
  /** Which mode's list a chat created from here joins. */
  mode: AppMode;
  /**
   * The mode the open chat belongs to, as the list watch has it: a link can open a
   * chat of either mode in either place. Undefined until the watch delivers the chat.
   */
  belongsTo?: ChatMode;
  /**
   * The cluster a send is filed under: the window's for a new chat, the chat's own
   * for an open one. Undefined while there is none, when nothing can be sent.
   */
  clusterID: string | undefined;
  /**
   * What the composer waits on before it can send: the messages watch for an open
   * chat, the clusters watch for one that has not started.
   */
  phase: SubscriptionPhase;
  /**
   * The chat's transcript, none for a chat that has not started. Its last message
   * says whether a turn is running, its ids settle a send, and its calls are the
   * ones a view must name to ride one.
   */
  messages: readonly ComposerMessage[];
  /**
   * The revision of the complete read `messages` hold, which settles a send committed
   * at or before it. Null while the watch holds none.
   */
  revision?: number | null;
  /**
   * The chat's last answer, which is what its composer starts on. Null for a chat
   * with none, and for one whose transcript has not arrived.
   */
  lastAnswer?: Pick<ChatMessage, 'provider' | 'model' | 'effort'> | null;
  /**
   * Present while a request waits on the user in a message before the last, which
   * the transcript never scrolls to by itself. Show scrolls to it; it never approves.
   */
  onShowWaiting?: () => void;
  /** The first send from a null `chatID` created this chat. */
  onCreated?: (chatID: string) => void;
  /** Whether the machine offers a sandbox. Undefined until Local-Server says. */
  sandboxAvailable?: boolean;
  /**
   * The open chat's switch, or the default a chat that has not started is
   * created with. Undefined until its watch delivers it.
   */
  sandboxDisabled?: boolean;
  /** Whether the machine can give a sandboxed command the internet. Undefined until Local-Server says. */
  networkAvailable?: boolean;
  /** Why it cannot, in Local-Server's words. */
  networkReason?: string;
  /** The open chat's network switch. Undefined until the list watch delivers the chat. */
  networkEnabled?: boolean;
  /**
   * The open chat's own permission mode, null while it follows its cluster.
   * Undefined until the list watch delivers the chat. A chat not yet started
   * holds its mode in the outbox entry.
   */
  permissionMode?: PermissionMode | null;
  /** A switch or a default is in flight. Send waits for it rather than send a value about to change. */
  switching?: boolean;
  /** The open chat's sandbox switch. */
  onSwitchSandbox?: (disabled: boolean) => void;
  onSwitchNetwork?: (enabled: boolean) => void;
  /** Sets the open chat's own permission mode. */
  onSwitchPermissionMode?: (mode: PermissionMode) => void;
  /** Draw a new chat's box one line high, as an open chat's is. */
  oneLine?: boolean;
};

const noop = () => {};

// Send and Cancel share one look, so only the icon changes as a turn starts and ends.
const ROUND_ACTION = 'shrink-0 rounded-full bg-foreground text-background hover:bg-foreground/90 disabled:opacity-50';

/** Where the view that rides the send is drawn. */
type Place = 'sidebar' | 'window';

/** The view that rides the send: its call, the handle its lines are read from, and where it is. */
type ShownView = { callId: string; viewport: LogViewportHandle; where: Place };

// The chip's words: what rides the send with the view. `count` is every line
// selected, `carried` the lines the send would carry.
function viewLine(where: Place, count: number, carried: number, riding: boolean): string {
  const view = `With the view in ${where === 'sidebar' ? 'the sidebar' : 'a window'}`;
  if (count === 0) return view;
  const lines = `${count} selected ${count === 1 ? 'line' : 'lines'}`;
  if (!riding) return `${view} (${lines} not sent)`;
  if (carried < count) return `${view} and ${lines} (the first ${carried} sent)`;
  return `${view} and ${lines}`;
}

export function ChatComposer({
  chatID,
  mode,
  belongsTo,
  clusterID,
  phase,
  messages,
  revision = null,
  lastAnswer,
  onShowWaiting,
  onCreated,
  sandboxAvailable,
  sandboxDisabled,
  networkAvailable,
  networkReason = '',
  networkEnabled,
  permissionMode,
  switching = false,
  onSwitchSandbox = noop,
  onSwitchNetwork = noop,
  onSwitchPermissionMode = noop,
  oneLine = false,
}: ChatComposerProps) {
  const { models, snapshotComplete, live: catalogLive } = useModels();
  // Seeded only once both things it depends on have answered: before the messages
  // watch's Bookmark the last answer is whichever row arrived first, and before the
  // catalog there is nothing to check a pick against.
  const seed =
    snapshotComplete && hasSnapshot(phase)
      ? seedPick(
          models,
          lastAnswer?.provider
            ? { providerID: lastAnswer.provider.id, id: lastAnswer.model, effort: lastAnswer.effort }
            : null,
        )
      : undefined;
  const {
    draft,
    send,
    refusal,
    pick,
    sandboxDisabledThisTurn,
    permissionMode: newChatMode,
    setPermissionMode: setNewChatMode,
    setDraft,
    focusRequested,
    clearFocusRequest,
    setPick,
    removedChips,
    setRemovedChips,
    setSandboxDisabledThisTurn,
    submit,
    retry,
    discard,
    settle,
  } = useChatOutbox(mode, chatID, clusterID, seed);
  // Text joined onto the draft from outside asks for the box, the caret after the text.
  const box = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (!focusRequested) return;
    const el = box.current!;
    el.focus();
    el.setSelectionRange(el.value.length, el.value.length);
    clearFocusRequest();
  }, [focusRequested, clearFocusRequest]);
  const picked = modelOf(models, pick?.model ?? null);
  // A pick whose provider still lists models, but not this one, moves to the seed:
  // a model can leave the catalog, and the outbox outlives the composer. A pick
  // whose provider lists none (the ChatGPT plan, disconnected) stays, so a send
  // never moves to another provider unasked and the pick returns with its
  // provider. Either way, without `picked` Send stays shut. An effort the model no
  // longer offers stays too, Send shut, since another level costs another amount,
  // unless the model lists no levels: the picker then offers none to pick, so the
  // pick takes none. Only a live catalog moves it: a held one may lack a model that
  // has since come back.
  const providerGone = pick != null && !models.some((m) => m.provider.id === pick.model.providerID);
  useEffect(() => {
    if (!catalogLive || !pick) return;
    if (!picked && seed && !providerGone) setPick(seed);
    else if (picked?.efforts.length === 0 && pick.effort !== '') setPick({ ...pick, effort: '' });
  });
  const runs = catalogLive && pick != null && catalogRuns(models, pick);
  const [, chatCancel] = useMutation(ChatCancelMutation);

  // What the user looks at rides the send, in chat mode on a chat: the focused view
  // while the sidebar beside the chat shows it, else this chat's log window focused
  // last, with the selected lines unless × removed them. The viewer writes a new
  // selection array only when the selection changes, and a window's mirror keeps its
  // array while the push names the same one, so reading it by identity keeps a
  // following tail from drawing the composer again, and a new selection is never
  // `removed`.
  const { view, viewport: sidebarViewport, clear: clearView } = useLogsView();
  const { open: sidebarOpen } = useRightSidebar();
  const { shownWindowOf } = useLogWindows();
  // A view rides only while its call is in the transcript: a resend can delete it,
  // and Local-Server refuses a send naming a call the chat does not hold.
  const callIDs = useMemo(() => new Set(messages.flatMap((m) => m.toolCalls.map((call) => call.id))), [messages]);
  const ownView = chatID !== null && view?.chatId === chatID;
  const viewGone = ownView && phase === 'live' && !callIDs.has(view.callId);
  useEffect(() => {
    if (viewGone) clearView();
  }, [viewGone, clearView]);
  let shownView: ShownView | null = null;
  if (mode === 'chat' && chatID !== null) {
    const inWindow = shownWindowOf(chatID);
    if (sidebarOpen && ownView && callIDs.has(view.callId)) {
      shownView = { callId: view.callId, viewport: sidebarViewport, where: 'sidebar' };
    } else if (inWindow && callIDs.has(inWindow.window.callId)) {
      shownView = { callId: inWindow.window.callId, viewport: inWindow.viewport, where: 'window' };
    }
  }
  const viewport = shownView?.viewport ?? sidebarViewport;
  const selection = useSyncExternalStore(viewport.subscribe, () => viewport.get().selection);
  const selectedCount = useSyncExternalStore(viewport.subscribe, () => viewport.get().selectedCount);
  const [removed, setRemoved] = useState<SelectedLine[] | null>(null);
  const riding = selectedCount > 0 && selection !== removed;

  // What the dashboard shows rides a dashboard send, but for a part whose chip × removed.
  // Only a dashboard chat takes it: Local-Server refuses it into a chat of the other mode.
  const dashboard = useDashboardContext(removedChips, setRemovedChips);
  const onDashboard = mode === 'dashboard' && (chatID === null || belongsTo === chatModeOf('dashboard'));
  // The × goes with its chip, so the box takes focus.
  const removeChip = (remove: () => void) => () => {
    remove();
    box.current?.focus();
  };

  // A send that lands after the window has moved on must not move it again. It moves
  // on by unmounting the composer — and, for a chat that has not started, by
  // switching cluster under one that stays mounted, which would open the created chat
  // under a cluster it does not belong to.
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const scope = useRef(clusterID);
  useEffect(() => {
    scope.current = clusterID;
  }, [clusterID]);

  // An accepted send is closed by the answer it is awaiting arriving, or by a read at
  // or past its commit, which only a composer watching the messages can see. Until then
  // the last message on screen is the one from before the send — and the entry stays
  // busy, which is what the transcript's Ask again, Reload and Edit and the next
  // submit read. Tried on every render, so a response that lands after the read
  // settles on the revision already held.
  useEffect(() => {
    settle(messages, revision);
  });

  // A turn waiting on a command is as busy as one streaming: one turn per chat.
  const last = messages.at(-1);
  const streaming = last !== undefined && inFlight(last.status);
  const settled = send.status === 'idle';
  // A held send's mode is drawn against the cluster it is retried under.
  const {
    clusterMode,
    readError: clusterModeReadError,
    retry: retryClusterMode,
  } = useClusterMode(send.status === 'held' ? send.clusterID : clusterID);
  // What a send says the user saw. A chat that has not started has no row: it
  // starts with the default `sandboxDisabled` names, no network, and the mode
  // picked for it, if any, as the menu draws it: no looser than its cluster's,
  // which can have tightened since the pick. A pick waits for the cluster's.
  const shownNetwork = chatID === null ? false : networkEnabled;
  let chatMode = permissionMode;
  // The pick outlives the composer and the sandbox's state, so Send can wait on a
  // read whose menu is not drawn.
  const modeWaits = chatID === null && newChatMode !== null;
  if (chatID === null) {
    if (newChatMode === null) chatMode = null;
    else chatMode = clusterMode === undefined ? undefined : stricter(newChatMode, clusterMode);
  }
  // The network switch changes nothing outside the sandbox.
  // A held send is drawn as it left, since Retry resends it so, whatever the
  // chat's switch says by now.
  const shownSandboxDisabled = send.status === 'held' ? send.switches.sandboxDisabled : sandboxDisabled;
  // A resend names no mode, so Retry of a held Edit or Reload runs under the
  // chat's mode as it is then.
  const shownMode = send.status === 'held' && send.fromID === null ? send.switches.permissionMode : chatMode;
  const inSandbox = sandboxAvailable === true && shownSandboxDisabled !== true && !sandboxDisabledThisTurn;
  // Drawn only while network is on, so a chat that has it can still turn it off.
  const showNetwork = inSandbox && shownNetwork === true;
  const openChat = chatID !== null;
  const compact = openChat || oneLine;
  // A chat not yet started keeps its entry under its cluster: with none, nothing is written.
  const unfiled = !openChat && clusterID === undefined;
  // A turn starts only on a record that is ready on a live list: the URL names the cluster
  // before its record arrives, and a held row says what it was. A new chat's draft is filed
  // under the cluster, so its box waits too.
  const { ready, standing } = useActiveCluster();
  const waiting = !openChat && !ready;
  // `streaming` is checked here as well as behind the Cancel button, so Enter refuses
  // for the same reason the button is not a Send: one turn per chat.
  // `runs` is the entry's own pick checked against the list, never a fallback
  // computed here: what `submit` sends is the entry's, so a stale one holds Send shut.
  // A catalog held through a reconnect may still list a model that left meanwhile.
  const canSend =
    settled &&
    ready &&
    clusterID !== undefined &&
    runs &&
    hasSnapshot(phase) &&
    !streaming &&
    !switching &&
    sandboxDisabled !== undefined &&
    shownNetwork !== undefined &&
    chatMode !== undefined &&
    draft.trim() !== '';
  // All only once the watch they wait on has answered: a window at startup has not
  // failed to pick anything, and a catalog still in flight is not an empty one.
  let placeholder = openChat ? 'Reply' : 'How can I help?';
  if (snapshotComplete && models.length === 0) placeholder = 'Connect ChatGPT, or set an API key and restart Kubetail';
  else if (snapshotComplete && providerGone)
    placeholder =
      pick.model.providerID === CHATGPT_ID
        ? 'ChatGPT isn’t connected. Connect it in Settings, or pick another model'
        : 'This model is unavailable. Pick another model';
  else if (catalogLive && picked && !runs) placeholder = 'This model no longer offers this effort. Pick another effort';
  else if ((unfiled || waiting) && hasSnapshot(phase)) placeholder = newChatWaitingWords(standing, clusterID);

  const follow = async (outcome: Promise<Created | null>) => {
    const created = await outcome;
    if (created && mounted.current && created.clusterID === scope.current) onCreated?.(created.chatID);
  };

  const onSend = () => {
    if (canSend && sandboxDisabled !== undefined && shownNetwork !== undefined && chatMode !== undefined) {
      // Read at the press: the sidebar's handle as its viewer wrote it, a window's
      // mirror as its last push left it.
      const shown = viewport.get();
      const snapshot = shownView
        ? snapshotOf(shownView, shown.selection === removed ? { ...shown, selection: [], selectedCount: 0 } : shown)
        : null;
      void follow(
        submit(
          { sandboxDisabled, networkEnabled: shownNetwork, permissionMode: chatMode },
          snapshot,
          onDashboard ? dashboard.context : null,
        ),
      );
    }
  };

  // The chat's own switch replaces the message's toggle: the user has said
  // where the chat runs, and a toggle hidden while it ran outside must not
  // come back armed.
  const switchSandbox = (disabled: boolean) => {
    setSandboxDisabledThisTurn(false);
    onSwitchSandbox(disabled);
  };

  let action;
  if (streaming && chatID) {
    action = (
      <Button
        type="button"
        size="icon"
        aria-label="Cancel"
        className={ROUND_ACTION}
        onClick={() => chatCancel({ chatID })}
      >
        <Square className="fill-current" aria-hidden />
      </Button>
    );
  } else if (send.status === 'held') {
    action = (
      <>
        <Button type="button" size="sm" disabled={!ready} onClick={() => follow(retry())}>
          {send.clusterID === clusterID ? 'Retry' : <RetryOn clusterID={send.clusterID} />}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={discard}>
          Discard
        </Button>
      </>
    );
  } else {
    action = (
      <Button type="submit" size="icon" aria-label="Send" className={ROUND_ACTION} disabled={!canSend}>
        <ArrowUp aria-hidden />
      </Button>
    );
  }

  return (
    <form
      className="flex shrink-0 flex-col gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        onSend();
      }}
    >
      {/* Named for the model that refused, since another may still take the chat: the draft stays and Send stays open. */}
      {refusal?.kind === 'context-full' && (
        <p className="text-xs text-destructive">
          This chat is longer than {modelOf(models, refusal.model)?.label ?? refusal.model.id} can read. Pick a model
          that reads more, or start a new chat.
        </p>
      )}
      {refusal?.kind === 'sandbox-changed' && (
        <p className="text-xs text-destructive">
          {openChat
            ? "This chat's sandbox switch changed. Check it, then send again."
            : 'The sandbox default for new chats changed. Check it, then send again.'}
        </p>
      )}
      {refusal?.kind === 'network-changed' && (
        <p className="text-xs text-destructive">This chat&apos;s network switch changed. Check it, then send again.</p>
      )}
      {refusal?.kind === 'permission-mode-changed' && (
        <p className="text-xs text-destructive">This chat&apos;s permission mode changed. Check it, then send again.</p>
      )}
      {/* A pick for a new chat waits on its cluster's mode, so Send does too, wherever the sandbox stands. */}
      {(sandboxAvailable === true || modeWaits) && clusterMode === undefined && clusterModeReadError !== null && (
        <p className="flex items-center gap-2 text-xs text-destructive">
          <span>The cluster&apos;s permission mode could not be read.</span>
          <Button type="button" size="xs" variant="outline" onClick={retryClusterMode}>
            Try again
          </Button>
        </p>
      )}
      {shownView && (
        <p className="flex w-fit items-center gap-1 rounded-full border px-2 text-xs text-muted-foreground">
          <span>{viewLine(shownView.where, selectedCount, Math.min(selection.length, MAX_SELECTED), riding)}</span>
          {riding && (
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label="Don't send the selected lines"
              onClick={() => setRemoved(selection)}
            >
              <X aria-hidden />
            </Button>
          )}
        </p>
      )}
      {onShowWaiting && (
        <p className="flex items-center gap-2 text-xs text-muted-foreground">
          <span>An agent is waiting on you.</span>
          <Button type="button" size="xs" variant="outline" onClick={onShowWaiting}>
            Show
          </Button>
        </p>
      )}
      {/* A send in flight or held draws its chips as it left, with no ×, wherever the
          composer is: they are what it carries, and what Retry resends. */}
      {send.status === 'sending' || send.status === 'held' ? (
        <ContextChips view={send.dashboard?.view ?? null} object={send.dashboard?.object ?? null} />
      ) : (
        onDashboard && (
          <ContextChips
            view={dashboard.view}
            object={dashboard.object}
            onRemoveView={removeChip(dashboard.removeView)}
            onRemoveObject={removeChip(dashboard.removeObject)}
          />
        )
      )}
      <div className="flex flex-col gap-1">
        {/* A new chat's box is tall with Send under the text, unless asked for one line; an open chat's is one line with Send beside it.
            Tall, it is 123px empty: an 84px text area over a 37px toolbar. */}
        <div
          className={`flex rounded-[10px] border bg-background focus-within:border-ring dark:bg-card ${compact ? 'items-end shadow-sm' : 'flex-col shadow-[0_8px_24px_rgb(0_0_0/0.08),0_1px_3px_rgb(0_0_0/0.06)]'}`}
        >
          {compact && (
            <div className="shrink-0 p-1.5">
              <ContextPopover />
            </div>
          )}
          <textarea
            ref={box}
            {...PROSE_TEXT}
            value={draft}
            // What is in flight is what the box shows, so it must not change under it.
            readOnly={send.status === 'sending' || send.status === 'held' || unfiled || waiting}
            placeholder={placeholder}
            rows={1}
            className={`max-h-60 w-full resize-none bg-transparent px-3.5 field-sizing-content placeholder:text-muted-foreground focus:outline-none ${compact ? 'min-h-12 py-3.5 text-base/5' : 'min-h-21 pt-3.5 pb-1 text-sm/5'}`}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              // Enter while an IME is composing confirms the character, not the message.
              if (e.key !== 'Enter' || e.shiftKey || e.nativeEvent.isComposing) return;
              e.preventDefault();
              onSend();
            }}
          />
          <div
            className={`flex shrink-0 gap-2 ${compact ? 'justify-end p-1.5' : 'h-9.25 justify-between px-px pb-px'}`}
          >
            {!compact && <ContextPopover />}
            {action}
          </div>
        </div>
        {/* The chat's settings. Wraps rather than clip at the dashboard sidebar's narrowest. */}
        <div className="flex flex-wrap items-center justify-between gap-1 px-1">
          <div className="flex min-w-0 items-center gap-0.5">
            {/* Outside is only ever said where there is a sandbox, so it is drawn
                even before Local-Server says whether there is one. */}
            {(sandboxAvailable === true || shownSandboxDisabled === true) && (
              <SandboxPopover
                sandboxDisabled={shownSandboxDisabled}
                chat={openChat ? { switching, onSwitch: switchSandbox } : undefined}
                thisMessage={sandboxDisabledThisTurn}
                onThisMessage={setSandboxDisabledThisTurn}
                held={send.status === 'held'}
              />
            )}
            {showNetwork && (
              <NetworkSwitch
                networkEnabled={networkEnabled}
                available={networkAvailable}
                switching={switching}
                onSwitch={onSwitchNetwork}
              />
            )}
            {chatID !== null && <ChatGrants chatID={chatID} />}
          </div>
          <div className="ml-auto flex min-w-0 items-center gap-1">
            {pick && models.length > 0 && !unfiled && (
              <ModelPicker models={models} pick={pick} picked={picked} onPick={setPick} />
            )}
            {/* Modes decide only what sandboxed commands send, as Settings › Permissions says. */}
            {inSandbox && !unfiled && (
              <ModePopover
                clusterID={send.status === 'held' ? send.clusterID : clusterID}
                clusterMode={clusterMode}
                mode={shownMode}
                // A pick made while a new chat's first send is out would be
                // cleared by its answer, so the menu waits for it.
                disabled={send.status === 'held' || send.status === 'sending' || (openChat && switching)}
                onPick={openChat ? onSwitchPermissionMode : setNewChatMode}
              />
            )}
          </div>
        </div>
      </div>
      {showNetwork && networkAvailable === false && (
        <p className="px-1 text-xs text-muted-foreground">No network on this machine: {networkReason}</p>
      )}
    </form>
  );
}

// Why a new chat's box takes no text: the window has no cluster to file it under, or its
// cluster cannot start a turn.
function newChatWaitingWords(standing: ClusterStanding, clusterID: string | undefined): string {
  if (clusterID === undefined) return 'Pick a cluster to start a chat';
  if (standing === 'disabled') return 'This cluster is disabled. Pick another to start a chat';
  if (standing === 'not-from-kubeconfig' || standing === 'context-gone')
    return 'This cluster isn’t in your kubeconfig. Pick another to start a chat';
  return 'Waiting for this cluster…';
}

// A held send is retried under the cluster it left with, so a composer that does
// not yet know its chat's cluster names it.
function RetryOn({ clusterID }: { clusterID: string }) {
  const { clusters } = useClusters();
  const cluster = clusters?.find((c) => c.id === clusterID);
  return (
    <>
      Retry on <VisibleText text={cluster ? displayName(cluster) : 'its cluster'} />
    </>
  );
}
