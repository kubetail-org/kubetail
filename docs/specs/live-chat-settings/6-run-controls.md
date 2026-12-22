# Step 6: Serve a chat's runs and let each be set or cancelled

## Goal

Local-Server serves a chat's runs, each with its status and the settings it works under, and takes a change to one run's mode or sandbox and a cancel of one run. It is the backend the run controls need. It builds on step 5. The model it builds is in the [README](README.md).

After step 5 an active run can be stopped but not seen whole or changed: nothing lists a chat's runs, the setters of a run's record are not on the wire, and what stops a run depends on what started it.

## Design

### A run's status, and an active run

**A run's `status` is its row's**: `Queued`, `Running` and `WaitingApproval` while it works, then `Succeeded`, `Failed` or `Cancelled`, when it is finished and `finishedAt` is set.

**A run is active** while it is not finished, or while a background task it started still runs: a running command works under its run's record after the run's answer is written. Step 5's setters check the same.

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
  "Null until the run starts. A subagent's run starts as it is created, so one cancelled before it asked its model has a start too."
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
- **`Deleted` means the run's row is gone**: a resend deleted it, its chat was deleted, or its start was rolled back, as a subagent's is when its parent is cancelled before it starts.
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

Each takes an active run and writes its record through step 5's setter.

**It returns the whole run as its own transaction left it.** Step 5's setters return `RunSettings`; here they read the `ChatRun` in the transaction that writes it, with the statement the watch reads. The response is the state at that commit: a later set, the run's end or its delete reaches the consumer through the watch.

**A set reaches that run alone**: its next action or command, a running foreground command's next request, and a subagent it starts afterwards. A subagent already started has its own run and its own set.

Step 5's setters refuse what is asked wrongly. This step gives each refusal its error:

| Asked | Answer |
| --- | --- |
| A monitor's run, or an unknown id | `KUBETAIL_RECORD_NOT_FOUND` |
| A run that is not active | `KUBETAIL_CONFLICT`, as `chatResend` answers a turn in flight: the request is sound and the run's state refuses it |
| A mode `chatPermissionModeSet` refuses (`Auto`), an empty patch, `enabled: false` with no sandbox, `network: true` where it is unavailable | `KUBETAIL_VALIDATION_ERROR` |

- **A set may loosen or tighten.** It is the user's own change to one run, made where they can see it.
- **A set that moves the run to the other side of the sandbox withdraws its waiting commands**, and the model's refusal says where the run's commands run now. A patch that leaves the run on its side, `enabled` at its present value included, withdraws none.
- **The run's model is told of a change to its sandbox**: its `## Sandbox` section goes again before its next model call when what it says has changed. A set of the mode, and a patch that changes nothing, send none.

### The cancel

- `chatRunCancel(runID: ChatRunID!): Boolean!`

It stops one run by its id, whatever started it: a message's or a notice's run as `chatCancel` stops its chat's turn, and a subagent's as `backgroundTaskStop` stops its Agent call.

**A cancel and the run's own end claim its outcome under one lock, and the first decides it.** A run fixes its outcome before it writes it, and may retry that write, so its row can say `Running` after it has ended. A cancel that claims first ends the run `Cancelled`, whatever its loop returns after. One that comes after the run's claim changes nothing.

- **It returns true when it claimed the outcome**, and the watch delivers the run `Cancelled` once that is written. It returns false, changing nothing, when the run's outcome was fixed first, its row written or not: a cancel sent late is no error, as `chatCancel`'s is none.
- **True promises the claim, not the write.** A chat's run retries its last write until it lands or Local-Server stops; a subagent's tries once more, without its call rows, and gives up. A run whose end was never written keeps its last status until the next start marks it `Failed`, and a cancel of it meanwhile answers false.
- **A subagent's run follows the same rule**, from the commit of its row.
- **A monitor's run and an unknown id are refused** `KUBETAIL_RECORD_NOT_FOUND`, as a set of one is.
- **It stops the run, not what the run left running.** A command or a watch the run started in the background is a task, stopped by `backgroundTaskStop` with the `ToolCall` whose `background` is running. A finished run that is still active for such a task answers false.

### A cancel before a subagent starts

A subagent's task is registered, then its run, its task's row and its call's link commit, and then its loop launches. A parent cancelled before the launch rolls the start back: the three are deleted, and no run is left.

**The start decides once, just before it launches the loop, under the lock the cancel claims under:**

| What the start finds | What it does | What a cancel of the subagent answers |
| --- | --- | --- |
| The subagent's cancel, whether or not its parent is cancelled too | Never launches the loop. It keeps the run, the task and the link, and ends the run `Cancelled` and its task stopped by the user. The Agent call answers the task's id, as for any start | True |
| Its parent cancelled, and no cancel of the subagent | Claims the rollback, then deletes the rows. The watch delivers a `Deleted` for a run it had served | False once the rollback is claimed, `KUBETAIL_RECORD_NOT_FOUND` once the rows are gone |
| Neither | Launches the loop | As for any running subagent |

