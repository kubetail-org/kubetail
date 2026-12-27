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

// A chat's runs and the work still running under them: the turn, its subagents and the
// background tasks they started. Each run works under the sandbox and mode it holds, which
// its own mutations set, apart from the chat's: no send waits on them, so they are not chat
// switches.
import { useMemo, useState } from 'react';
import { useMutation } from 'urql';
import type { CombinedError } from 'urql';

import { graphql } from '@/gql';
import type { ChatRunCollectionWatchSubscription, PermissionMode } from '@/gql/graphql';
import { waitingRequestsOf } from '@/lib/chats';
import type { ChatMessage, ChatToolCall, WaitingRequest } from '@/lib/chats';
import { collectionWatchReducer } from '@/lib/graphql/collection-watch';
import { failedWriteOf } from '@/lib/graphql/refusal';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import { useMutationShowingOwnError } from '@/lib/graphql/use-mutation-showing-own-error';
import type { SandboxSettingsPatch } from '@/lib/sandbox-settings';

const ChatRunCollectionWatchDocument = graphql(`
  subscription ChatRunCollectionWatch($chatID: ChatID!) {
    chatRunCollectionWatch(chatID: $chatID) {
      type
      id
      run {
        id
        parentRunID
        parentToolCallID
        status
        active
        permissionMode
        revision
        sandbox {
          enabled
          capabilities {
            fullNetwork
            aws
            github
            gcp
            azure
          }
        }
        createdAt
      }
    }
  }
`);

const ChatRunSandboxSetMutation = graphql(`
  mutation ChatRunSandboxSet($runID: ChatRunID!, $patch: SandboxSettingsPatch!) {
    chatRunSandboxSet(runID: $runID, patch: $patch) {
      id
      revision
      sandbox {
        enabled
        capabilities {
          fullNetwork
          aws
          github
          gcp
          azure
        }
      }
    }
  }
`);

const ChatRunPermissionModeSetMutation = graphql(`
  mutation ChatRunPermissionModeSet($runID: ChatRunID!, $mode: PermissionMode!) {
    chatRunPermissionModeSet(runID: $runID, mode: $mode) {
      id
      revision
      permissionMode
    }
  }
`);

const ChatRunCancelMutation = graphql(`
  mutation ChatRunCancel($runID: ChatRunID!) {
    chatRunCancel(runID: $runID)
  }
`);

const BackgroundTaskStopMutation = graphql(`
  mutation BackgroundTaskStop($id: ToolCallID!) {
    backgroundTaskStop(id: $id)
  }
`);

export type ChatRun = NonNullable<ChatRunCollectionWatchSubscription['chatRunCollectionWatch']['run']>;

const reduceChatRuns = collectionWatchReducer(
  ({ chatRunCollectionWatch: { type, id, run } }: ChatRunCollectionWatchSubscription) => ({ type, id, item: run }),
);

/**
 * A chat's runs, oldest first. `unshared`, as the chat's other watches are: the panel can
 * mount into a stream already running. A reconnect keeps the last whole list until its
 * replay is whole.
 */
export function useChatRuns(chatID: string): { runs: ChatRun[]; phase: SubscriptionPhase } {
  const { data, phase } = useFoldedSubscription(
    { query: ChatRunCollectionWatchDocument, variables: { chatID } },
    reduceChatRuns,
    { unshared: true },
  );
  const items = data?.items;
  // `createdAt` is stored in millis, so two runs can share one; the id breaks the tie only
  // to keep the order stable.
  const runs = useMemo(
    () =>
      [...(items?.values() ?? [])].toSorted(
        (a, b) => Date.parse(a.createdAt) - Date.parse(b.createdAt) || a.id.localeCompare(b.id),
      ),
    [items],
  );
  return { runs, phase };
}

type Card = {
  key: string;
  /** The work's title and second line in the model's or the cluster's words; null where the card draws its kind's own. */
  title: string | null;
  line: string | null;
  /** Whether the card waits on the user, and the first request it waits on, if the transcript holds it yet. */
  waiting: boolean;
  waitingRequest: WaitingRequest | null;
};

/**
 * One piece of a chat's running work, as its card in the context panel draws it. `run` is
 * the run the card's controls set: null for a command whose run is not known yet. Stop
 * stops a turn's or an agent's run, and the background task `toolCallID` started.
 */
export type RunningWork = Card &
  (
    | { kind: 'turn'; run: ChatRun }
    | { kind: 'agent'; run: ChatRun }
    | { kind: 'command'; toolCallID: string; run: ChatRun | null }
    | { kind: 'watch'; toolCallID: string }
  );

const UNFINISHED = new Set<ChatRun['status']>(['Queued', 'Running', 'WaitingApproval']);

