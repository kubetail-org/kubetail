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

// What a window has typed into a chat but not yet delivered: the draft in the box
// and the send in flight, one entry per chat. The entries live above the routes
// because the composer unmounts under them — the first send moves chat mode to the
// new chat's route, and a chat deleted elsewhere takes its pane down — and a send
// must settle into its entry whatever became of the box that started it.
import type { ReactNode } from 'react';
import { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react';
import { useMutation } from 'urql';

import { graphql } from '@/gql';
import type { ChatAttachmentInput, LogsViewSnapshotInput, PermissionMode } from '@/gql/graphql';
import type { AppMode } from '@/lib/app-mode';
import { chatModeOf } from '@/lib/chats';
import { NONE_REMOVED } from '@/lib/dashboard-view';
import type { DashboardSend, RemovedChips } from '@/lib/dashboard-view';
import { showsOwnRefusals } from '@/lib/graphql/refusal';
import type { ModelPick, ModelRef } from '@/lib/models';

const ChatSendMutation = graphql(`
  mutation ChatSend(
    $chatID: ChatID
    $mode: ChatMode!
    $clusterID: ClusterID!
    $sandboxDisabled: Boolean!
    $networkEnabled: Boolean!
    $networkThisTurn: Boolean!
    $sandboxDisabledThisTurn: Boolean!
    $providerID: String!
    $modelID: String!
    $effort: String!
    $requestID: String!
    $content: String!
    $snapshot: LogsViewSnapshotInput
    $permissionMode: PermissionMode
    $dashboard: DashboardContextInput
    $attachments: [ChatAttachmentInput!]
  ) {
    chatSend(
      chatID: $chatID
      mode: $mode
      clusterID: $clusterID
      sandboxDisabled: $sandboxDisabled
      networkEnabled: $networkEnabled
      networkThisTurn: $networkThisTurn
      sandboxDisabledThisTurn: $sandboxDisabledThisTurn
      providerID: $providerID
      modelID: $modelID
      effort: $effort
      requestID: $requestID
      content: $content
      snapshot: $snapshot
      permissionMode: $permissionMode
      dashboard: $dashboard
      attachments: $attachments
    ) {
      id
      chatID
      seq
      commitRevision
      status
    }
  }
`);

const ChatResendMutation = graphql(`
  mutation ChatResend(
    $chatID: ChatID!
    $fromID: MessageID!
    $sandboxDisabled: Boolean!
    $providerID: String!
    $modelID: String!
    $effort: String!
    $requestID: String!
    $content: String!
    $attachments: [ChatAttachmentInput!]
  ) {
    chatResend(
      chatID: $chatID
      fromID: $fromID
      sandboxDisabled: $sandboxDisabled
      providerID: $providerID
      modelID: $modelID
      effort: $effort
      requestID: $requestID
      content: $content
      attachments: $attachments
    ) {
      id
      chatID
      seq
      commitRevision
      status
    }
  }
`);

/**
 * What every send names of its chat's settings: the sandbox switch as the sender
 * sees it, which Local-Server checks a send against. A send runs under the chat's
 * own mode and network.
 */
export type Switches = { sandboxDisabled: boolean };

/**
 * What changes one message's turn alone: the internet for its sandboxed
 * commands, or running them outside the sandbox. One at most, since network
 * is the sandbox's.
 */
export type ThisTurn = 'network' | 'outside' | null;

/**
 * A file or a folder the user picked in the OS picker to send with the draft, by
 * its path alone. Only the picker's answer makes one: nothing a page, a command or
 * the model prints does. Attaching grants nothing.
 */
export type Attachment = ChatAttachmentInput;

export const NO_ATTACHMENTS: Attachment[] = [];

/** How many files and folders one send attaches: Local-Server refuses more. */
export const MAX_ATTACHMENTS = 10;

/**
 * The mode and network a chat a send creates starts with. A null mode leaves the
 * chat at its cluster's.
 */
type CreateSettings = { permissionMode: PermissionMode | null; networkEnabled: boolean };

/**
 * What a send carries beside its text and switches: the snapshot of the focused log
 * view, the dashboard context, the attachments, and `create`, null for an open
 * chat. Ask again and a resend carry none of the draft's: a Reload carries its
 * question's attachments.
 */
type Carried = {
  snapshot: LogsViewSnapshotInput | null;
  dashboard: DashboardSend | null;
  attachments: Attachment[];
  create: CreateSettings | null;
};

const NOTHING_CARRIED: Carried = { snapshot: null, dashboard: null, attachments: NO_ATTACHMENTS, create: null };

/**
 * How far a send has got. One value, so a held send cannot also be settled. A send in
 * flight keeps the dashboard context and the attachments it carries, whose chips the
 * composer draws, and whether it is an Edit, whose text the user typed and no closed
 * dialog holds.
 */
export type Send =
  | { status: 'idle' }
  | {
      status: 'sending';
      requestID: string;
      content: string;
      dashboard: DashboardSend | null;
      attachments: Attachment[];
      edit: boolean;
    }
  /**
   * No answer came. It may have committed, so Retry resends the same id, cluster,
   * pick, switches, turn's toggle, snapshot, dashboard context, attachments, a
   * create's mode and network, and question it asks again from — and under the same
   * ownership, since a held Ask again is still not the draft's send.
   * `edit` is whether a resend is an Edit, whose text the user typed, or a Reload.
   * `failedID` is the failed answer an Ask again asks the question of.
   */
  | {
      status: 'held';
      requestID: string;
      content: string;
      clusterID: string;
      pick: ModelPick;
      switches: Switches;
      thisTurn: ThisTurn;
      snapshot: LogsViewSnapshotInput | null;
      dashboard: DashboardSend | null;
      attachments: Attachment[];
      create: CreateSettings | null;
      own: boolean;
      fromID: string | null;
      edit: boolean;
      failedID: string | null;
    }
  /**
   * Accepted, its answer committed at `commitRevision`; over once the messages watch
   * holds the answer with this id, or a complete read at or past that revision: one
   * that lacks the answer was read after another window deleted it. Its seq would not
   * do: a resend's answer takes a place the deleted rows held.
   */
  | { status: 'awaiting'; id: string; commitRevision: number };

const IDLE: Send = { status: 'idle' };

/**
 * Why the last send was refused, when the composer has something to say about it.
 * A refusal of the model carries what the send named: the composer's pick can move
 * on — or an Ask again can have run on another — and the refusal is still that
 * model's. A changed switch means the chat's sandbox switch was not what the
 * sender saw. `no-model` is the webview's own: a submit with no pick,
 * which the composer allows only once the catalog has answered empty.
 */
export type Refusal =
  | { kind: 'context-full'; model: ModelRef }
  | { kind: 'model-unavailable'; model: ModelRef }
  | { kind: 'effort-unavailable'; model: ModelRef; effort: string }
  | { kind: 'provider-has-no-models'; model: ModelRef }
  | { kind: 'sandbox-changed' }
  | { kind: 'cluster-disabled' }
  | { kind: 'cluster-not-in-kubeconfig' }
  | { kind: 'attachment-refused'; path: string; reason: string }
  | { kind: 'no-model' };

/** A send's first GraphQL error, whose code picks the refusal and whose words a line can draw. */
type SendError = { message: string; extensions?: { code?: unknown; path?: unknown } };

/**
 * The refusal each send error code is, given the pick the send named and the
 * error. A code not here has no line of its own.
 */
const REFUSALS: Record<string, (pick: ModelPick, error: SendError) => Refusal> = {
  KUBETAIL_CHAT_CONTEXT_FULL: (pick) => ({ kind: 'context-full', model: pick.model }),
  KUBETAIL_MODEL_UNAVAILABLE: (pick) => ({ kind: 'model-unavailable', model: pick.model }),
  KUBETAIL_MODEL_EFFORT_UNAVAILABLE: (pick) => ({ kind: 'effort-unavailable', model: pick.model, effort: pick.effort }),
  KUBETAIL_MODEL_PROVIDER_HAS_NO_MODELS: (pick) => ({ kind: 'provider-has-no-models', model: pick.model }),
  KUBETAIL_CHAT_SANDBOX_CHANGED: () => ({ kind: 'sandbox-changed' }),
  KUBETAIL_CHAT_CLUSTER_DISABLED: () => ({ kind: 'cluster-disabled' }),
  KUBETAIL_CHAT_CLUSTER_NOT_IN_KUBECONFIG: () => ({ kind: 'cluster-not-in-kubeconfig' }),
  KUBETAIL_CHAT_ATTACHMENT_REFUSED: (_, error) => ({
    kind: 'attachment-refused',
    path: typeof error.extensions?.path === 'string' ? error.extensions.path : '',
    reason: error.message,
  }),
};

/**
 * The refusal a send's error is, given the pick the send named; null for one with
 * no line of its own.
 */
function refusalOf(error: SendError | undefined, pick: ModelPick): Refusal | null {
  const code = error?.extensions?.code;
  return error && typeof code === 'string' && Object.hasOwn(REFUSALS, code) ? REFUSALS[code](pick, error) : null;
}

// The composer or the dialog draws these refusals, so `FailedWriteNotice` leaves
// them out; it still shows a send that never arrived and a refusal with no line.
const SEND_CONTEXT = showsOwnRefusals(Object.keys(REFUSALS));

/**
 * A Reload or Edit's dialog, open on the question `fromID`: the text it asks,
 * which an Edit changes, and its last send's refusal, with why where there is a
 * line for it. The entry holds it, so the edit and the reason outlive the
 * transcript, and a refusal that lands after the dialog closed opens it again.
 */
export type Rewind = {
  fromID: string;
  edit: boolean;
  text: string;
  refused: { refusal: Refusal | null } | null;
};

/** The permission mode the user picked for a chat not yet started, on the cluster it was picked for. */
type PermissionModePick = { clusterID: string; mode: PermissionMode };

/**
 * `thisTurn` changes the next send's turn: the entry's, so it survives the
 * composer unmounting, and cleared once a send is accepted. `permissionMode` is
 * the pick for a chat not yet started, which rides its first send and goes with it;
 * `sandboxDisabled` is its sandbox switch, null while it follows the cluster's default,
 * and `networkEnabled` its network switch, on only in the sandbox.
 * `focus` asks the chat's box for focus, from text joined onto its draft before
 * the box was drawn. `removedChips` are the dashboard's parts the chat's sends leave
 * out, and `attachments` what the user picked to send with the draft, each kept with
 * the draft so they outlive the composer.
 * `dropped` is how many items the last pick into the draft held that the host
 * could not attach. `pickFromSeed` is whether a chat not yet started's pick is
 * the seed a draft pinned, which lasts as long as the draft, rather than the
 * user's, which lasts. `refusedAskAgain` is what a refused Ask again
 * sent, null when the draft was refused: the composer's line must not send the
 * draft in its place, and it keeps the question, which the transcript can lose.
 */
type Entry = {
  draft: string;
  send: Send;
  pick: ModelPick | null;
  pickFromSeed: boolean;
  permissionMode: PermissionModePick | null;
  sandboxDisabled: boolean | null;
  networkEnabled: boolean;
  refusal: Refusal | null;
  refusedAskAgain: AskedAgain | null;
  rewind: Rewind | null;
  thisTurn: ThisTurn;
  focus: boolean;
  removedChips: RemovedChips;
  attachments: Attachment[];
  dropped: number;
};

const EMPTY: Entry = {
  draft: '',
  send: IDLE,
  pick: null,
  pickFromSeed: false,
  permissionMode: null,
  sandboxDisabled: null,
  networkEnabled: false,
  refusal: null,
  refusedAskAgain: null,
  rewind: null,
  thisTurn: null,
  focus: false,
  removedChips: NONE_REMOVED,
  attachments: NO_ATTACHMENTS,
  dropped: 0,
};

type Entries = Record<string, Entry>;

// The chips a draft left out, joined onto the chips another left out.
const joinRemoved = (to: RemovedChips, from: RemovedChips): RemovedChips => ({
  views: [...new Set([...to.views, ...from.views])],
  objects: [...new Set([...to.objects, ...from.objects])],
});

// The attachments of `list` whose path `drop` does not name.
const withoutPaths = (list: Attachment[], drop: Attachment[]): Attachment[] =>
  list.filter((a) => !drop.some((b) => b.path === a.path));

const joined = (draft: string, text: string) => (draft && text ? `${draft}\n\n${text}` : draft || text);

/** Joins `text` onto the draft waiting under `key`, with `focus` asking for its box. */
function joinDraft(entries: Entries, key: string, text: string, focus = false): Entries {
  if (!text) return entries;
  const entry = entries[key] ?? EMPTY;
  return {
    ...entries,
    [key]: { ...entry, draft: joined(entry.draft, text), focus: entry.focus || focus },
  };
}

/**
 * The draft once an accepted send's text leaves it. The composer holds the draft
 * read-only while a send is in flight, so only `moveDraft` changes it, by a join:
 * the text sent, then the separator, then what was moved, which stays. A draft
 * that is neither was changed some other way and is kept whole.
 */
function unsent(draft: string, content: string): string {
  if (draft === content) return '';
  return draft.startsWith(`${content}\n\n`) ? draft.slice(content.length + 2) : draft;
}

/**
 * The entry with `draft` in its box. A draft runs on the model drawn beside it,
 * so its first text pins the seed; once it is empty a pinned seed goes, and the
 * entry follows the seed again. A pick the user made stays.
 */
function withDraft(entry: Entry, draft: string, seed: ModelPick | undefined): Entry {
  if (!draft && entry.pickFromSeed) return { ...entry, draft, pick: null, pickFromSeed: false };
  if (draft && entry.pick === null && seed) return { ...entry, draft, pick: seed, pickFromSeed: true };
  return { ...entry, draft };
}

/** What an entry has typed: its draft, then an Edit's text, in its dialog or else in flight or held. */
function typedOf(entry: Entry): string {
  const { send, rewind } = entry;
  if (rewind) return joined(entry.draft, rewind.edit ? rewind.text : '');
  const out = (send.status === 'sending' || send.status === 'held') && send.edit;
  return joined(entry.draft, out ? send.content : '');
}

type ChatOutboxContextValue = {
  entries: Entries;
  setEntries: (next: (current: Entries) => Entries) => void;
};

const ChatOutboxContext = createContext<ChatOutboxContextValue | null>(null);

/** An Ask again: the failed answer it asks of, and the question it sends. */
export type AskedAgain = { failedID: string; question: string };

/**
 * What the Ask again drawn now would send, or null for none drawn: the transcript
 * provides it around its footer, the composer, whose line for a refused Ask again
 * names the button only while it would send the same.
 */
export const AskAgainOfferedContext = createContext<AskedAgain | null>(null);

/**
 * A chat's key is its id. The chat that has not started gets one per mode and
 * cluster: the two modes start different chats, and a draft about one cluster
 * waits there, never in the box of another.
 */
export const outboxKey = (mode: AppMode, chatID: string | null, clusterID?: string) =>
  chatID ?? `new:${mode}:${clusterID ?? ''}`;

export function ChatOutboxProvider({ children }: { children: ReactNode }) {
  const [entries, setEntries] = useState<Entries>({});
  const value = useMemo(() => ({ entries, setEntries }), [entries]);
  return <ChatOutboxContext.Provider value={value}>{children}</ChatOutboxContext.Provider>;
}

/**
 * Joins text onto the draft of the chat not yet started on a cluster, from outside
 * its composer, leaving its send alone, and asks for its box, so the user carries on
 * typing there. The text only waits in the box: nothing sends it but the user's press.
 */
export function useAppendChatDraft() {
  const ctx = useContext(ChatOutboxContext);
  if (!ctx) throw new Error('useAppendChatDraft must be used within a ChatOutboxProvider');
  const { setEntries } = ctx;
  return useCallback(
    (mode: AppMode, clusterID: string, text: string) =>
      setEntries((current) => joinDraft(current, outboxKey(mode, null, clusterID), text, true)),
    [setEntries],
  );
}

/** The chat a send created, with the cluster it was filed under. */
export type Created = { chatID: string; clusterID: string };

/**
 * How a send ended for its caller: accepted, with the chat it created if it made
 * one; refused, or never sent, with nothing committed; or held behind Retry.
 */
export type Outcome = { status: 'accepted'; created: Created | null } | { status: 'refused' } | { status: 'held' };

const createdOf = (outcome: Outcome) => (outcome.status === 'accepted' ? outcome.created : null);

/**
 * One chat's outbox. `submit` and `retry` resolve to the chat the send created, or
 * null; everything else they decide lands in the entry, which outlives the caller.
 * `clusterID` is what a send is filed under, and where the chat that has not
 * started keeps its entry; without it `submit` sends nothing. `seed` is what a
 * chat not yet started runs on until its draft pins it or the user picks.
 */
export function useChatOutbox(mode: AppMode, chatID: string | null, clusterID?: string, seed?: ModelPick) {
  const ctx = useContext(ChatOutboxContext);
  if (!ctx) throw new Error('useChatOutbox must be used within a ChatOutboxProvider');
  const { entries, setEntries } = ctx;
  const [, chatSend] = useMutation(ChatSendMutation);
  const [, chatResend] = useMutation(ChatResendMutation);

  const key = outboxKey(mode, chatID, clusterID);
  const entry = entries[key] ?? EMPTY;

  const patch = (next: Partial<Entry>) =>
    setEntries((current) => ({ ...current, [key]: { ...(current[key] ?? EMPTY), ...next } }));

  // Settles a send's outcome into its entry. A chat deleted elsewhere has had its
  // entry dropped by `moveDraft`, and what it had in flight goes with it.
  const land = (next: (current: Entry) => Partial<Entry>) =>
    setEntries((current) => {
      const settling = current[key];
      return settling ? { ...current, [key]: { ...settling, ...next(settling) } } : current;
    });

  // `own` is whether the draft is what is being sent: askAgain and resend send a
  // question off a row instead, and clearing the draft or its toggle then would
  // take what the user set up for a follow-up. `fromID` is the question a resend
  // asks the chat again from, which only an open chat has, `edit` whether
  // the user typed its text, and `failedID` the failed answer Ask again asks of.
  const run = async (
    requestID: string,
    content: string,
    cluster: string,
    pick: ModelPick,
    switches: Switches,
    thisTurn: ThisTurn,
    { snapshot, dashboard, attachments, create }: Carried,
    own = true,
    fromID: string | null = null,
    edit = false,
    failedID: string | null = null,
  ): Promise<Outcome> => {
    // This render's entry is from before the press: a retry is the held send's.
    const retrying = entry.send.status === 'held' && entry.send.requestID === requestID;
    const held: Send = {
      status: 'held',
      requestID,
      content,
      clusterID: cluster,
      pick,
      switches,
      thisTurn,
      snapshot,
      dashboard,
      attachments,
      create,
      own,
      fromID,
      edit,
      failedID,
    };
    // A dialog sending again has nothing to say until this send lands.
    setEntries((current) => {
      const sending = current[key] ?? EMPTY;
      const { rewind } = sending;
      return {
        ...current,
        [key]: {
          ...sending,
          send: { status: 'sending', requestID, content, dashboard, attachments, edit },
          dropped: own ? 0 : sending.dropped,
          refusal: null,
          refusedAskAgain: null,
          rewind: rewind && { ...rewind, refused: null },
        },
      };
    });
    const turn = {
      sandboxDisabled: switches.sandboxDisabled,
      providerID: pick.model.providerID,
      modelID: pick.model.id,
      effort: pick.effort,
      requestID,
      content,
      attachments: attachments.length > 0 ? attachments : null,
    };
    const { error, message } =
      chatID && fromID
        ? await chatResend({ chatID, fromID, ...turn }, SEND_CONTEXT).then((r) => ({
            error: r.error,
            message: r.data?.chatResend,
          }))
        : await chatSend(
            {
              chatID,
              mode: chatModeOf(mode),
              clusterID: cluster,
              networkThisTurn: thisTurn === 'network',
              sandboxDisabledThisTurn: thisTurn === 'outside',
              // A chat the send creates starts with the network its switch showed;
              // an open chat's send runs under the chat's own.
              networkEnabled: create?.networkEnabled ?? false,
              snapshot,
              permissionMode: create?.permissionMode ?? null,
              dashboard: dashboard?.input ?? null,
              ...turn,
            },
            SEND_CONTEXT,
          ).then((r) => ({ error: r.error, message: r.data?.chatSend }));

    const first = error?.graphQLErrors[0];
    const code = first?.extensions?.code;
    // Committed-but-lost looks exactly like never-arrived. Keeping the id lets
    // Retry ask again under it, and Local-Server answers a repeat by its key. A
    // retry refused as a conflict can be racing its own first attempt, which may
    // yet commit: it stays held, and the next Retry finds that attempt's answer.
    // A held resend closes its dialog: Retry is the composer's now.
    if (error?.networkError || (retrying && code === 'KUBETAIL_CONFLICT')) {
      land(() => ({ send: held, ...(fromID ? { rewind: null } : {}) }));
      return { status: 'held' };
    }
    if (!message) {
      // Refused, so nothing committed: the draft stays and the next submit mints a
      // fresh id. A resend's dialog draws why: still open, with what the user has
      // typed since; else open again with what it sent.
      const refusal = refusalOf(first, pick);
      land((current) =>
        fromID
          ? {
              send: IDLE,
              rewind:
                current.rewind?.fromID === fromID
                  ? { ...current.rewind, refused: { refusal } }
                  : { fromID, edit, text: content, refused: { refusal } },
            }
          : { send: IDLE, refusal, refusedAskAgain: failedID === null ? null : { failedID, question: content } },
      );
      return { status: 'refused' };
    }
    // Only the text and the attachments sent leave the draft: what was moved or
    // picked onto it meanwhile stays. A new chat's mode and switches are the created
    // chat's now, so the next starts at its cluster's, with no network.
    const sent = (current: Entry): Entry =>
      own
        ? {
            ...withDraft(current, unsent(current.draft, content), seed),
            thisTurn: null,
            permissionMode: null,
            sandboxDisabled: null,
            networkEnabled: false,
            attachments: withoutPaths(current.attachments, attachments),
          }
        : current;
    if (chatID) {
      // Send stays closed until the row reaches the watch; before that the last
      // message on screen is still the one from before this send.
      land((current) => ({
        ...sent(current),
        send: { status: 'awaiting', id: message.id, commitRevision: message.commitRevision },
        ...(fromID ? { rewind: null } : {}),
      }));
      return { status: 'accepted', created: null };
    }
    // A created chat's row arrives with the snapshot its route opens, and the
    // unstarted entry watches no messages that could settle an `awaiting`. The chips
    // the draft left out stay out of the created chat's next send.
    setEntries((current) => {
      const settling = current[key];
      if (!settling) return current;
      const created = current[message.chatID] ?? EMPTY;
      return {
        ...current,
        [key]: { ...sent(settling), send: IDLE, removedChips: NONE_REMOVED },
        [message.chatID]: { ...created, removedChips: joinRemoved(created.removedChips, settling.removedChips) },
      };
    });
    // The cluster rides back with the id: the window may be on another by now.
    return { status: 'accepted', created: { chatID: message.chatID, clusterID: cluster } };
  };

  // A held send's toggle is the one Retry resends, so it is the one shown. The
  // draft's own goes on underneath it, for after a Discard.
  const thisTurn = entry.send.status === 'held' ? entry.send.thisTurn : entry.thisTurn;
  const setThisTurn = (toggle: 'network' | 'outside', on: boolean) => {
    if (on) patch({ thisTurn: toggle });
    else if (entry.thisTurn === toggle) patch({ thisTurn: null });
  };

  // Text joined from outside had no seed to pin, so the box pins it once drawn.
  const unpinned = entry.draft !== '' && entry.pick === null && seed !== undefined;
  useEffect(() => {
    if (!unpinned) return;
    setEntries((current) => {
      /* v8 ignore next -- the entry holds the draft that made it unpinned, and nothing removes it between render and effect */
      const waiting = current[key] ?? EMPTY;
      return { ...current, [key]: withDraft(waiting, waiting.draft, seed) };
    });
  }, [unpinned, key, seed, setEntries]);

  // One function for every transcript row, so a streaming answer's frame redraws
  // its row alone.
  const openRewind = useCallback(
    (fromID: string, edit: boolean, text: string) =>
      setEntries((current) => ({
        ...current,
        [key]: { ...(current[key] ?? EMPTY), rewind: { fromID, edit, text, refused: null } },
      })),
    [key, setEntries],
  );

  // A new chat's pick is the entry's own once a draft pinned the seed or the user
  // picked; until then it is the catalog's first model.
  const pick = entry.pick ?? seed ?? null;

  return {
    draft: entry.draft,
    send: entry.send,
    refusal: entry.refusal,
    refusedAskAgain: entry.refusedAskAgain,
    rewind: entry.rewind,
    pick,
    networkThisTurn: thisTurn === 'network',
    sandboxDisabledThisTurn: thisTurn === 'outside',
    setDraft: (draft: string) =>
      setEntries((current) => ({ ...current, [key]: withDraft(current[key] ?? EMPTY, draft, seed) })),
    /** Whether text joined from outside waits for the box to take focus. */
    focusRequested: entry.focus,
    /** The box took focus. */
    clearFocusRequest: () => patch({ focus: false }),
    setPick: (next: ModelPick) => patch({ pick: next, pickFromSeed: false }),
    removedChips: entry.removedChips,
    setRemovedChips: (removedChips: RemovedChips) => patch({ removedChips }),
    attachments: entry.attachments,
    dropped: entry.dropped,
    /**
     * Adds what the user picked in the OS picker, each path once as the kind
     * last picked, and how many the host could not attach. Bound to this render's
     * entry, so a picker that answers after the composer moved on fills the draft
     * it was opened for.
     */
    attach: (picked: Attachment[], dropped = 0) =>
      setEntries((current) => {
        const waiting = current[key] ?? EMPTY;
        if (picked.length === 0 && dropped === waiting.dropped) return current;
        const byPath = new Map([...waiting.attachments, ...picked].map((a) => [a.path, a]));
        const attachments = [...byPath.values()];
        return { ...current, [key]: { ...waiting, attachments, dropped } };
      }),
    /**
     * Takes the attachment at `path` out of the draft's send, and the refusal
     * that named it, which asked for just that.
     */
    detach: (path: string) =>
      setEntries((current) => {
        const waiting = current[key];
        if (!waiting?.attachments.some((a) => a.path === path)) return current;
        const named = waiting.refusal?.kind === 'attachment-refused' && waiting.refusal.path === path;
        return {
          ...current,
          [key]: {
            ...waiting,
            attachments: waiting.attachments.filter((a) => a.path !== path),
            ...(named ? { refusal: null } : {}),
          },
        };
      }),
    /**
     * The permission mode the user picked for a chat not yet started, while the
     * window is on the cluster it was picked for; else null, and the chat starts
     * at its cluster's mode.
     */
    permissionMode:
      entry.permissionMode !== null && entry.permissionMode.clusterID === clusterID ? entry.permissionMode.mode : null,
    /** Picks the permission mode a chat not yet started is created with, on the window's cluster. */
    setPermissionMode: (picked: PermissionMode) => {
      if (clusterID) patch({ permissionMode: { clusterID, mode: picked } });
    },
    /** A chat not yet started's sandbox switch, null while it follows the cluster's default. */
    sandboxDisabled: entry.sandboxDisabled,
    /**
     * Sets where a chat not yet started is created: in the sandbox or outside it.
     * Leaving takes its network, so coming back starts with none.
     */
    setSandboxDisabled: (disabled: boolean) =>
      patch(disabled ? { sandboxDisabled: true, networkEnabled: false } : { sandboxDisabled: false }),
    /** A chat not yet started's network switch. */
    networkEnabled: entry.networkEnabled,
    /**
     * Sets a chat not yet started's network. On pins it in the sandbox, so a
     * default moved outside meanwhile cannot leave a network on that the chat
     * would never be created with.
     */
    setNetworkEnabled: (on: boolean) =>
      patch(on ? { networkEnabled: true, sandboxDisabled: false } : { networkEnabled: false }),
    // Turning one on takes the other's place; turning one off leaves the other.
    setNetworkThisTurn: (on: boolean) => setThisTurn('network', on),
    setSandboxDisabledThisTurn: (on: boolean) => setThisTurn('outside', on),
    /**
     * Sends the draft on `picked`, the model the composer draws, under `switches`, the
     * chat's switches as the composer shows them, with the turn's toggle,
     * `snapshot`, what the chat's log window shows, `dashboard`, what the dashboard
     * shows, the draft's attachments, and `create`, the mode and network a chat it
     * creates starts with, null for an open chat. With no model it sends nothing and
     * lands `no-model`.
     */
    submit: (
      picked: ModelPick | null,
      switches: Switches,
      snapshot: LogsViewSnapshotInput | null = null,
      dashboard: DashboardSend | null = null,
      create: CreateSettings | null = null,
    ) => {
      if (!clusterID) return Promise.resolve(null);
      if (!picked) {
        patch({ refusal: { kind: 'no-model' }, refusedAskAgain: null });
        return Promise.resolve(null);
      }
      return run(crypto.randomUUID(), entry.draft, clusterID, picked, switches, entry.thisTurn, {
        snapshot,
        dashboard,
        attachments: entry.attachments,
        create,
      }).then(createdOf);
    },
    retry: () =>
      entry.send.status === 'held'
        ? run(
            entry.send.requestID,
            entry.send.content,
            entry.send.clusterID,
            entry.send.pick,
            entry.send.switches,
            entry.send.thisTurn,
            entry.send,
            entry.send.own,
            entry.send.fromID,
            entry.send.edit,
            entry.send.failedID,
          ).then(createdOf)
        : Promise.resolve(null),
    /**
     * Asks the question of the failed answer `failedID` again: a fresh send under a
     * new id, carrying what the failed row ran on. It is the user asking twice, which is theirs to
     * do — Local-Server never retries a turn — and it rides the entry's one send, so
     * a press while anything is in flight sends nothing. It never sends the toggle:
     * it is the draft's, and the user gave it for the message they are typing.
     * Nor a snapshot, a dashboard context or attachments: the screen now does not
     * describe an earlier question, and the draft's attachments are for the draft.
     */
    askAgain: (content: string, ran: ModelPick, switches: Switches, failedID: string) =>
      clusterID && entry.send.status === 'idle'
        ? run(
            crypto.randomUUID(),
            content,
            clusterID,
            ran,
            switches,
            null,
            NOTHING_CARRIED,
            false,
            null,
            false,
            failedID,
          ).then(createdOf)
        : Promise.resolve(null),
    /** Opens the Reload or Edit dialog on the question `fromID`, whose text is `text`. */
    openRewind,
    /** An Edit's text, as the user types it. */
    setRewindText: (text: string) =>
      setEntries((current) => {
        const { rewind } = current[key] ?? EMPTY;
        return rewind ? { ...current, [key]: { ...current[key], rewind: { ...rewind, text } } } : current;
      }),
    closeRewind: () => patch({ rewind: null }),
    /**
     * Asks the chat again from the open dialog's question: Local-Server deletes it
     * and everything after it, and files the dialog's text in its place, as an
     * Edit typed it or as the question was. Like Ask again, it is a fresh send
     * under a new id that carries the pick it names, rides the entry's one send,
     * and sends no toggle, snapshot or dashboard context. A Reload sends
     * `attachments`, its question's; an Edit attaches none. Accepted or held, it
     * closes the dialog; refused, the dialog holds the text and why.
     */
    resend: async (ran: ModelPick, switches: Switches, attachments: Attachment[] = NO_ATTACHMENTS) => {
      const { rewind } = entry;
      if (!clusterID || !rewind || entry.send.status !== 'idle') return;
      const content = rewind.edit ? rewind.text.trim() : rewind.text;
      await run(
        crypto.randomUUID(),
        content,
        clusterID,
        ran,
        switches,
        null,
        { ...NOTHING_CARRIED, attachments: rewind.edit ? NO_ATTACHMENTS : attachments },
        false,
        rewind.fromID,
        rewind.edit,
      );
    },
    /**
     * Closes an accepted send once the watch's `messages` hold the answer it is
     * awaiting, or once `revision`, that of the complete read they hold, is at or
     * past the answer's commit: absent from them, another window has deleted it.
     * Whoever watches the messages is the only one who can see either. Until then the
     * last message on screen is the one from before the send, and the entry's one
     * send is what everything else waits on.
     */
    settle: (messages: readonly { id: string }[], revision: number | null) => {
      const { send } = entry;
      if (send.status !== 'awaiting') return;
      const answered = messages.some((m) => m.id === send.id);
      const readPastCommit = revision !== null && revision >= send.commitRevision;
      if (answered || readPastCommit) patch({ send: IDLE });
    },
    discard: () => patch({ send: IDLE }),
    /**
     * Hands this chat's draft and a held Edit's text, with the dashboard chips they
     * left out, to another, or to the one not yet started on `clusterID`, joined onto
     * whatever is waiting there, and drops the entry with whatever it has in flight.
     */
    moveDraft: (toChatID: string | null) =>
      setEntries((current) => {
        const from = current[key];
        if (from === undefined) return current;
        // Copied and deleted: the React compiler skips a hook that destructures a computed key.
        const rest = { ...current };
        delete rest[key];
        const to = outboxKey(mode, toChatID, clusterID);
        const text = typedOf(from);
        // The chips go with the text they were left out of; with none, a draft waiting
        // there keeps the chips its user left on it.
        if (!text) return rest;
        const target = rest[to] ?? EMPTY;
        const chips = { ...target, removedChips: joinRemoved(target.removedChips, from.removedChips) };
        return joinDraft({ ...rest, [to]: chips }, to, text);
      }),
  };
}
