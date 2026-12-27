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
import { useContext, useEffect, useId, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import type { ReactNode } from 'react';
import { useMutation } from 'urql';

import { ContextChips } from '@/components/chat/context-chips';
import { ModePopover, OutsideModePopover, useClusterMode } from '@/components/chat/mode-popover';
import { RefusalLine } from '@/components/chat/refusal-line';
import { SandboxPopover } from '@/components/chat/sandbox-popover';
import { ModelPicker } from '@/components/primitives/model-picker';
import { PROSE_TEXT } from '@/components/primitives/text-entry';
import { VisibleText } from '@/components/primitives/visible-text';
import { graphql } from '@/gql';
import type { ChatMode, PermissionMode } from '@/gql/graphql';
import type { AppMode } from '@/lib/app-mode';
import { pickAttachments } from '@/lib/attachment-picker';
import type { AttachmentPick } from '@/lib/attachment-picker';
import type { Created } from '@/lib/chat-outbox';
import { AskAgainOfferedContext, MAX_ATTACHMENTS, useChatOutbox } from '@/lib/chat-outbox';
import { chatModeOf, inFlight } from '@/lib/chats';
import type { ChatMessage, ChatToolCall } from '@/lib/chats';
import { displayName, useClusters } from '@/lib/clusters';
import { useDashboardContext } from '@/lib/dashboard-view';
import { useDialog } from '@/lib/dialog';
import { hasSnapshot, snapshotState } from '@/lib/graphql/use-folded-subscription';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import { createLogViewportHandle } from '@/lib/log-viewport';
import type { SelectedLine } from '@/lib/log-viewport';
import { useLogWindows } from '@/lib/log-windows';
import { MAX_SELECTED, snapshotOf } from '@/lib/logs-snapshot';
import { modelOf, seedPick, useModels } from '@/lib/models';
import type { ModelPick } from '@/lib/models';
import { isMacOS, isWindows } from '@/lib/platform';
import type { SandboxState } from '@/lib/sandbox';
import { patchSandbox } from '@/lib/sandbox-settings';
import type { SandboxSettings, SandboxSettingsPatch } from '@/lib/sandbox-settings';

import { AttachButton } from './attach-button';
import { AttachmentNotes } from './attachment-notes';
import { ChatGrants } from './grants';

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
   * The open chat's model, which its sends run on: the pick whose set is out, else
   * the chat's as the list watch has it. Undefined until the watch delivers the chat.
   * A chat not yet started holds its pick in the outbox entry.
   */
  chatModel?: ModelPick;
  /** Sets the open chat's model. */
  onSwitchModel?: (pick: ModelPick) => void;
  /**
   * Present while a request waits on the user in a message before the last, which
   * the transcript never scrolls to by itself. Show scrolls to it; it never approves.
   */
  onShowWaiting?: () => void;
  /** The first send from a null `chatID` created this chat. */
  onCreated?: (chatID: string) => void;
  /** What the machine can do: whether it has a sandbox, and whether that can be given full network access. */
  sandboxState: SandboxState;
  /**
   * The open chat's sandbox, or the default a chat that has not started is created
   * with, under what its outbox entry sets. Undefined until its watch delivers it.
   */
  sandbox?: SandboxSettings;
  /** The revision of the defaults a chat that has not started is created from, which its create names. */
  sandboxDefaultsRevision?: number;
  /** Whether the read of the default a new chat's sandbox starts at failed. */
  sandboxDefaultsReadFailed?: boolean;
  /** Reads it again. */
  onRetrySandboxDefaults?: () => void;
  /**
   * Which side the open chat's stored sandbox is on, without a press still out: the
   * mode button keeps it until the press is confirmed.
   */
  storedSandboxEnabled?: boolean;
  /**
   * Whether the stored sandbox, or a new chat's default, may differ from the one
   * drawn: a press is out, or its watch is not live. An open chat's mode rides the
   * same watch. Send waits for it.
   */
  sandboxPending?: boolean;
  /**
   * The open chat's permission mode, undefined until the list watch delivers the
   * chat. A chat not yet started holds its pick in the outbox entry.
   */
  permissionMode?: PermissionMode;
  /** A switch or a default is in flight. Send waits for it, so the message runs under the press. */
  switching?: boolean;
  /** Sets the fields of the open chat's sandbox the patch names. */
  onSwitchSandbox?: (patch: SandboxSettingsPatch) => void;
  /** Sets the open chat's permission mode. */
  onSwitchPermissionMode?: (mode: PermissionMode) => void;
  /** Draw a new chat's box one line high, as an open chat's is. */
  oneLine?: boolean;
};