const isRunningTask = (call: ChatToolCall) => call.background?.status === 'Running';

/**
 * Where a background command runs: the sandbox its call started in, which it keeps for its
 * whole life whatever its run is set to after.
 */
function confinementOf(call: ChatToolCall): string {
  if (!call.sandbox) return 'Runs outside the sandbox';
  if (call.sandbox.fullNetwork) return 'Runs in the sandbox, with full network access';
  return 'Runs in the sandbox';
}

function commandCard(call: ChatToolCall, run: ChatRun | null): RunningWork {
  const [first] = waitingRequestsOf([call]);
  return {
    key: `task:${call.id}`,
    kind: 'command',
    title: call.action?.description || call.action?.command?.text || null,
    line: confinementOf(call),
    toolCallID: call.id,
    run,
    waiting: first !== undefined,
    waitingRequest: first ?? null,
  };
}

function watchCard(call: ChatToolCall): RunningWork {
  return {
    key: `task:${call.id}`,
    kind: 'watch',
    title: call.action?.description || null,
    line: null,
    toolCallID: call.id,
    waiting: false,
    waitingRequest: null,
  };
}

/**
 * A run's card: the chat's turn, or a subagent's. The turn's line is its running call; a
 * background task's call has a card of its own, so it is neither the line nor where the
 * chip points.
 */
function runCard(run: ChatRun, calls: ChatToolCall[], agentCall: ChatToolCall | undefined): RunningWork {
  const own = calls.filter((c) => !isRunningTask(c));
  const doing = own.findLast((c) => c.status === 'Running')?.action;
  const waiting = run.status === 'WaitingApproval';
  const card = {
    key: `run:${run.id}`,
    run,
    waiting,
    waitingRequest: waiting ? (waitingRequestsOf(own)[0] ?? null) : null,
  };
  return run.parentToolCallID == null
    ? { ...card, kind: 'turn', title: null, line: doing?.command?.text || doing?.description || null }
    : { ...card, kind: 'agent', title: agentCall?.action?.description || null, line: null };
}

/**
 * The cards of a chat's running work, newest last: the transcript's order, each run's card
 * at its first call, a subagent's at its `Agent` call, a task's at the call that started
 * it, and a run with no call yet after them all. A monitor's run is not in the run watch,
 * so it has no card.
 */
export function runningWorkOf(runs: ChatRun[], messages: ChatMessage[]): RunningWork[] {
  const calls = messages.flatMap((m) => m.toolCalls);
  const callByID = new Map(calls.map((c) => [c.id, c]));
  const callsByRun = new Map<string, ChatToolCall[]>();
  for (const call of calls) callsByRun.set(call.runID, [...(callsByRun.get(call.runID) ?? []), call]);
  const runByID = new Map(runs.map((r) => [r.id, r]));
  // A turn or a subagent: a run with a parent and no `Agent` call has no card.
  const unfinished = runs.filter(
    (r) => UNFINISHED.has(r.status) && (r.parentRunID == null || r.parentToolCallID != null),
  );
  const unfinishedByID = new Map(unfinished.map((r) => [r.id, r]));
  const agentByCall = new Map(
    unfinished.flatMap((r) => (r.parentToolCallID ? [[r.parentToolCallID, r] as const] : [])),
  );
  const placed = new Set<ChatRun>();
  const out: RunningWork[] = [];
  const place = (run: ChatRun | undefined) => {
    if (!run || placed.has(run)) return;
    placed.add(run);
    const agentCall = run.parentToolCallID == null ? undefined : callByID.get(run.parentToolCallID);
    out.push(runCard(run, callsByRun.get(run.id) ?? [], agentCall));
  };
  for (const call of calls) {
    place(unfinishedByID.get(call.runID));
    place(agentByCall.get(call.id));
    if (!isRunningTask(call)) continue;
    if (call.actionKind === 'LogsWatch') out.push(watchCard(call));
    else if (call.action?.command) out.push(commandCard(call, runByID.get(call.runID) ?? null));
  }
  for (const run of unfinished) place(run);
  return out;
}

// --- Writes ---

/** Codes after which the card leaves, so the control says nothing: the run stopped being active, or is gone. */
const RUN_LEAVES = new Set(['KUBETAIL_CONFLICT', 'KUBETAIL_RECORD_NOT_FOUND']);

/** What a card says of a set whose answer was lost. */
const UNCONFIRMED =
  'Local-Server could not be reached, so this change may or may not apply. The card shows what it last reported.';

/** Why a set failed, for the card to draw; null where the watch is about to take the card away. */
function setFailure(error: CombinedError): string | null {
  const code = error.graphQLErrors[0]?.extensions?.code;
  if (typeof code === 'string' && RUN_LEAVES.has(code)) return null;
  return failedWriteOf(error) ?? null;
}

