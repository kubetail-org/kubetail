# Step 5: Give each run the settings it started with

## Goal

A run holds its own permission mode and sandbox record, copied when it is created, as it holds its model. The composer's settings are what the chat's next run starts with, and changing them reaches no active run. It builds on step 4. The model it builds is in the [README](README.md).

Today a run reads its chat's mode at each action and its chat's sandbox at each command. So a change in the composer reaches every active run on the chat, and nothing says which run is working under what.

## The rule

**A run works under the settings on its own row. Only a write to that row changes them.**

| A run's | Starts as | Changed by |
| --- | --- | --- |
| Model | The send's, or the chat's for a notice turn | Nothing, as today |
| Permission mode, sandbox record | Its chat's, or its parent run's | A set on the run (step 6) |

**The gate keeps every read steps 3 and 4 built, pointed at the run.**

## Design

### The run's record

`agent_runs` gains `permission_mode`, `sandbox_json` and `sandbox_generation`, each as `chats` holds it, the record's `schemaVersion` included. The first two have no default: every insert of a run names both. A run's generation starts at 0 and counts the changes of its own `enabled`. `chats.sandbox_generation` goes: a chat's set withdraws nothing, so no request reads it.

**Each run's record is written in the transaction that inserts the run, as that transaction reads its source.**

| Run | Its record |
| --- | --- |
| A send's, a resend's, a notice turn's | The chat's mode and sandbox. A create's are the ones it names. |
| A subagent's | Its parent run's. |
| A monitor's | Read-only, in the sandbox, every capability off: what it runs under today. |

The `## Sandbox` section a question, a notice or a subagent's brief carries says the run's record, as that transaction reads it. Its folders and cloud platforms are read before that transaction, as today: checking a folder reads the disk, which must not hold the writer.

**A subagent's brief is built from the record its insert wrote.** Today the Agent tool reads the sandbox and builds the brief before the transaction that inserts the run. Its parent's record can change in between, so the insert reads the parent's row and the brief says what it read.

### What the model is told

**The model's words name its own run's commands, never the chat's.** A run can differ from its chat, so a line that says "this chat" can be false.

| Where | Today | Becomes |
| --- | --- | --- |
| The Sandbox section's `network` | `"on for this chat"` | `"on"` |
| `bash/prompts/sandbox.md` | "Unless the user has switched this chat outside the sandbox" | "Unless the context says your commands run outside the sandbox" |
| `bash/prompts/sandbox.md` | "The context says whether the user has switched this chat outside it." | "The context says where your commands run." |
| `bash/prompts/sandbox_linux.md` | "needs this chat run outside the sandbox" | "needs to run outside the sandbox" |

"Allowing it for this chat" stays: a `Chat` answer is a rule, and a rule is live for the chat's every run.

### The session reads the run

`sessionFor` takes the run, its chat and the chat's cluster, which never changes. Its three readers read the run's row and never the chat's:

- **`Policy`** is the run's mode, then the rules, as today: on a cloud account the stricter of it and the account's.
- **`Sandbox`** is the run's switch and capabilities.
- **`Folders`** are the folder grants. A file tool gets none while the run is outside the sandbox; a command approved in it keeps them.

A subagent's session reads its own run's row, not its parent's: `session.Narrow` keeps its kind and its readers are the subagent's. A background command reads the run that started it, for as long as it runs, the run's own end included. Its changes are refused in every mode, as today.

**A waiting answer is decided again under the run's policy** (`confirmAnswer`), and a command's request is good for one generation of its run's sandbox, where step 4 left it good for one of its chat's.

### What stays live

What the README lists as live is read where it is read today, by every run. A `Chat` or `Always` answer still reaches the run that asked and every other.

### The setters

The chat service gains `SetRunPermissionMode` and `SetRunSandbox`, each writing one run's record. `SetRunSandbox` takes the patch `SetSandbox` takes. A change of `enabled` moves the run's generation and withdraws that run's waiting commands, as `SetSandbox` does for a chat today; a set of a capability alone withdraws none. Step 6 puts both on the wire. Until then only the gate's tests call them, and nothing a user does changes an active run.

`SetSandbox` and `SetPermissionMode` write the chat's row and notify the chat list. They reach no run.

### The wire

One enum value takes a new name, and descriptions change. No field or mutation changes, and no read contract.

| Description | Says |
| --- | --- |
| `Chat.sandbox`, `Chat.permissionMode`, `chatSandboxSet`, `chatPermissionModeSet` | The chat's next run starts with it. The sets reach no active run and withdraw nothing. |
| `SandboxSettings.enabled`, `SandboxSettings.capabilities` | What the chat's next run starts with, not what is read as each command is authorized. |
| `ToolCallNetwork` | `Chat` becomes `Sandbox`: the network of the call's run's sandbox record, which a chat's can differ from. `tool_calls.network` stores `sandbox` for `chat`. |

### The composer

**The composer says what the chat's next run starts with**, as it does for the model.

| Dialog | Its words |
| --- | --- |
| Leaving the sandbox | "Every command will run as you, with your files, your credentials and the network, after you approve it. Kubetail's sandbox will not confine it. This applies from your next message, or sooner if background work finishes and the agent replies. Work already running keeps the settings it started with." |
| Turning network on | Today's, with the same last two sentences. |

- The network row's line: "Sandboxed commands can reach the internet. Applies from your next message, or sooner if background work finishes and the agent replies." A reply already streaming is work already running, so the line names no "next reply".
- The mode popover and the sandbox popover each say: "Work already running keeps the settings it started with." No dialog guards a change that tightens, such as picking Read-only.
- Send still waits from a switch's press until the watch shows its commit, so a message runs under what its sender set.
- A request draws from its call's row, as today, so a run asking under older settings still shows where its command runs.

