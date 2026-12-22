# Step 6: Serve a chat's runs and let each be set or cancelled

## Goal

Local-Server serves a chat's runs, each with its status and the settings it works under, and takes a change to one run's mode or sandbox and a cancel of one run. It is the backend the run controls need. It builds on step 5. The model it builds is in the [README](README.md).

After step 5 an active run can be stopped but not seen whole or changed: nothing lists a chat's runs, the setters of a run's record are not on the wire, and what stops a run depends on what started it.

## Design

### A run's status, and an active run

**A run's `status` is its row's**: `Queued`, `Running` and `WaitingApproval` while it works, then `Succeeded`, `Failed` or `Cancelled`, when it is finished and `finishedAt` is set.

**A run is active** while it is not finished, or while a background task it started still runs: a running command works under its run's record after the run's answer is written.

### The read

**The chat's runs are a collection**: family Collection, kind items, read by a collection watch, a subscription. The consumer holds the runs by id and which of them exist.

| Surface | The read |
| --- | --- |
| Go | The chat service's `WatchRunCollection(ctx, chatID)`, a `*Stream[ChatRunCollectionWatchFrame]` |
| GraphQL | `chatRunCollectionWatch(chatID: ChatID!): ChatRunCollectionWatchFrame!` |
| The webview | `ChatRunCollectionWatch`, folded by `collectionWatchReducer`. Its hook comes with the run controls |

```graphql
scalar ChatRunID

"A run of a chat, with the settings it works under."
type ChatRun {
  id: ChatRunID!
  chatID: ChatID!
  "The run that started this one; null for a run a message or a notice started."
  parentRunID: ChatRunID
  "The Agent call that started a subagent's run; null for every other."
  parentToolCallID: ToolCallID
  status: ChatRunStatus!
  "Whether the run is not finished, or a background task it started still runs. Only an active run takes a set."
  active: Boolean!
  model: ChatModel!
  permissionMode: PermissionMode!
  sandbox: SandboxSettings!
  createdAt: Time!
  "Null until the run starts."
  startedAt: Time
  "Null until the run finishes."
  finishedAt: Time
}

"Where a run is. `Succeeded`, `Failed` and `Cancelled` are finished."
enum ChatRunStatus {
  Queued
  Running
  "Stopped on a request the user has not decided."
  WaitingApproval
  Succeeded
  Failed
  "Stopped by `chatRunCancel`, `chatCancel`, `backgroundTaskStop` or shutdown."
  Cancelled
}

"One frame on the `chatRunCollectionWatch` stream: a change and the run it affected, or the `Bookmark` closing the snapshot."
type ChatRunCollectionWatchFrame {
  type: CollectionWatchFrameType!
  "The run's `id`, set on every frame but the `Bookmark`. The client keys on it."
  id: ChatRunID
  "The affected run. On `Deleted`, its last-known state; remove by `id`. Always set on `Added` and `Modified`; null on `Bookmark`."
  run: ChatRun
}
```

The field's description opens "A collection watch of one chat's runs, keyed by `run.id`".

- **The watch never filters.** It serves every run of the chat, finished ones included, and the consumer picks the active ones by `active`. A run is `Added` when it is inserted and `Modified` after its status changes, its last background task ends or its record is set.
- **A frame carries the run as it is when read, and a status in between may never be sent**, as the collection watch's contract allows: a run that goes `Queued`, `Running`, `Succeeded` at once may arrive as `Succeeded` alone. The consumer is promised the latest state, not each one.
- **`Deleted` means the run's row is gone**: a resend deleted it, or its chat was deleted.
- **The snapshot is one `Added` per run, then one `Bookmark`**, sent after one bounded read. A chat with no run, and an id naming no chat, send the `Bookmark` alone.
- **The item is whole.** Every field is read with the run in one statement, and none has a resolver that can fail (`TestCollectionWatchItemsStayWhole`). A run that cannot be built ends the stream with an error.
- **A frame's scope is its item's `chatID`.** A consumer rejects a run of a chat it no longer subscribes to.
- **A read that fails ends the watch with its error**, which the subscriber treats as a drop.
- A monitor's run belongs to no chat and is never among them.

The watch wakes on a key of the chat's own, as its grants' does (`grantsKey`). The transcript's key pings on every streamed chunk, and the chat list's for every chat.

There is no query beside it: a watch delivers its whole state first, and nothing reads the runs once and leaves.

### The sets

- `chatRunPermissionModeSet(runID: ChatRunID!, mode: PermissionMode!): ChatRun!`
- `chatRunSandboxSet(runID: ChatRunID!, patch: SandboxSettingsPatch!): ChatRun!`

Each takes an active run, writes its record through step 5's setter and returns the run as `chatRunCollectionWatch` then delivers it. It reaches that run alone: its next action or command, a running foreground command's next request, and a subagent it starts afterwards. A subagent already started has its own run and its own set.

| Asked | Answer |
| --- | --- |
| A monitor's run, or an unknown id | `KUBETAIL_RECORD_NOT_FOUND` |
| A run that is not active | `KUBETAIL_CONFLICT`, as `chatResend` answers a turn in flight: the request is sound and the run's state refuses it |
| A mode `chatPermissionModeSet` refuses (`Auto`), an empty patch, `enabled: false` with no sandbox, `network: true` where it is unavailable | `KUBETAIL_VALIDATION_ERROR` |