- **The subagent's cancel wins over its parent's until the rollback is claimed**, whichever was asked first: a cancel that answered true leaves its record.
- **`backgroundTaskStop` of the Agent call makes the same claim** in this window. The stops of shutdown and of a chat's delete do not: they cancel the parent, and the start is rolled back.
- **A rollback whose delete fails leaves the run `Running`** until the next start marks it `Failed`, as today.

Otherwise `chatCancel` and `backgroundTaskStop` stay as they are.

## Not in scope

- **The run controls' UI**: listing runs, and the buttons that stop or set one. That follows this sequence ([Discussion #2722](https://github.com/orgs/kubetail-org/discussions/2722)).
- **One stop for everything a chat has active.**
- **Setting a run's model.**
- **A run's background tasks as items of their own.** A call's task state stays on `ToolCall.background`.

## Tasks

1. **Planned.** Local-Server: `active` on each run, the chat service's `WatchRunCollection`, the setters' return of the whole run, and the claim a cancel, a run's end and a subagent's start share.
2. **Planned.** Local-Server: `ChatRunID`, `ChatRun`, `ChatRunStatus`, `chatRunCollectionWatch`, the two sets and `chatRunCancel`; `make generate-desktop`.

## Acceptance cases

Each is a test named for its property, in Local-Server.

**The read**

- **The snapshot is every run of the chat, then one `Bookmark`**: its chat runs and each subagent's, finished ones included. A chat with no run, and an id naming no chat, send the `Bookmark` alone.
- **`status` is the run's row's**, and `finishedAt` is set with `Succeeded`, `Failed` and `Cancelled` alone.
- **`active` says what still works.** It is true for a run that is not finished and for a finished run whose background command still runs, and false once the run has finished and its last task has ended.
- **A later change reaches the watch.** A new run is an `Added`; after a change of status, a last task's end and a set on a run, a `Modified` carries the run whole, as it then is. No case counts the frames or waits for a status in between.
- **A `Deleted` is a row that is gone**, carrying the run's last-known state: a resend's deleted runs, every run of a deleted chat, and a subagent's run whose start was rolled back after the watch served it. A run that finishes sends none.
- **A subagent's item names its parent and its Agent call.**
- **Another chat's runs and a monitor's are never served.**
- **A failed read ends the watch with an error**, before its `Bookmark` and after it.
- **The watch ends with its context.**
- **The item is whole**: no resolver under it can fail (`TestCollectionWatchItemsStayWhole`), and a frame whose item went null ends the stream (`TestACollectionWatchEndsOnAFrameWhoseItemWentNull`).

**The sets**

- **Each mutation writes through step 5's setter**: a set over the wire reaches the run's next action or command, and no other run or the chat.
- **A set returns the run its transaction committed**, whole. A second set, or the run's delete, between that commit and the response changes nothing in it.
- **A monitor's run and an unknown id are refused** `KUBETAIL_RECORD_NOT_FOUND`, **and a run that is not active** `KUBETAIL_CONFLICT`.
- **`Auto`, the machine's limits and an empty patch are refused** `KUBETAIL_VALIDATION_ERROR`.
- **A set that changes the run's side withdraws its waiting commands**, and their refusal says where the run's commands run.
- **A set that keeps the run's side withdraws none**: `enabled` at its present value, and a patch of `network` alone. The waiting command can still be approved.

**The cancel**

- **A cancel stops the run it names.** A chat's run in flight and a subagent's each answer true and end `Cancelled`, and the watch delivers each so.
- **A cancel that claims first wins.** The run's loop returns an answer after the cancel's claim: the run ends `Cancelled`, a chat's run and a subagent's.
- **A cancel after the outcome is fixed answers false.** The run has fixed `Succeeded` and its write has yet to land: the cancel changes nothing, and the watch delivers `Succeeded`. A chat's run and a subagent's.
- **A cancel reaches that run alone.** Another subagent of the same parent keeps working.
- **A cancel of a finished run answers false and changes nothing**, one still active for a background command included, and the command keeps running.
- **A cancel reaches a subagent that has yet to start.** Its rows are committed and its loop not launched: the cancel answers true, the subagent's model is never asked, and the run ends `Cancelled` with its task and its call's link kept. A `backgroundTaskStop` of its call does the same.
- **A subagent's cancel wins over its parent's before the rollback is claimed**, in both orders: the subagent's then the parent's, and the parent's then the subagent's. Each answers true, the loop never runs and the run is kept `Cancelled`.
- **A cancel after the rollback is claimed answers false**, and the run is deleted. One sent once the rows are gone is refused `KUBETAIL_RECORD_NOT_FOUND`.
- **A parent's cancel alone still rolls the start back**, leaving no run, task or link (`TestAFailedStartTakesBackTheRunAndTheLink`).
- **A cancelled subagent whose last write fails stays `Running`**, a second cancel answers false, and the next start marks it `Failed`.
- **A monitor's run and an unknown id are refused** `KUBETAIL_RECORD_NOT_FOUND`.

## When it lands

- **The ADR and the security record step 5 wrote** gain the read, the two sets and the cancel: who may change or stop a run, what a set reaches, and the tests that pin each case.
- **The guides**: `local-server/internal/agent/CLAUDE.md` (the watch, the sets' errors, the cancel).
- **The schema's docs** for `ChatRun`, `ChatRunStatus`, the watch and the mutations.