## Not in scope

- **Setting a run's record from the webview**, and reading a chat's runs. That is step 6.
- **A change in the composer that also reaches active runs**, to tighten them or otherwise. Stopping or changing a run is the run controls' job.
- **A cloud platform as a capability, and the capabilities' defaults.** That is step 7.

## Tasks

1. **Planned.** Local-Server: the run's three columns, the first two written by every insert of a run.
2. **Planned.** Local-Server: `sessionFor` over the run, a subagent's own readers, a request's generation and the withdrawal read from the run, with `chats.sandbox_generation` removed; `SetRunPermissionMode` and `SetRunSandbox`; the chat's sets reach no run.
3. **Planned.** Local-Server: the `## Sandbox` section and the briefing off the run's record, a subagent's from its insert; the model's words; the schema's descriptions; `make generate-desktop` and `make generate-local-server-prompts`.
4. **Planned.** The wire and the webview together, as step 4's tasks say: `ToolCallNetwork.Sandbox`, on the wire and in `tool_calls.network`; `make generate-desktop`; the webview where a call's network is drawn.
5. **Planned.** The webview: the composer's words.

## Acceptance cases

Each is a test named for its property, in Local-Server unless it says the webview.

**A run keeps what it started with**

- **A chat's change reaches no active run.** A chat run, a subagent and a background command keep their mode and sandbox after the chat's mode, switch and network change.
- **A chat's change withdraws nothing.** A command waiting on the user outside the sandbox still waits after the chat comes in, and approving it runs it outside.
- **The next run starts with the chat's settings.** A send, a resend and a notice turn each record the chat's mode and sandbox as their transaction reads them.
- **A notice turn does not inherit.** A background task of a run started at Manual ends after the chat moved to Read-only: its notice turn runs Read-only.
- **A subagent starts with its parent run's record**, not the chat's: it takes no change the chat made after its parent started.
- **A subagent's brief and record agree.** Its parent's mode and sandbox are set between the Agent tool's preparation and the run's insert: the row, the brief's Sandbox section and what the subagent is next told all say the set.
- **A create's run has the settings the create names.**
- **A monitor's run is read-only, sandboxed, with every capability off**, whatever any chat says.

**The run's record is live**

- **A set on a run reaches its next action and command.** `SetRunPermissionMode` refuses or allows the run's next write; `SetRunSandbox` confines or releases its next command, and gives or takes its network.
- **A set on a run reaches that run alone.** Its parent, its subagents already started and the chat keep theirs.
- **A subagent started after a set on its parent takes the set.**
- **A set of a run's switch withdraws that run's waiting commands**, and no other run's. A set of a capability withdraws none. Step 4's cases for a request's generation hold with the run's, the run that leaves a side and comes back included.
- **An answer is decided again under the run's policy.** A request waits under Manual, the run is set Read-only, and Approve is refused.
- **An answer is not decided under the chat's policy.** A request waits under Manual, the chat is set Read-only, and Approve runs the action.
- **A background command's changes stay refused.** A set of its run to Manual, before or after the run ends, allows none.
- **An authorized command keeps its environment**, as in step 3.
- **A call that ran with its run's network says `Sandbox`**, on the wire and in its row, and one the user approved says `Approved`.

**What stays live**

- **A rule reaches every run.** A deny rule added mid-run refuses the next matching action of an active run, and a `Chat` answer allows the next of another run of the chat.
- **A folder grant reaches a run's next command.**

**The model is told**

- **A run's section says its own record**, the question's, a notice's and a subagent's brief's.
- **A set on a run reaches its next model call**, and a chat's change reaches none.
- **No prompt says "this chat" of where commands run.** The Sandbox section's `network` reads `on`, and the Bash sandbox prompts speak of the run's commands.

**The composer** (webview)

- **Each confirm and the network row say when it applies**, a reply to finished background work included. Each confirm says running work is left alone.
- **The mode and sandbox popovers say running work keeps its settings.**
- **Send waits for a switch's commit**, as today.

## When it lands

- **A desktop ADR**, *A run holds the settings it started with*. It records why a run is pinned as its model is, why the gate still reads the row, and why a subagent takes its parent's. It amends:
  - [a chat's settings are its session's](../../../apps/desktop/docs/adr/2026-12-21-a-chats-settings-are-its-sessions-and-the-settings-panels-modes-start-new-chats.md): every decision reading the chat live;
  - [a chat's sandbox is one live record](../../../apps/desktop/docs/adr/2026-12-22-a-chats-sandbox-is-one-live-record-and-its-options-sleep-outside-it.md): the chat's record read per command, and a chat's set withdrawing a request.
- **A security record** for the same, updating [a chat's settings are its session's](../../../apps/desktop/docs/security/2026-12-21-a-chats-settings-are-its-sessions.md) and [a chat's sandbox is one live record](../../../apps/desktop/docs/security/2026-12-22-a-chats-sandbox-is-one-live-record.md). It states the rule, where each run's record comes from and what stays live, and names the tests that pin each acceptance case.
- **The security model**: wherever it states that a chat's mode or sandbox reaches a running turn or agent, the run's record in its place, each with its tests.
- **The guides**: `local-server/internal/agent/CLAUDE.md` (the run's columns, the session over the run, the setters, what a chat's set no longer does), `local-server/internal/run/CLAUDE.md` (`Narrow`) and `apps/desktop/src/components/chat/CLAUDE.md` (what the composer's settings mean, the dialogs' words).
- **`apps/desktop/docs/persisted-data.md`** for the columns, and the schema's docs for `Chat`, `SandboxSettings`, `ToolCallNetwork` and the chat's two sets.
- **The prompts' goldens** (`make generate-local-server-prompts`), for the Sandbox section's `network` and the Bash sandbox prompts.
