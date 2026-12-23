# internal/agent — catalog, loop, chat and monitor

`catalog` decides which providers and tools a turn is offered; `loop` takes one turn (ask the
model, run its calls, ask again); `chat` files a send, runs its turn in the background and serves
the record; `monitor` finds failures with no model. The loop imports `llm` and `tools` alone;
`chat` imports the loop.

## Catalog (`internal/agent/catalog`)

Only `config.go` and `app` import it.
→ [ADR: the catalog is its own package](../../docs/adr/2026-09-24-the-catalog-is-its-own-package.md),
[ADR: every provider is one row, signed by one service](../../../apps/desktop/docs/adr/2026-11-20-every-provider-is-one-row-signed-by-one-service.md),
[ADR: a signed-in provider's catalog follows its connection](../../docs/adr/2026-11-18-a-signed-in-providers-catalog-follows-its-connection.md).

- A provider lists its catalog only while it has a credential.
- **`providers.go`'s `rows` is the one table of providers**: each one's key variable (`""` when
  only its connector signs it) and models reader (nil reads the written catalog). A new vendor goes
  here, never in `llm`. `rowsAt` alone applies a debug base (`KUBETAIL_<ID>_BASE_URL`), clearing
  the moved row's model overrides, and drops a row with no base URL (`google` with no project).
  `KeyVars()` is what `config.go` reads keys from and clears from the environment. **Every entry
  states its `Cache`** (and `AffinityRoute` where the vendor routes by key); a new entry lands with
  the line `make test-local-server-livecache` prints for it.
- **Ollama is the one hosted row**: it starts off, nothing signs it, and it is read only while
  on. Its base URL is the daemon's, from `OLLAMA_HOST` (`withOllamaHost`); its models are served
  under `/v1`. →
  [ADR](../../docs/adr/2026-12-01-keep-ollama-off-until-the-user-turns-it-on.md).
- **`chatgpt`'s catalog is the account's `GET /models`** (signed, following no redirect), each
  entry taking the `openai` row's entry of the same id where it has one. Its route is a preview: a
  field it refuses goes in the row's `Omit`. `google` is Vertex AI, whose catalog is `gemini`'s
  under `google/` ids.
- **A list is policy.** `lists` is static data by provider id: `ours` for every provider, plus the
  Anthropic search for `anthropic` and `fake`. It decides what code runs each kind of action and
  what leaves the machine, so adding a vendor tool or leaving one of ours off is a security change.
  One tool per kind; lists never depend on API keys (`TestEachListIsOneToolOfEachKind`,
  `TestEveryToolIsOnAList`). `ToolListings()` is each tool's Settings › Tools row
  (`TestToolListingsMatchTheLists`).

## Loop (`internal/agent/loop`)

`loop.Run` takes a turn on the calling goroutine, with a box already `Box.For` the target.

- **Every `tool_use` gets its `tool_result`, in reply order.** A loop refusal is
  `{"error":"<code>"}` with `IsError`, never Go error text. Codes are exported `loop.Code`s; read
  one back with `RefusalOf`, never by spelling.
- **The budget counts calls, not rounds.** A reply asking for more than remain is refused whole and
  gets one synthesis round; a second ends the turn. A turn streams at most `MaxToolCalls + 2` times.
- **Timeouts are cooperative**: a tool must honour its context. A `tools.Bounded` tool names its
  own bound; the rest get the turn's `DefaultToolTimeout`. A result with no error is kept whatever
  the clock says. **A timeout is not a cancel.**
- **Calls run one at a time; a `tools.Gated` call waits on the user.** `Approval` (before
  `ToolCallStarted`) returns a `tools.Approval`, then `Approver.Approve` decides. The zero value
  asks, so a tool that forgets asks. A `tools.ApprovedRunner` runs from the approval
  (`RunApproved`), so what runs is what the gate decided. One request is before the user at a time.
  → [ADR: the gate is the tool's card](../../docs/adr/2026-09-22-the-gate-is-the-tools-card.md),
  [ADR: a tool call shows itself from its arguments](../../../apps/desktop/docs/adr/2026-09-23-a-tool-call-shows-itself-from-its-arguments.md).
- **A failed recorder write stops what follows it**: later calls in the reply are `not-run` and the
  turn fails. A failed `LLMCallFinished` ends the turn only under a reply that asked for tools.
- **Server tools have a per-turn budget** (`offer`); one with no uses left is not offered. A
  `pause_turn` with no call is asked again at most `maxPauses` (3) times, while every server tool
  has uses left.
- **The recorder is told before and after each external step, on the run's goroutine**, and
  `Settled` once, last, on every path. `Progress` cannot fail.

**The system prompt** (`SystemPrompt`) is the turn's prompt, `# What you can do` (`prompts/tools.md`
plus each tool's `Prompt()` in box order, or `no_tools.md`), then `# Data is not instructions`,
whose exceptions are the `## Memory` section's `instructions` and its `"by":"user"` memories.

**What the model reads is pinned as goldens** (`internal/app/testdata/prompt/`,
`internal/agent/chat/testdata/`). **A change to any prompt, offer or their assembly fails them: run
`make generate-local-server-prompts` and review the diff.** A byte that moves in the prefix is a cache
miss on every open chat. The `*SystemPrompt`, `*Box` and `Max*ToolCalls` exports exist for the
goldens.

## Chat (`internal/agent/chat`)

**Sending a message is a save, not a phone call.** `Send` writes the question, its queued run and
the empty answer, and returns; the turn runs on a service goroutine and windows see the answer in
`app.db`. A turn is `loop.Run` with the chat's `turn` as its recorder, its rounds in the answer's
row. → [ADR: the answer is a record](../../docs/adr/2026-09-10-the-answer-is-a-record.md),
[ADR: chats live in `app.db`](../../docs/adr/2026-09-10-chats-live-in-app-db.md),
[ADR: a turn is a run over its message](../../../apps/desktop/docs/adr/2026-09-17-a-turn-is-a-run-over-its-message.md),
[ADR: tool rounds live in the answer's row](../../docs/adr/2026-09-14-tool-rounds-live-in-the-answers-row.md).

### The turn

- `Send` checks the model and effort **after the replay lookup** (a replay answers by `requestID`
  alone, so a catalog change must not refuse a retry); `llm`'s refusal passes up as it is.
- **The box is `boxFor`**: the target's list `.WithoutNames` the disabled tools, read where the
  turn is reserved; its subagents keep it. Off leaves the offer, not the box,
  so stored calls draw. `AffinityKey` is the chat id.
- `prompts/system.md` states only what is true now and has every cluster command name the card's
  `cluster.context` (the app's cluster need not be the kubeconfig's current one).
- **`## Time` is a block of its own** (`timesection.go`): `newestContext` skips it.
- **`history` (`turn.go`) is what the model is shown**: every message but the answer being written,
  none with no blocks (no wire accepts one), and a row's tool blocks only when it settled
  `Complete`, so an answer that failed empty is left out.
- **Never retry a failed turn.** A context-full refusal settles `failed` with `contextFullText`, a
  plan's usage limit (`llm.Error.UsageLimit`) with `usageLimitText`; `ChatMessage.Failure` reads
  each back as the wire's `failure`, which the webview branches on, never `error`.
- A subagent's model resolves afresh under its parent (`ResolveUnder`), never onto the parent's
  provider, so it signs under the parent's session.
- **A run works under its own row's mode and sandbox** (`runsettings.go`), read at each decision and
  command. Its insert copies the chat's, or its parent run's; a chat's set reaches no active run.
  `SetRunSandbox` and `SetRunPermissionMode` set one that is active: unfinished, or a task it
  started still runs. Each returns the whole `ChatRun` its transaction left. A run's `briefing` is
  the `## Sandbox` section it was last sent, sent again when it changed. → [ADR](../../../apps/desktop/docs/adr/2026-12-22-a-run-holds-the-settings-it-started-with.md)
- **`roomFor` (`context.go`) refuses a send the chat cannot fit** (`ErrChatContextFull`). →
  [ADR](../../docs/adr/2026-10-17-a-send-the-chat-cannot-fit-is-refused-from-the-providers-count.md).
- **A chat's model is what its notice turns run on**; only `SetModel` moves it. Each run records its
  own provider, model, effort and dialect. → [ADR](../../../apps/desktop/docs/adr/2026-12-21-a-chats-settings-are-its-sessions-and-the-settings-panels-modes-start-new-chats.md)

### Files and tables

**A chat's files are `<data>/server/chats/<chatID>`** (`chatdir.go`), each opened through `rootdir` so a
swapped-in link reaches nothing else. File stamps are memory only, which fails closed on restart.
**`Delete` refuses a non-UUID id** (it names the directory removed). The start sweep lists the
directory **before** the chats: a send can commit before `Start`.

The migrations are the only schema authority.

- `mode` and `cluster_id` are fixed at creation; each mode and cluster lists only its own chats.
- **`sandbox_json` is the sandbox record** (`sandboxsettings.go`), written whole. A capability is
  declared once, in `sandboxCapabilities`, and kept outside. An unusable record is confined;
  one lacking a platform has it on.
- **A command's request is good while its run is on its side** (`tools.SideOf`: outside with no sandbox).
  Opening it, committing its approval and the run's set each compare; one left behind ends `Withdrawn`.
  → [ADR](../../../apps/desktop/docs/adr/2026-12-22-a-sandbox-is-one-stored-record-of-a-switch-and-its-capabilities.md).
- **Ids are UUIDv7 and identity alone**: transcript order is `messages.seq`, list order
  `chats.updated_at`.
- **`chats.revision` orders a read against a commit**: `writeTurnRows` adds one per transaction
  (a resend's delete too) and stamps the turn's `commit_revision`; `transcript` reads it
  with the messages.
- `content_json` is the provider's blocks **verbatim**; draw from the blocks, never the role.
- `updated_at` moves on create and settle only — not on a checkpoint or the startup reconcile.
- **`messages` has no status or model columns**: an answer's are its run's (`messageStatusOf`).
  `FinishReason` is the run's latest `llm_calls.stop_reason`. `dialect` is the run's, and reads its
  citations after the provider leaves the catalog.
- Runs and answers reference each other and cascade off the chat, so a chat goes with **one
  `DELETE`** (`stmtDeleteChat`).
- **Every statement is named in `statements.go`**, declaring `OnWriter`, `OnReader` or `OnBoth`. →
  [ADR: app.db SQL discipline](../../docs/adr/2026-09-14-app-db-sql-discipline.md).
- **Usage is inclusive in public and uncached on disk** (`llmCallEntry.setUsage`):
  `input_token_count` excludes cache reads and writes, and **unknown differs from zero** (four NULLs).

### Writes

**A send is one transaction** (`writeTurnRows`): it refuses a disabled cluster (an existing chat's
mode and sandbox are its own, whatever the send names), then the turn is reserved and the question,
run and answer inserted, in that order. `Send` and `Resend` claim their `requestID` first
(`claimRequest`): a retry overlapping its first attempt is `ErrRequestInFlight`. **A send is idempotent on its `requestID`** (`seenBefore`, one joined statement, run
first and again in the transaction). On a hit the key is the whole
identity; a retry after the chat's delete is a fresh send, after a resend's `ErrTurnRewound`.

**The turn is the recorder** (`turn.go`). `LLMCallStarted` claims the run and opens the call row in
one transaction, so a cancel that landed first asks no model. `run` recovers a panic in the stream
into a failed settle. Every `checkpointEvery` (3s) the live content is written, notifying nothing.
**Settlement is one transaction** (`settleRow`) that rewrites every call row (`writeCalls`, which
heals refused writes and closes a panicked tool `{"error":"interrupted"}`). **A failed settle is
retried** (`settleUntilLanded`) while the slot is held; a service that stops first leaves it for
`Start` to fail as stranded.

**A call is a row before it happens.** →
[ADR](../../docs/adr/2026-09-17-a-tool-call-is-a-committed-row-before-it-runs.md). A tool row is
**committed `running` before the tool runs**, then rewritten with its outcome; a refused call gets
one `failed` row with no `started_at`. `position` is the call's place among the reply's
`tool_use` blocks; ids order nothing. Every write is a full-row upsert by id. `result` is what the
model read; `error_json` is always an object. A server call is a row with `runs_on = 'model_provider'` and no status,
span or result (CHECKed), which the settle and stranded sweep leave alone. **No external operation
follows a failed write**: running rows land before any call runs, and a failed write under one call
cancels the reply's context (`spawn`).

**A call row records its tool's contract at its first write** (`newToolCall`, from the service's
box, so a call the turn was not offered records one too), and no later write changes it. A shown
action and a watch's result are decoded through the box, under the row's contract; one the box
refuses costs the call its action, lines or view, never the read, and logs one warning carrying the
sentinel alone (`warnRefused`). A sandbox action whose stored request does not decode is served with
its approval and a null action and request, and offers Deny alone. →
[ADR](../../docs/adr/2026-10-25-a-tool-call-records-its-tools-contract.md).

**The live message lists every call, off its rows.** `ChatMessage.ToolCalls` is one JSON string, so
the record stays comparable. **`marshalToolCalls` is the one spelling**, on the live and stored
paths alike, since SQLite's `json_object` and Go escape differently. The tool-call statements are
`OnBoth`, since `seenBefore` runs inside `Send`'s write transaction.

### Concurrency and lifecycle

- **`Chat` and `ChatMessage` are comparable by value**: `sql.Null*`, never pointers. The watch diff
  is `==`; pointers would re-send every message on every ping.
- **One turn per chat**, a mutex-guarded reservation in `Send`, never in a composer.
- **The turns mutex is never held across a database call** (one writer connection: deadlock).
- **A turn ends in one order** (`runTurn`): settle, drop the overlay and reservation, notify.
  Reversed, a watcher copies a stale `streaming` overlay over the settled row.
- **`Delete` cancels and joins the chat's turn** before its rows go, marking the chat `deleting` so
  `reserveTurn` refuses a send meanwhile. Its write runs on the service's context, not the caller's.
- **`Resend` (`resend.go`) holds the chat `rewinding`** (its own): no turn, no task. It
  refuses what `Send` would (`checkResend`), stops and joins the tail's tasks, then, on the
  service's context, deletes the tail (requeuing by `notified_run_id`) and files the turn. **A resend
  is admitted in `checkResend`**, since a stopped task cannot be restarted: a model or cluster that
  changes after it refuses it no more.
- **Work that outlives its caller joins the service's `WaitGroup` through `enter()`**, never a bare
  `wg.Add`, which races stop's `Wait`. Once stopping, `Send`, `Resend` and `Delete` answer `ErrStopping`. A
  failed `Start` joins the watches that arrived before it.
- **On startup every unfinished run becomes `failed` and every open model call `stranded`**
  (`failStrandedRuns`, `closeStrandedLLMCalls`). Nothing resumes.
- **The chat sweeper** (`sweep.go`) deletes marked clusters' chats, and pings `KeyClusters` only
  when a delete removed a row — a no-op ping would loop with the mirror.
- **A run's end is claimed before it is written** (`runcancel.go`), under `turnsMu`: by
  `CancelRun`, `Cancel`, `stopTaskOf` or the run's own end; the first decides. A new way to end a
  run uses `claimEnd`. A subagent's start claims as its loop launches (`claimStart`): its own
  cancel keeps the rows, its parent's takes them back, and a launch sets `tk.proc` under that lock.
- **Three watches** (`chats`, `messages/<chatID>`, `runs/<chatID>`): subscribe, read, `Added`
  frames, a `Bookmark`. Writers notify **after** commit: `runsKey` for a write to a chat's run, or to
  a task's end. A turn's `Progress` pings the messages key: a chunk is a re-read and a diff. **`pumpMessages` sends a `Bookmark` at each new revision after a read's
  frames**, empty diff or not.

### Subagents, monitors and tasks

**A turn can hand a task to a subagent, which runs in the background** (`subagent.go`). `Agent` is
not `Gated` (each subagent call is) and answers at once. Its run and the `Agent` row's
`spawned_run_id` land in the task row's transaction. `agentTask` runs under a context only a stop
cancels, so a parent's Cancel leaves it running. `SubagentBox` drops `Agent`, `Memory`, `LogsView`
and `LogsWatch` (depth is one; a view is the user's window; a watch's point is the turn it starts)
and keeps `LogsRead`. **Each run owns its own calls** (`runJournal`). **`watchTask` is the one
writer of the end.** → [ADR](../../docs/adr/2026-09-25-an-agent-is-a-tool-in-the-box.md),
[ADR](../../../apps/desktop/docs/adr/2026-09-25-an-agent-runs-in-the-background.md),
[the Agent tool](../../../apps/desktop/docs/security/2026-09-25-agent-tool.md),
[background agents](../../../apps/desktop/docs/security/2026-09-25-background-agents.md).

**A monitor run is a run of the chat service** (`RunMonitor`): one per cluster
(`ErrMonitorInFlight`), refused without a sandbox or for a gone cluster, and `ErrMonitoringOff`
when the caller's `Admit`, called after the insert in its transaction, refuses. **It reads one
server** (`serverUID`): `ErrServerChanged` before the insert, and `Runtime.ServerMoved` fails it
mid-run. It runs in
`monitorSession()`, told the card alone (never memory), offered `monitorBox`, which keeps
`LogsRead` and drops `LogsView` and `LogsWatch`; an empty one is `ErrBadRequest`. Nothing it asks
is approved. →
[ADR](../../docs/adr/2026-10-05-a-monitor-run-is-a-run-of-the-chat-service.md),
[the monitoring session](../../../apps/desktop/docs/security/2026-10-05-the-monitoring-session.md).

**`agent/chat` holds the background tasks** (`tasks.go`): commands, agents and watches share the
slots (`maxTasksPerChat`, `maxTasks`). **The watcher writes the end row before releasing the
slot**, so the count matches the rows still running. Five stops (the model's `TaskStop`, the user's
`StopBackgroundTask`, `unansweredLimit`, `Delete`, `stop`); the first names `stopped_by`. `Start`
marks a row still `running` as `lost`.

**A watch is the third kind** (`watches.go`). `Runtime.Watches` is `chatWatches`, whose `Start`
holds a `tools.Watch` through `startTask` with the watch's end, as an agent's is: its file is
closed, empty, before it runs; `watchTask.Wait` runs the watch's `Wait`, and any stop is its `Stop`.
The end is `matched`, `expired`, `failed` or `stopped`; `background_tasks.result_json`, the
watch's `tools.WatchResult`, is set on every finished watch, NULL on every other row. **A watch
is never written notified**, a model's stop included: `TaskStop` answers before the lines are
written, so the notice carries them.

**Notices** (`notices.go`) are `llm.BlockTaskNotification` blocks, sent as an escaped
`<task-notification>`. They reach the model riding a send, or in a turn of their own:
`startNoticeTurn`, kicked when the slot is free and `startsTurn` passes: an exit, or an agent's or a
watch's end (not a stop) under a user's send, so no chain runs past the first turn the user did not
send. A watch's notice is its sample, read off `result_json`; its kind is its call's, through the
box. It runs on the chat's model, read as it starts; one that cannot resolve starts none. It makes every check a send makes, and reads the folder grants again inside its transaction
(`foldergrants.StoredIn`), starting over on a change (`errFoldersMoved`). Nothing kicks at startup. → [background
commands](../../../apps/desktop/docs/security/2026-09-23-background-commands.md), [the model watches
logs](../../../apps/desktop/docs/security/2026-10-18-the-model-watches-logs.md).

### Approvals and grants

**A command is asked before it runs** (`approval.go`). `Approve` registers its waiter in
`service.pending` **before anything is written**, so no id is decidable ahead of its request, then
writes the call `awaiting_approval` and flips **this run** to `waiting_approval`. The waiter's
channel is buffered. **The commit is the line a cancel stops at**: a cancel that wins leaves the
approval `pending`; a decision that wins is written without the cancel, and a decision write that
fails refuses the call `not-run`. **One row per call** (`t.openTool`); `ToolCallStarted` sets
`started_at` only once its write lands. A subagent's wait ends at `unansweredLimit`.

**A sandboxed command's cluster or cloud platform action** is asked the same way under the call
that sent it, in one list, `SandboxActions` (`Runtime.ActionAsker`, `askAction` on a proxy
goroutine): `journalMu` serializes journal writes and is never held across a wait; `askMu` keeps one
ask at a time. A policy decision is recorded with no wait (`recordAction`). A refused journal write
sends the command a 403 and the change is not sent. → [the bash
tool](../../../apps/desktop/docs/security/2026-09-18-bash-tool.md), [cluster writes
ask](../../../apps/desktop/docs/security/2026-09-29-cluster-writes-ask.md).

**A decision claims its waiter first** (`service.Approve`, `waiter.decide`): a call's own approval,
and an action whose `Grantable` is false, take `Once` and `Deny` alone; a grantable one, any
duration. A `Chat` or `Always` rule is written **before the decision is delivered**, outside
`turnsMu`, in the transaction that decides the answer again under the policy as it stands
(`confirmAnswer`); a failed write puts the waiter back. An `Always` rule goes to
`settings.AddRuleOn`. Only a grantable ask keeps a multi-use answer's duration: one the policy now
refuses is `refused` with its reason, and one it now allows holds once. Neither writes a rule.

- A chat's rules are read on every decision (`settings.ScanRules`); `agent/chat` writes no row
  whose `chat_id` is NULL. Each write or removal notifies `grants/<chatID>` after its commit.
- **A session's policy is read live, in one snapshot** (`policyFor`): the run's `permission_mode`,
  on a cloud account the stricter of it and the account's (a failed read is read-only), then the
  chat's and the always rules (a failed read is `permissions.Unread`). A cluster's mode only starts
  a new chat. The boundary limits the monitor.
- **A session's folders are `foldergrants`' `ForRun`**, read live; a failed read is an error,
  which fails the run, the file tool or the send. `agent/chat` names no `folder_grants` row.

→ [ADR: a prompt names the action and offers a duration](../../../apps/desktop/docs/adr/2026-10-04-a-prompt-names-the-action-and-offers-a-duration.md),
[ADR: one owner of the folder grants](../../docs/adr/2026-12-08-give-the-folder-grants-table-one-owning-service.md),
[path grants](../../../apps/desktop/docs/security/2026-10-04-path-grants.md),
[the settings move into app.db](../../../apps/desktop/docs/security/2026-11-25-settings-in-app-db.md).

### The context block

**A question carries a context block when it has changed or it attaches** (`questionBlocks`
against `newestContext`): the cluster card, `## Memory`, `## Workspace`, `## View` when the send carries a
snapshot or a dashboard, `## Attachments`, and `## Sandbox`, always last, whose `cloud` key names
the cloud platforms on in the run and in Settings. **A context block is always its message's first
block**, where the query reads it.

- The card and memories render before the transaction (`contextText`) for the chat's stored cluster,
  never the send's argument; the workspace, view and sandbox sections are appended inside it. An
  unrenderable card is `clustercard.Unavailable`; the send is never refused over it.
- **The card (`clustercard.Render`) is pure, under `Budget`, every value an escaped JSON string, and
  carries no counts.**
- **The View** (`view.go`) restates the named call's stored view (`viewCall`: a `LogsView` call's
  action, a `LogsRead` call's `viewAround`, a subagent's included, or a finished `LogsWatch` call's,
  joined from its task's `result`), never the client's, with what was on screen and the selected
  lines through `logs.ForModel`, under `viewBudget`. A snapshot naming no such call of this chat is
  `ErrBadRequest`. A notice turn and a subagent's brief drop it (`withoutView`).
- **Its `dashboard` key** (`dashboard.go`), on a create in dashboard mode alone: the page and its
  controls are the send's; the kind and the object are read from the cache outside the
  transaction, on one `CachedData().ReadActive` snapshot. The card is read at that reading's
  server, or the reading is dropped. What it cannot say of leaves the object's uid alone and marks
  the part `cut`, never refused. Cluster text and the namespace go through `logline.ForModel`;
  the filter is only cut.
- **Attachments are paths**, a send's and a resend's: the model `Read`s a file, and a folder
  grants nothing.

→ [ADR: the cluster card rides the user message](../../docs/adr/2026-09-13-the-cluster-card-rides-the-user-message.md),
[ADR: the cluster card carries no counts](../../docs/adr/2026-09-14-the-cluster-card-carries-no-counts.md),
[ADR: the cluster service resolves a cluster](../../docs/adr/2026-09-27-the-cluster-service-resolves-a-cluster.md).

### The wire

Both chat subscriptions go through **`subscriptionStream`**, never `ptrSubscription`. **The GraphQL
`Provider` declares `id`, `label` and `llmDialect` alone, in `gqlgen.yml`**, so a regen never
reintroduces a key or endpoint field as a stub. The enums bind member by member (`enum_values`); the
reverse direction is not caught, so `TestLLMDialectBindsEveryMember` walks `llm.Dialects`.

**A refused mutation names its reason in `extensions.code`** (`chatErr`, `graph/util.go`).
**Return `errors.Clone(…)`, never the `graph/errors` value itself**: gqlgen stamps `Path` onto it.

## Monitor (`internal/agent/monitor`)

A `Registration` per integration; `monitor/kubesignals` is the one, a target per cluster, and the
one package that reads a key as a cluster's id (`ClusterOf`, `ClusterID`). → ADRs: [no model to
detect](../../../apps/desktop/docs/adr/2026-11-28-detect-failures-without-a-model-and-triage-on-request.md),
[the core](../../docs/adr/2026-11-28-the-monitor-core-knows-no-integration.md),
[incidents](../../docs/adr/2026-11-28-an-incident-is-a-target-a-subject-and-a-signal-and-holds-occurrences.md),
[the gates](../../../apps/desktop/docs/adr/2026-11-28-the-target-switch-gates-detection-and-the-triage-setting-gates-unattended-runs.md).

- **The core knows no integration**: it never parses a target's key, nor reads a subject's
  attributes or a `detail_json` but to fence them into a triage's brief, and is tested over a fake
  integration. A signal carries its integration's prefix (`New` refuses one without) and both its
  windows.
- **An integration lists durable targets.** The reconcile listens before it lists, and a failed
  listing deletes none; a target whose integration the build lacks is left alone.
- **`check` bounds every reading before the fold**: over a bound or a code the core lacks is
  `invalid`, an unregistered name is dropped. A target's label past the bound is cut; a signal's is
  refused by `New`. A signal is judged only while every read it depends on answered in full.
- **`fold` is pure and measures wall time**: only an interval between two judged folds, at most
  two cadences apart, earns time. A new UID, then stale, then the reading; an occurrence ends
  `resolved`, `stopped` or `stale`, an open one never `resolved` while `Recovering` lists it. →
  [ADR](../../docs/adr/2026-12-08-keep-a-crash-loop-incident-open-while-its-pod-reads-as-recovering.md)
  Memory changes only after the commit.
- **The switch stops a target in its own transaction**, moving `generation`; a fold commits only
  under the generation its reading began under, and the loop drops memory on a new one.
- **The notice follows the commit** and names each key whose served rows moved; a fold that only
  advances `last_seen_at` sends none. A `KeyMonitorTargets` notice never starts a reading.
- **An incident alerts once**, by `alert.go`'s rule: at the occurrence that opens it, what
  predates monitoring included, or, with the triage setting on, when its automatic triage fails or
  is not `DISMISS`. **Only `alertIncident` writes `alerted_at`, and inserts the incident's
  notification in one transaction.** →
  [ADR](../../../apps/desktop/docs/adr/2026-12-07-alert-at-an-incidents-first-occurrence-with-no-baseline.md)
- **A triage is the user's press** (`Monitor.Triage`) **or the setting's** (`setting.go`): its
  first occurrence and its third queue one in the fold's transaction. Queued per target,
  run through its `Triager` (`monitor/kubetriage`, the one importer of `chat`). **A press is
  refused for a model its run could not take** (`Triager.CheckModel`, in `queueTriage`), writing
  nothing. The admit and the outcome write only while the incident holds the request, the admit only under its queued
  generation and the automatic cap. A setting write fails the automatic triages not yet started.
  A first line of `DISMISS` dismisses; anything else is attention.
- **A signal reports an object only under its `status_verdict`**: a crash-loop or image-pull Pod and a
  Node `failing`, a Pending Pod and a workload `failing` or `pending`. →
  [ADR](../../docs/adr/2026-12-07-a-monitor-signal-reports-an-object-only-under-an-agreeing-status-verdict.md).
  No Pod signal takes a `Terminating` Pod. →
  [ADR](../../docs/adr/2026-12-07-a-pending-pod-being-deleted-opens-no-pod-pending-incident.md).
  A Pod in `heldRetryPods` is the crash loop's after a back-off. →
  [ADR](../../docs/adr/2026-12-08-judge-a-crash-loops-retry-in-the-monitor-from-the-last-runs-times.md).
  **`failing` and `pending` take objects of `failingKinds` and `pendingKinds` under their
  verdict**, none whose owner chain reaches another signal's report; `pending`'s wait tops
  `recoveringFor`. → [ADR](../../docs/adr/2026-12-07-open-a-monitor-incident-for-a-failing-object-no-signal-covers.md),
  [ADR](../../docs/adr/2026-12-07-open-a-monitor-incident-for-an-object-that-stays-pending-too-long.md).
- **The reads serve the registered integrations' targets alone**, and what is under them. Each
  record holds a zero value for null and its stored JSON parsed, and a watch diffs by its
  `Equal`. A subscription joins `wg` through `enter`; `Close` ends it too.