export type RunSetting<P> = {
  /** Whether a set is in flight, or committed and the watch does not show it yet. */
  setting: boolean;
  /** Why the last set failed, until the next. */
  error: string | null;
  set: (value: P) => void;
};

type Field = 'sandbox' | 'mode';

/**
 * The last set of one field of one run. While it holds, `pending` is the run's revision the
 * mutation committed, null until it answers. `error` is why it failed.
 */
type Write = { runID: string; field: Field; pending: { committed: number | null } | null; error: string | null };

/**
 * Whether a committed set is over: the watch shows the run at or past the revision it
 * committed, so with that set or a later one, or no longer has the run.
 */
function delivered(write: Write, run: ChatRun | undefined): boolean {
  const committed = write.pending?.committed;
  if (committed == null) return false;
  return !run || run.revision >= committed;
}

export type RunSettings = {
  sandboxOf: (run: ChatRun) => RunSetting<SandboxSettingsPatch>;
  modeOf: (run: ChatRun) => RunSetting<PermissionMode>;
};

/**
 * The sandbox and mode sets of a chat's runs, held once for every card: the turn's card and
 * each of its commands' set one run, so a set out on one holds the control on all of them.
 * A set holds from its press until the watch shows the run at the revision it committed.
 */
export function useChatRunSettings(runs: ChatRun[]): RunSettings {
  const [, setSandbox] = useMutationShowingOwnError(ChatRunSandboxSetMutation);
  const [, setMode] = useMutationShowingOwnError(ChatRunPermissionModeSetMutation);
  const [writes, setWrites] = useState<Write[]>([]);
  const runByID = new Map(runs.map((r) => [r.id, r]));
  if (writes.some((w) => delivered(w, runByID.get(w.runID)))) {
    setWrites(writes.map((w) => (delivered(w, runByID.get(w.runID)) ? { ...w, pending: null } : w)));
  }

  const put = (write: Write) =>
    setWrites((prev) => [...prev.filter((w) => w.runID !== write.runID || w.field !== write.field), write]);

  const set = async (
    run: ChatRun,
    field: Field,
    mutate: () => Promise<{ revision: number | null; error?: CombinedError }>,
  ) => {
    const write = (pending: Write['pending'], error: string | null) => put({ runID: run.id, field, pending, error });
    write({ committed: null }, null);
    const { revision, error } = await mutate();
    if (revision !== null) return write({ committed: revision }, null);
    // A lost answer may have committed, and nothing read now can say: the watch shows the
    // run as it is, and a later set writes only the fields it names.
    if (error?.networkError) return write(null, UNCONFIRMED);
    return write(null, error ? setFailure(error) : null);
  };

  const settingOf = <P,>(run: ChatRun, field: Field, setValue: (value: P) => void): RunSetting<P> => {
    const write = writes.find((w) => w.runID === run.id && w.field === field);
    return { setting: write?.pending != null, error: write?.error ?? null, set: setValue };
  };

  return {
    sandboxOf: (run) =>
      settingOf(
        run,
        'sandbox',
        (patch: SandboxSettingsPatch) =>
          void set(run, 'sandbox', async () => {
            const result = await setSandbox({ runID: run.id, patch });
            return { revision: result.data?.chatRunSandboxSet?.revision ?? null, error: result.error };
          }),
      ),
    modeOf: (run) =>
      settingOf(
        run,
        'mode',
        (mode: PermissionMode) =>
          void set(run, 'mode', async () => {
            const result = await setMode({ runID: run.id, mode });
            return { revision: result.data?.chatRunPermissionModeSet?.revision ?? null, error: result.error };
          }),
      ),
  };
}

export type Stopping = {
  /** Whether Stop was pressed and no error handed it back. */
  stopping: boolean;
  stop: () => void;
};

/**
 * The user's stop of a run or of a background task. Only an error hands the button back:
 * a false answer means the work ended on its own first, and the watch brings its end.
 */
function useStop(mutate: () => Promise<{ error?: CombinedError }>): Stopping {
  const [stopping, setStopping] = useState(false);
  const stop = async () => {
    setStopping(true);
    if ((await mutate()).error) setStopping(false);
  };
  return { stopping, stop: () => void stop() };
}

/** Stops one run, as the chat's Cancel stops its turn. The tasks it started keep running. */
export function useChatRunCancel(runID: string): Stopping {
  const [, cancel] = useMutation(ChatRunCancelMutation);
  return useStop(() => cancel({ runID }));
}

/** Stops the background task the call `toolCallID` started. */
export function useBackgroundTaskStop(toolCallID: string): Stopping {
  const [, stop] = useMutation(BackgroundTaskStopMutation);
  return useStop(() => stop({ id: toolCallID }));
}