const noop = () => {};

// A new chat starts without full network access where the machine has none, whatever its
// cluster's default says: Local-Server refuses a create that names it.
function newChatSandboxOf(sandbox: SandboxSettings, fullNetworkAvailable: boolean | undefined): SandboxSettings {
  return fullNetworkAvailable === false ? patchSandbox(sandbox, { capabilities: { fullNetwork: false } }) : sandbox;
}

// A notice turn runs on the chat's model, so a pick sends the chat to its provider.

// Send and Cancel share one look, so only the icon changes as a turn starts and ends.
const ROUND_ACTION = 'shrink-0 rounded-full bg-foreground text-background hover:bg-foreground/90 disabled:opacity-50';

// What the composer reads while no view rides the send. Nothing writes it.
const NO_VIEWPORT = createLogViewportHandle();

// The chip's words: what rides the send with the view. `count` is every line
// selected, `carried` the lines the send would carry.
function viewLine(count: number, carried: number, riding: boolean): string {
  const view = 'With the log view';
  if (count === 0) return view;
  const lines = `${count} selected ${count === 1 ? 'line' : 'lines'}`;
  if (!riding) return `${view} (${lines} not sent)`;
  if (carried < count) return `${view} and ${lines} (the first ${carried} sent)`;
  return `${view} and ${lines}`;
}

/** A read Send waits on that failed, and the way to ask again. */
function ReadFailure({ onRetry, children }: { onRetry: () => void; children: ReactNode }) {
  return (
    <p className="flex items-center gap-2 text-xs text-destructive">
      <span>{children}</span>
      <Button type="button" size="xs" variant="outline" onClick={onRetry}>
        Try again
      </Button>
    </p>
  );
}