- **A set may loosen or tighten.** It is the user's own change to one run, made where they can see it.
- **A set of `enabled` withdraws that run's waiting commands**, and the model's refusal says where the run's commands run now.
- **The run's model is told**: its `## Sandbox` section goes again before its next model call.
- A set that lands as the run ends is written or refused. Once written, every later command is authorized under the record it answered.

### The cancel

- `chatRunCancel(runID: ChatRunID!): Boolean!`

It stops one run by its id, whatever started it: a message's or a notice's run as `chatCancel` stops its chat's turn, and a subagent's as `backgroundTaskStop` stops its Agent call.

**A cancel and the run's own end claim its outcome under one lock, and the first decides it.** A run fixes its outcome before it writes it, and may retry that write, so its row can say `Running` after it has ended. A cancel that claims first ends the run `Cancelled`, whatever its loop returns after. One that comes after the run's claim changes nothing.

- **It returns true when it claimed the outcome**, and the watch then delivers the run `Cancelled`. It returns false, changing nothing, when the run's outcome was fixed first, its row written or not: a cancel sent late is no error, as `chatCancel`'s is none.
- **A subagent's run follows the same rule.**
- **A monitor's run and an unknown id are refused** `KUBETAIL_RECORD_NOT_FOUND`, as a set of one is.
- **It stops the run, not what the run left running.** A command or a watch the run started in the background is a task, stopped by `backgroundTaskStop` with the `ToolCall` whose `background` is running. A finished run that is still active for such a task answers false.

`chatCancel` and `backgroundTaskStop` stay as they are.

## Not in scope

- **The run controls' UI**: listing runs, and the buttons that stop or set one. That follows this sequence ([Discussion #2722](https://github.com/orgs/kubetail-org/discussions/2722)).
- **One stop for everything a chat has active.**
- **Setting a run's model.**
- **A run's background tasks as items of their own.** A call's task state stays on `ToolCall.background`.

## Tasks

1. **Planned.** Local-Server: what `active` reads, the chat service's `WatchRunCollection`, and the claim a cancel and a run's end share.
2. **Planned.** Local-Server: `ChatRunID`, `ChatRun`, `ChatRunStatus`, `chatRunCollectionWatch`, the two sets and `chatRunCancel`; `make generate-desktop`.

## Acceptance cases

Each is a test named for its property, in Local-Server.

**The read**

- **The snapshot is every run of the chat, then one `Bookmark`**: its chat runs and each subagent's, finished ones included. A chat with no run, and an id naming no chat, send the `Bookmark` alone.
- **`status` is the run's row's**, and `finishedAt` is set with `Succeeded`, `Failed` and `Cancelled` alone.
- **`active` says what still works.** It is true for a run that is not finished and for a finished run whose background command still runs, and false once the run has finished and its last task has ended.
- **A later change reaches the watch.** A new run is an `Added`; after a change of status, a last task's end and a set on a run, a `Modified` carries the run whole, as it then is. No case counts the frames or waits for a status in between.
- **A `Deleted` is a row that is gone**, carrying the run's last-known state: a resend's deleted runs, and every run of a deleted chat. A run that finishes sends none.
- **A subagent's item names its parent and its Agent call.**
- **Another chat's runs and a monitor's are never served.**
- **A failed read ends the watch with an error**, before its `Bookmark` and after it.
- **The watch ends with its context.**
- **The item is whole**: no resolver under it can fail (`TestCollectionWatchItemsStayWhole`), and a frame whose item went null ends the stream (`TestACollectionWatchEndsOnAFrameWhoseItemWentNull`).

**The sets**

- **Each mutation writes through step 5's setter**: a set over the wire reaches the run's next action or command, and no other run or the chat.
- **A monitor's run and an unknown id are refused** `KUBETAIL_RECORD_NOT_FOUND`, **and a run that is not active** `KUBETAIL_CONFLICT`. Each writes nothing.
- **`Auto`, the machine's limits and an empty patch are refused** `KUBETAIL_VALIDATION_ERROR`.
- **A set of the switch withdraws that run's waiting commands**, and its refusal says where the run's commands run.
- **A finished run whose background command still runs takes a set**, and the command's changes stay refused.
- **A set racing the run's end is written or refused.** Once written, no command is authorized under the earlier record.

**The cancel**

- **A cancel stops the run it names.** A chat's run in flight and a subagent's each answer true and end `Cancelled`, and the watch delivers each so.
- **A cancel that claims first wins.** The run's loop returns an answer after the cancel's claim: the run ends `Cancelled`, a chat's run and a subagent's.
- **A cancel after the outcome is fixed answers false.** The run has fixed `Succeeded` and its write has yet to land: the cancel changes nothing, and the watch delivers `Succeeded`. A chat's run and a subagent's.
- **A cancel reaches that run alone.** Another subagent of the same parent keeps working.
- **A cancel of a finished run answers false and changes nothing**, one still active for a background command included, and the command keeps running.
- **A cancel reaches a subagent that has yet to start.** Its run's row is committed and its task not yet registered: the cancel answers true, the subagent's loop never runs, and the run ends `Cancelled`. A stop asked before the task starts is held for it, as `stopPending` holds one today.
- **A monitor's run and an unknown id are refused** `KUBETAIL_RECORD_NOT_FOUND`.

## When it lands

- **The ADR and the security record step 5 wrote** gain the read, the two sets and the cancel: who may change or stop a run, what a set reaches, and the tests that pin each case.
- **The guides**: `local-server/internal/agent/CLAUDE.md` (the watch, what `active` is, the sets' refusals, the cancel).
- **The schema's docs** for `ChatRun`, `ChatRunStatus`, the watch and the mutations.
