# Step 5: Serve a chat's runs and let each be set

## Goal

Local-Server serves the runs a chat has in progress, each with the settings it works under, and takes a change to one run's mode or sandbox. It is the backend the run controls need. It builds on step 4. The model it builds is in the [README](README.md).

After step 4 a run in progress can be stopped but not seen whole or changed: nothing lists a chat's runs, and the setters of a run's record are not on the wire.

## Design

### A run in progress

**A chat's run is in progress** while it has not settled, or while a background task it started still runs: a running command works under its run's record after the run's answer is written.

A monitor's run belongs to no chat and is never among them.

### The read

```graphql
scalar RunID

"A run a chat has in progress, with the settings it works under."
type ChatRun {
  id: RunID!
  chatID: ChatID!
  "The run that started this one; null for a run a message or a notice started."
  parentRunID: RunID
  "The Agent call that started a subagent's run, which `backgroundTaskStop` takes; null for every other."
  agentCallID: ToolCallID
  "Whether the run itself has ended and only its background tasks run on."
  settled: Boolean!
  model: ChatModel!
  permissionMode: PermissionMode!
  sandbox: ChatSandbox!
  createdAt: Time!
}
```

`chatRunCollectionWatch(chatID: ChatID!): ChatRunCollectionWatchFrame!` is a collection watch (a subscription) of items: the chat's runs in progress, by id. A run joins when it is inserted, changes when it settles or its record is set, and leaves when nothing of it is in progress. Its frames are the chat list's: `Added`, `Modified`, `Deleted` and the `Bookmark` closing the snapshot. A chat that is gone has none.

The watch wakes on a key of the chat's own, as its grants' does (`grantsKey`). The transcript's key pings on every streamed chunk, and the chat list's for every chat.

No surface reads it yet. The webview's hook comes with the run controls.

### The sets

- `chatRunPermissionModeSet(runID: RunID!, mode: PermissionMode!): ChatRun!`
- `chatRunSandboxSet(runID: RunID!, patch: ChatSandboxPatch!): ChatRun!`

Each writes one run's record through step 4's setter and answers the run. It reaches that run alone: its next action or command, a running foreground command's next request, and a subagent it starts afterwards. A subagent already started has its own run and its own set.

| Asked | Answer |
| --- | --- |
| A run that is not in progress, a monitor's, or an unknown id | `KUBETAIL_RECORD_NOT_FOUND` |
| A mode `chatPermissionModeSet` refuses (`Auto`), an empty patch, `enabled: false` with no sandbox, `network: true` where it is unavailable | `KUBETAIL_VALIDATION_ERROR` |

- **A set may loosen or tighten.** It is the user's own change to one run, made where they can see it.
- **A set of `enabled` withdraws that run's waiting commands**, and the model's refusal says where the run's commands run now.
- **The run's model is told**: its `## Sandbox` section goes again before its next model call.
- A set that lands as the run ends is written or refused. Once written, every later command is authorized under the record it answered.

### Stopping

The stops exist: `chatCancel` stops a chat's run in flight, and `backgroundTaskStop` stops a subagent by its `agentCallID`, a command or a watch by the tool call that started it. `ChatRun` carries the first two's ids; a command's or a watch's is the `ToolCall` whose `background` is running. This step adds none.

## Not in scope

- **The run controls' UI**: listing runs, and the buttons that stop or set one. That follows this sequence ([Discussion #2722](https://github.com/orgs/kubetail-org/discussions/2722)).
- **One stop for everything a chat has in progress.**
- **Setting a run's model.**
- **A run's background tasks as items of their own.** A call's task state stays on `ToolCall.background`.

## Tasks

1. **Planned.** Local-Server: what "in progress" reads, and the chat service's watch of a chat's runs.
2. **Planned.** Local-Server: `RunID`, `ChatRun`, `chatRunCollectionWatch` and the two mutations; `make generate-desktop`.

## Acceptance cases

Each is a test named for its property, in Local-Server.

**The read**

- **A chat's runs in progress are served**: its chat run, each subagent's, and a settled run whose background command still runs, marked `settled`.
- **A run leaves when nothing of it is in progress**: at its settle with no task, or at its last task's end.
- **A set on a run is a `Modified` frame carrying the new record.**
- **A subagent's item names its parent and its Agent call.**
- **Another chat's runs and a monitor's are never served.**
- **The snapshot ends with a `Bookmark`**, an empty one included, and a chat that is gone serves none.
- **The item is whole**: no resolver under it can fail (`TestCollectionWatchItemsStayWhole`).

**The sets**

- **Each mutation writes through step 4's setter**: a set over the wire reaches the run's next action or command, and no other run or the chat.
- **A run not in progress, a monitor's and an unknown id are refused** `KUBETAIL_RECORD_NOT_FOUND`, and write nothing.
- **`Auto`, the machine's limits and an empty patch are refused** `KUBETAIL_VALIDATION_ERROR`.
- **A set of the switch withdraws that run's waiting commands**, and its refusal says where the run's commands run.
- **A settled run whose background command still runs takes a set**, and the command's changes stay refused.
- **A set racing the run's end is written or refused.** Once written, no command is authorized under the earlier record.

## When it lands

- **The ADR and the security record step 4 wrote** gain the read and the two sets: who may change a run, what a set reaches, and the tests that pin each case.
- **The guides**: `local-server/internal/agent/CLAUDE.md` (the watch, what "in progress" is, the sets' refusals).
- **The schema's docs** for `ChatRun`, the watch and the mutations.