export function ChatComposer({
  chatID,
  mode,
  belongsTo,
  clusterID,
  phase,
  messages,
  revision = null,
  chatModel,
  onSwitchModel = noop,
  onShowWaiting,
  onCreated,
  sandboxState,
  sandbox,
  sandboxDefaultsRevision,
  sandboxDefaultsReadFailed = false,
  onRetrySandboxDefaults = noop,
  storedSandboxEnabled,
  sandboxPending = false,
  permissionMode,
  switching = false,
  onSwitchSandbox = noop,
  onSwitchPermissionMode = noop,
  oneLine = false,
}: ChatComposerProps) {
  const { models, snapshotComplete } = useModels();
  const { openDialog } = useDialog();
  const openChat = chatID !== null;
  // A chat not yet started is seeded once the catalog's first snapshot has
  // answered: before it there is no first model.
  const seed = !openChat && snapshotComplete ? seedPick(models) : undefined;
  const {
    draft,
    send,
    refusal,
    refusedAskAgain,
    pick: newChatPick,
    sandbox: newChatSandbox,
    setSandbox: setNewChatSandbox,
    permissionMode: newChatMode,
    setPermissionMode: setNewChatMode,
    setDraft,
    focusRequested,
    clearFocusRequest,
    setPick,
    removedChips,
    setRemovedChips,
    attachments,
    dropped,
    attach,
    detach,
    submit,
    retry,
    discard,
    settle,
  } = useChatOutbox(mode, chatID, clusterID, seed);
  // An open chat runs on its model, which another window's pick reaches.
  const pick = openChat ? (chatModel ?? null) : newChatPick;
  // Text joined onto the draft from outside asks for the box, the caret after the text.
  const box = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (!focusRequested) return;
    const el = box.current!;
    el.focus();
    el.setSelectionRange(el.value.length, el.value.length);
    clearFocusRequest();
  }, [focusRequested, clearFocusRequest]);
  // The pick is never moved for the catalog: a model that left, or an effort it no
  // longer offers, is sent as it is, and the server's refusal says what to change.
  const picked = modelOf(models, pick?.model ?? null);
  const [, chatCancel] = useMutation(ChatCancelMutation);

  // What the user looks at rides the send, in chat mode on a chat: this chat's live card
  // or log window, whichever they were in last, with the selected lines unless × removed
  // them. A card's viewer and a window's mirror write a new selection array only for a new
  // selection, so reading it by identity keeps a following tail from drawing the composer
  // again, and a new selection is never `removed`.
  const { shownViewOf } = useLogWindows();
  // A view rides only while its call is in the transcript: a resend can delete it,
  // and Local-Server refuses a send naming a call the chat does not hold.
  const callIDs = useMemo(() => new Set(messages.flatMap((m) => m.toolCalls.map((call) => call.id))), [messages]);
  const lastView = mode === 'chat' && chatID !== null ? shownViewOf(chatID) : null;
  const shownView = lastView && callIDs.has(lastView.callId) ? lastView : null;
  const viewport = shownView?.viewport ?? NO_VIEWPORT;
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
  // Only what the user picks in the OS picker is attached, to the draft's entry,
  // which outlives the composer while the picker is open, and only as a path:
  // attaching grants nothing.
  const chatSandbox =
    openChat || !sandbox
      ? sandbox
      : newChatSandboxOf(patchSandbox(sandbox, newChatSandbox), sandboxState.fullNetworkAvailable);
  const draftSandboxed = sandboxState.available === true && chatSandbox?.enabled === true;
  const onPick = (want: AttachmentPick) => {
    void pickAttachments(want).then((answer) => attach(answer.attachments, answer.dropped));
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
  // A refused Ask again's line names the button only while it would send the same
  // question from the same row: the transcript can change under it.
  const offered = useContext(AskAgainOfferedContext);
  const askAgainOffered =
    offered !== null &&
    refusedAskAgain !== null &&
    offered.failedID === refusedAskAgain.failedID &&
    offered.question === refusedAskAgain.question;
  const settled = send.status === 'idle';
  // A chat not yet started is created under the mode picked for it, else its
  // cluster's, which the send names; a held one is retried under the cluster it
  // left with. An open chat runs under its own.
  const {
    clusterMode,
    live: clusterModeLive,
    readError: clusterModeReadError,
    retry: retryClusterMode,
  } = useClusterMode(send.status === 'held' ? send.clusterID : clusterID);
  const startMode = newChatMode ?? clusterMode;
  // A new chat with no pick starts at its cluster's mode, which may be one held through a reconnect.
  const startModePending = !openChat && newChatMode === null && !clusterModeLive;
  // A setting may not be the one drawn: Send, Retry and the mode button wait.
  const settingsPending = switching || sandboxPending || startModePending;
  // Full network access on waits for the machine's word: until then the button that shows it is
  // not drawn, and Local-Server refuses it where the machine has none.
  const fullNetworkUnsettled =
    sandboxState.fullNetworkAvailable === undefined && chatSandbox?.capabilities.fullNetwork === true;
  // A create refused because the defaults changed can answer before the watch
  // shows them: until it does, the sandbox drawn is the one refused.
  const refusedDefaults =
    refusal?.kind === 'sandbox-defaults-changed' &&
    refusal.revision !== null &&
    sandboxDefaultsRevision !== undefined &&
    sandboxDefaultsRevision <= refusal.revision;
  // What a send creates its chat with, null until both are known. An open chat's
  // send names neither: Local-Server reads the chat's own as each action and command
  // starts.
  const create =
    openChat ||
    startMode === undefined ||
    chatSandbox === undefined ||
    sandboxDefaultsRevision === undefined ||
    refusedDefaults ||
    fullNetworkUnsettled
      ? null
      : { permissionMode: startMode, sandbox: chatSandbox, sandboxDefaultsRevision };
  // A held create is drawn as it left, since Retry resends it so.
  const heldCreate = send.status === 'held' ? send.create : null;
  const shownSandbox = heldCreate?.sandbox ?? chatSandbox;
  const shownMode = openChat ? permissionMode : (heldCreate?.permissionMode ?? startMode);
  // A new chat's send in flight or held fixes its mode and sandbox: its answer
  // clears the entry's picks, so a pick made meanwhile would be drawn but never sent.
  const createLocked = !openChat && (send.status === 'held' || send.status === 'sending');
  const modeLocked = settingsPending || createLocked;
  // An open chat's press joins a set still out, so only a held send fixes its sandbox.
  const sandboxLocked = openChat ? send.status === 'held' : createLocked || switching || sandboxPending;
  // The mode button's side: an open chat's stored one, whatever press is still out.
  const outside = (storedSandboxEnabled ?? shownSandbox?.enabled) === false;
  const compact = openChat || oneLine;
  // A chat not yet started keeps its entry under its cluster: with none, nothing is written.
  const unfiled = !openChat && clusterID === undefined;
  const attachButton = (
    <AttachButton
      oneOSPicker={isMacOS()}
      onPick={onPick}
      disabled={!settled || unfiled}
      unavailable={isWindows() ? 'Attaching files and folders is not available on Windows.' : undefined}
    />
  );
  // Send waits only on what it echoes: whether the cluster and the model can run a
  // turn is the server's to say. `streaming` is checked here as well as behind the
  // Cancel button, so Enter refuses for the same reason the button is not a Send:
  // one turn per chat. With no pick, a press after the catalog's first snapshot
  // says it is empty.
  const canSend =
    settled &&
    clusterID !== undefined &&
    (pick !== null || (!openChat && snapshotComplete)) &&
    hasSnapshot(phase) &&
    !streaming &&
    !settingsPending &&
    (openChat ? permissionMode !== undefined : create !== null) &&
    attachments.length <= MAX_ATTACHMENTS &&
    draft.trim() !== '';
  // A new chat's draft waits under its cluster, so with none the box takes no text;
  // why is said once the clusters watch has answered or was refused.
  let unfiledReason: string | undefined;
  if (unfiled) {
    switch (snapshotState(phase)) {
      case 'loading':
        break;
      case 'failed':
        unfiledReason = 'The clusters could not be loaded.';
        break;
      case 'held':
        unfiledReason = 'Pick a cluster to start a chat';
        break;
    }
  }
  const placeholder = unfiledReason ?? (openChat ? 'Reply' : 'How can I help?');
  // A draft carried in by "Start a new one" hides the placeholder, so the reason is said beside the box.
  const reasonID = useId();
  const reasonShown = unfiledReason !== undefined && draft !== '';

  const follow = async (outcome: Promise<Created | null>) => {
    const created = await outcome;
    if (created && mounted.current && created.clusterID === scope.current) onCreated?.(created.chatID);
  };

  const onSend = () => {
    if (canSend) {
      // Read at the press: a card's viewer as it is, a window's mirror as its last push left it.
      const shown = viewport.get();
      const snapshot = shownView
        ? snapshotOf(shownView, shown.selection === removed ? { ...shown, selection: [], selectedCount: 0 } : shown)
        : null;
      void follow(submit(pick, snapshot, onDashboard ? dashboard.context : null, create));
    }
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
    // An open chat's retry runs under the chat's mode as it is then, so it waits as Send does.
    action = (
      <>
        <Button
          type="button"
          size="sm"
          disabled={openChat && (permissionMode === undefined || settingsPending)}
          onClick={() => follow(retry())}
        >
          {send.clusterID === clusterID ? 'Retry' : <RetryOn clusterID={send.clusterID} />}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={discard}>
          Discard
        </Button>
      </>
    );
  } else if (draft.trim() !== '') {
    // Only once there is something to send; drawn disabled, it says the send must wait.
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
      {/* A refused draft stays in the box, which shows it was not sent; Ask again leaves nothing there, so its refusal is said even with no line of its own. */}
      {(refusal !== null || refusedAskAgain !== null) && (
        <p className="text-xs text-destructive">
          {refusal ? (
            <RefusalLine
              refusal={refusal}
              openChat={openChat}
              sentBy={refusedAskAgain === null ? undefined : 'ask-again'}
              askAgainOffered={askAgainOffered}
            />
          ) : (
            'Ask again was not sent: the chat changed meanwhile.'
          )}
        </p>
      )}
      {/* The question as Ask again sent it, to copy: its row can go, or end up under another question. */}
      {refusedAskAgain !== null && refusedAskAgain.question !== '' && (
        <blockquote className="max-h-24 overflow-y-auto rounded-lg bg-muted px-3 py-2 text-xs whitespace-pre-wrap">
          {refusedAskAgain.question}
        </blockquote>
      )}
      {/* A new chat's send names its mode, so Send waits on its cluster's, wherever the sandbox stands. */}
      {startModePending && clusterModeReadError !== null && (
        <ReadFailure onRetry={retryClusterMode}>The cluster&apos;s permission mode could not be read.</ReadFailure>
      )}
      {!openChat && sandboxDefaultsReadFailed && (
        <ReadFailure onRetry={onRetrySandboxDefaults}>
          The sandbox settings for new chats could not be read.
        </ReadFailure>
      )}
      {!openChat && fullNetworkUnsettled && sandboxState.failed && (
        <ReadFailure onRetry={sandboxState.retry}>
          Whether this computer can give a chat full network access could not be read.
        </ReadFailure>
      )}
      {shownView && (
        <p className="flex w-fit items-center gap-1 rounded-full border px-2 text-xs text-muted-foreground">
          <span>{viewLine(selectedCount, Math.min(selection.length, MAX_SELECTED), riding)}</span>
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
      {reasonShown && (
        <p id={reasonID} className="text-xs text-muted-foreground">
          {unfiledReason}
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
        <ContextChips
          view={send.dashboard?.view ?? null}
          object={send.dashboard?.object ?? null}
          attachments={send.attachments}
        />
      ) : (
        <>
          <ContextChips
            view={onDashboard ? dashboard.view : null}
            object={onDashboard ? dashboard.object : null}
            attachments={attachments}
            onRemoveView={removeChip(dashboard.removeView)}
            onRemoveObject={removeChip(dashboard.removeObject)}
            onDetach={(path) => {
              detach(path);
              box.current?.focus();
            }}
          />
          <AttachmentNotes attachments={attachments} dropped={dropped} grantable={draftSandboxed} />
        </>
      )}
      <div className="flex flex-col gap-1">
        {/* A new chat's box is tall with Send under the text, unless asked for one line; an open chat's is one line with Send beside it.
            Tall, it is 154px empty: a 104px text area over a 48px toolbar, Send 12px in from its corner and + 2px from its two edges.
            The +, the placeholder and the sandbox icon start on one line, 16px in, and the mode ends 16px in. */}
        {/* No focus border: the box is the page's one input, and its caret says it has focus. */}
        <div
          className={`flex rounded-[10px] border bg-background dark:bg-card ${compact ? 'items-end shadow-sm' : 'flex-col shadow-[0_8px_24px_rgb(0_0_0/0.08),0_1px_3px_rgb(0_0_0/0.06)]'}`}
        >
          {compact && (
            // No right padding: the text starts 12px past the + icon.
            <div className="shrink-0 py-1.5 pl-1.5">{attachButton}</div>
          )}
          <textarea
            ref={box}
            {...PROSE_TEXT}
            value={draft}
            // What is in flight is what the box shows, so it must not change under it.
            readOnly={send.status === 'sending' || send.status === 'held' || unfiled}
            placeholder={placeholder}
            // A name of its own, so a placeholder that says why the box takes no text is not
            // read again from the line that describes it.
            aria-label="Message"
            aria-describedby={reasonShown ? reasonID : undefined}
            rows={1}
            className={`max-h-60 w-full resize-none bg-transparent field-sizing-content placeholder:text-muted-foreground focus:outline-none ${compact ? 'min-h-12 py-3.5 pr-3.5 pl-0.5 text-base/5' : 'min-h-26 px-3.5 pt-3.5 pb-1 text-sm/5'}`}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              // Enter while an IME is composing confirms the character, not the message.
              if (e.key !== 'Enter' || e.shiftKey || e.nativeEvent.isComposing) return;
              e.preventDefault();
              onSend();
            }}
          />
          {(!compact || action) && (
            // Tall, the toolbar keeps Send's height while Send is hidden, so typing moves nothing.
            <div
              className={`flex shrink-0 gap-2 ${compact ? 'justify-end p-1.5' : 'min-h-12 justify-between pr-3 pb-3 pl-0.5'}`}
            >
              {!compact && (
                // Below the toolbar's padding, so + sits as far from the bottom edge as from the left.
                <div className="-mb-2.5 self-end">{attachButton}</div>
              )}
              {action}
            </div>
          )}
        </div>
        {/* The chat's settings, on one line at any width: as the row narrows, the effort
            hides, then Sandbox's label, then the model's name truncates. The mode is never cut. */}
        <div
          className={`@container/settings flex items-center justify-between gap-1 ${compact ? 'pr-1.75 pl-1' : 'pr-3 pl-2'}`}
        >
          <div className="flex shrink-0 items-center gap-0.5">
            {/* Outside is only ever said where there is a sandbox, so it is drawn
                even before Local-Server says whether there is one. */}
            {(sandboxState.available === true || shownSandbox?.enabled === false) && (
              <SandboxPopover
                // Keyed by the chat's entry: the new-chat composer outlives a cluster
                // switch, and a dialog opened for one cluster's chat must not confirm another's.
                key={openChat ? chatID : clusterID}
                sandbox={shownSandbox}
                // A held create is drawn as it left, whatever its default is now.
                pending={sandboxPending && heldCreate === null}
                sandboxState={sandboxState}
                locked={sandboxLocked}
                onSwitch={openChat ? onSwitchSandbox : setNewChatSandbox}
                onOpenSettings={() => openDialog('settings', 'Sandbox')}
              />
            )}
            {chatID !== null && <ChatGrants chatID={chatID} />}
          </div>
          {/* The model, its effort and the mode, 8px apart, each hover box padded evenly. */}
          <div className="ml-auto flex min-w-0 items-center">
            {pick && !unfiled && (
              <ModelPicker
                className="px-1"
                effortClassName="@max-[18rem]/settings:hidden"
                models={models}
                pick={pick}
                picked={picked}
                onPick={openChat ? onSwitchModel : setPick}
                onManageProviders={() => openDialog('settings', 'Providers')}
              />
            )}
            {/* Modes decide only what sandboxed commands send, as Settings › Permissions says;
                outside, every command asks, which reads as Manual. While either setting is
                unsettled, the last one shown stays, disabled. */}
            {outside && !unfiled && (
              <OutsideModePopover disabled={modeLocked} onOpenSettings={() => openDialog('settings', 'Permissions')} />
            )}
            {sandboxState.available === true && !outside && !unfiled && (
              <ModePopover
                // Which side the chat starts on decides its mode, so none is named until it is known.
                mode={shownSandbox === undefined ? undefined : shownMode}
                disabled={modeLocked}
                onPick={openChat ? onSwitchPermissionMode : setNewChatMode}
                onOpenSettings={() => openDialog('settings', 'Permissions')}
              />
            )}
          </div>
        </div>
      </div>
    </form>
  );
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
