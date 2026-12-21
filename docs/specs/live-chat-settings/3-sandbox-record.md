# Step 3: Make the chat's sandbox one live record

## Goal

A chat's sandbox is one setting with options under it: a switch, and network as its first option. Both are live, as the permission mode is: a change reaches the next command of every agent working on the chat. The composer sets both from the sandbox popover. An option keeps its value while the sandbox is off and applies again when it is back on. It builds on steps 1 and 2. The model it builds is in the [README](README.md).

Today the sandbox and network are two peer switches. The rule that network exists only in the sandbox is kept in five places: the `UPDATE` that clears network on leaving, `chatNetworkEnabledSet`'s refusal, the create, the outbox entry and the composer's `showNetwork`. The sandbox is also fixed for a turn, so tightening it reaches no agent already working.

## The invariant

**Every command runs under the chat's sandbox and network as they are when it is authorized, whenever its turn or agent started. An authorized command keeps the environment it was authorized with.**

**A command is authorized** when its gate lets it run unasked, or when the user's approving answer commits. From then its side and network are fixed, through the work that precedes its process and for as long as the process runs. "The next command" below is the next one authorized.

| Setting | Takes effect |
| --- | --- |
| Permission mode | The next action |
| Sandbox | The next command |
| Network | The next command |
| Model | The next turn |

It holds for a turn, its subagents and its background agents alike:

- Turning the sandbox on confines the next command, one from an agent that started outside included.
- Turning it off makes the next command ask before it runs outside, one from an agent that started inside included.
- Neither change reaches a command already authorized: one whose process has not started yet, one running, a background command.

## Design

### The record

```graphql
"A chat's sandbox: its switch, and the options of its sandboxed commands."
type ChatSandbox {
  "Whether the chat's commands run in the sandbox, read as each command is authorized. Off, each runs outside it, asking first."
  enabled: Boolean!
  "Whether sandboxed commands reach the internet, read as each command is authorized. Stored whatever `enabled` says; it applies only in the sandbox."
  network: Boolean!
}

input ChatSandboxInput { enabled: Boolean!, network: Boolean! }
input ChatSandboxPatch { enabled: Boolean, network: Boolean }
```

- `Chat.sandbox: ChatSandbox!` replaces `Chat.sandboxDisabled` and `Chat.networkEnabled`.
- `chatSandboxSet(id: ChatID!, patch: ChatSandboxPatch!): Chat!` replaces `chatSandboxDisabledSet` and `chatNetworkEnabledSet`. It writes the fields the patch names in one statement and moves the chat's `revision` once. An empty patch is refused with `KUBETAIL_VALIDATION_ERROR`.
- `chatSend` takes `sandbox: ChatSandboxInput` in place of `sandboxDisabled` and `networkEnabled`. A create needs it and stores it whole. On an existing chat it is ignored, as `permissionMode` is.
- `chatResend` loses `sandboxDisabled`.
- `ApprovalStatus` gains `Withdrawn` (below).
- `chats.is_sandbox_disabled` becomes `is_sandbox_enabled`, default `1`, and the Go field follows. `chats` gains `sandbox_generation`, which each change of `is_sandbox_enabled` moves up by one (below); it is not on the wire. `0001_init.sql` changes in place.

**Read contracts.** `Chat.sandbox` is an item field of the chat list's collection watch, `chatCollectionWatch` (a subscription), read in the webview through `useChats`. `ApprovalStatus` is a field of a message's tool calls on `chatMessageCollectionWatch` (a subscription), read through `useChatMessages`. Neither contract changes.

### An option sleeps outside the sandbox

**Leaving the sandbox leaves `network` as it is.** The statement that sets `enabled` touches nothing else. A sandboxed command has network when the chat's `network` is on; a command outside the sandbox has the machine's network whatever it says. Coming back in, the chat has the network it left with, and asks nothing: back in is narrower than outside.

So network, the folder grants and the permission mode follow one rule: each is the sandbox's, kept while the chat is outside and applied in it.

**Local-Server refuses only what the machine cannot do**, with `KUBETAIL_VALIDATION_ERROR`: `enabled: false` with no sandbox, and `network: true` where network is unavailable, on a set and on a create. `network: true` beside `enabled: false` is stored. Turning network off is never refused.

### What is tied to the turn today

Each assumption below is read where a turn is reserved or a subagent starts. This step moves each to the command.

| Today | In this step |
| --- | --- |
| `turn.outsideSandbox`, pinned in the transaction that reserves the turn, and `Session.Outside`, a value | `Session.Outside` reads the chat's row, as `Network` does. The turn pins nothing. |
| `session.Narrow` copies the switch at spawn, so a subagent stays on its side | A subagent reads its parent's session, so the chat's row. A background agent does too. |
| A turn outside takes no folder grant | A session's folders are none while the chat is outside, read at each use. |
| Bash's run asks the session again which side it is on (`sandboxerFor` in `runCall` and `runTask`) | The run takes its side from the approval, as it takes its network. |
| The `## Sandbox` section says the side the turn was reserved on | It says the chat's row as each question and notice turn is written, and is sent again before a model call when it changed mid-run (below). |
| A send names the switch it saw, and one that differs is refused (`KUBETAIL_CHAT_SANDBOX_CHANGED`) | Gone. No turn holds a side, so a send has nothing to prove. Outside, every command asks, and its request says where it runs off its own row. |
| A resend and a sandbox set exclude each other (`switching`) | Gone, with the pin it protected. |

**What does not move**, because it was never the turn's:

- **The box and the system prompt** depend on whether the machine has a sandbox, never on the chat's switch. A test pins that a turn is offered the same tools and prompt on either side.
- **A monitor's and the Sandbox console's sessions** are always sandboxed, and a monitor never has network.
- **A call's row** records its side and network at the gate (`tool_calls.sandboxed`, `network`), and the request draws from the row.
- **The user's variables**: a command outside carries the ones its request showed; a sandboxed one reads its own as it starts.

### The gate and the run

**The gate reads the chat's sandbox once per call**: `enabled`, `network` and `sandbox_generation` in one read of the row. The approval holds what it decided: the side, the network, the generation, and whether the call asks.

**The approval names its side, and no value of it means outside by default.** A side is in the sandbox or outside; an approval that names neither authorizes nothing. The run takes the side and the network from the approval and never reads the chat's switch or network again, so what runs is what the gate decided and the request showed. What is live on its own terms stays so: a sandboxed run reads the folder grants and the cloud platforms' switches as it is made, and each action it sends is decided under the policy then, as today.

**Nothing falls back to an unconfined run.**

| Situation | What happens |
| --- | --- |
| The chat's sandbox cannot be read | The call is refused, in words the model reads, on every machine. |
| A run whose approval names no side, or none at all | Refused. |
| An approval names the sandbox and the sandboxed run cannot be made | The call fails, as today. It never runs outside. |
| A machine with no sandbox | Every command asks, as today, whatever the chat's record says. |
| A sandbox that does not confine (Windows) | Every command asks, as today, and none is offered network. |
| The chat is outside | Every command asks, whatever the mode, as today. The mode decides only what a sandboxed command sends. |

So a command runs unconfined only on an approval that names outside and that the user approved.

### A request is good for one generation

A command waits on the user in two cases: outside the sandbox, and in it when it asks for network of its own. Either request shows one side.

**A request stands only while the chat's `sandbox_generation` is the one its gate read.** Each change of `enabled` moves the generation, so a request the chat has since left is over for good: outside, then in, then outside again does not bring it back.

The generation is compared in the three writes that can cross a set, each in its own transaction on the one writer, so each is ordered against the set:

- **Opening the request.** The transaction that writes the call `awaiting_approval` reads the generation. When it has moved since the gate, the request is never shown: the call ends withdrawn.
- **The set.** The statement that changes `enabled` moves the generation. After its commit, every command of the chat that waits on an older generation is withdrawn, a subagent's included.
- **The approving answer.** The transaction that commits it reads the generation, as an action's answer is decided again under the policy (`confirmAnswer`). When it has moved, the approval is written `Withdrawn` in place of `Approved`. A waiter claimed for an answer is out of the set's reach meanwhile; this write, and the same comparison when a failed write puts the waiter back, cover it.

**A withdrawn call** ends with its approval `Withdrawn`, or with no approval when its request was never opened. It does not run, and the model reads a refusal that says where the chat's commands run now. A command it sends again is gated afresh.

- **A set of `network` moves no generation and withdraws nothing.** A request for network of its own grants that call network whatever the chat's option says.
- **A request to read, write, edit or fetch stays**, and so does a sandboxed command's cluster or cloud action. None of them runs on a side of the sandbox.

**An answer that commits is final.** A set that follows it does not reach the command, though its process may start seconds later, after the workspace is made and the shell's snapshot is ready. It runs as approved, and its row and its result say where.

### The model is told

Local-Server enforces the invariant whatever the model believes. These keep the model's picture right, so it writes commands for where they will run.

- **Before each model call of a run, the `## Sandbox` section is sent again when it has changed** since the run was last sent it: the side, the network, the folders or the cloud platforms. It rides the message that carries the round's tool results. A turn and a subagent each keep the section they were last sent, so a change and a change back are both told.
- **A command's result ends with Local-Server's line saying where it ran** when that differs from the section its run was last sent, as a command authorized before a set does. The line is Local-Server's own, after the output, as `sandboxLine` is.
- **A withdrawn call's refusal** says where the chat's commands run now.
- **The next question and the next notice turn** carry the section again when it changed, as today.

### The per-message overrides go

`chatSend` loses `networkThisTurn` and `sandboxDisabledThisTurn`, which nothing in the webview sets. With them go `ToolCallNetwork.Turn`, `session.NetworkTurn`, the Sandbox section's "on for this message" and the outbox entry's `thisTurn`. Network keeps two scopes: the chat's option, and a command's own request, which asks.

### The composer

**The composer says the settings that govern what comes next.** It draws no state for work already running; that is the task UI's, in [Discussion #2722](https://github.com/orgs/kubetail-org/discussions/2722).

**The sandbox popover is the sandbox's panel.** The `NetworkSwitch` pill leaves the settings row, and the popover draws, in order:

1. **Sandbox**, the switch and its line, as today. Leaving confirms.
2. **Network**, a switch under it. Turning it on confirms; off is immediate. Its line: "Sandboxed commands can reach the internet. Changes apply to newly authorized commands."
3. The link to Settings › Sandbox, as today.

| State | The Network row |
| --- | --- |
| In the sandbox | Live. |
| Outside | Drawn with its stored value, disabled, under "Applies when the sandbox is on." |
| Network unavailable | On is disabled and the row says why, in Local-Server's words. A stored on still turns off. |
| A held send | Disabled, as the sandbox switch is. |

**Each confirm says how far it reaches.**

| Dialog | Its words |
| --- | --- |
| Turning network on | Today's, then: "This chat remembers its network setting. If you turn the sandbox off and on again, network comes back on by itself." |
| Leaving the sandbox | "Every command will run as you, with your files, your credentials and the network, after you approve it. Kubetail's sandbox will not confine it. This applies from the next command, for agents already working in this chat too. Commands already approved or running keep their current access." |

**The trigger's badge says what runs**, since network is now one click deeper. The badge sits on the container icon where the seal does today, so it stays when a narrow row hides the label. The label drawn is as today. A tooltip and the button's accessible name say the state in words.

| The chat | Icon | Label drawn | Tooltip | Accessible name |
| --- | --- | --- | --- | --- |
| In the sandbox, no network | The container with a green lock | Sandbox | Sandbox enabled · Network off | Sandbox, no network |
| In the sandbox, network on | The container with a blue globe | Sandbox | Sandbox enabled · Network on | Sandbox, network on |
| In the sandbox, network on, unavailable on this machine | The container with a green lock | Sandbox | Sandbox enabled · Network unavailable | Sandbox, network unavailable |
| Outside | The warning, as today | Sandbox disabled | Sandbox disabled · Commands run on your machine | Sandbox disabled |

The trigger says what a command gets; the popover's row also shows the stored setting. So the globe is drawn only when a sandboxed command would have network.

Until the watch delivers the chat, the container has no badge and no tooltip, as today.

**A withdrawn request** draws its buttons gone and the tag *withdrawn: the sandbox changed*.

The mode button and `ChatGrants` stay where they are.

### The webview's state

- **One switch per chat.** `useChatSandboxSwitch` (`src/lib/chat-sandbox-switch.tsx`) replaces `useSandboxSwitch` and `useNetworkSwitch`, over `useChatSwitch` under one key. Its value is a patch, and a press made while a set is out merges into the pending patch, so neither field's press is lost. What it draws once nothing is out is the newest commit that answered, as `useChatSwitch` keeps it today.
- **Send is held while a set the user made is unanswered**, as today, on the button and on Enter, so a message sent after a press runs under it. Nothing queues a send behind a set. **A set that fails sends nothing**: the draft stays, the popover draws the setting the chat still has, the failure is reported as a failed switch is today, and Send is free again for the user to press under what is shown.
- An existing chat's send names no sandbox, and the handling of `KUBETAIL_CHAT_SANDBOX_CHANGED` goes.
- **A new chat's outbox entry holds `sandbox`**, the record, in place of `sandboxDisabled` and `networkEnabled`. Its `enabled` starts at the cluster's default and its `network` off. The code that pins the sandbox when network goes on, and clears network on leaving, goes. A held send keeps the record it named.

## Not in scope

- **Migration.** The app has not shipped to real users, so nothing converts or reads data in the old shape: a stored chat, an outbox entry or an old client's request.
- **Seeing and stopping what is already running**, and the access each task has. That is the task UI's ([Discussion #2722](https://github.com/orgs/kubetail-org/discussions/2722)). The composer gains no state for a running turn.
- **`SandboxDefault`.** It keeps its name and its `sandboxDisabled`, and gains no network: a new chat starts with network off.
- **Folder grants in the popover.** `ChatGrants` lists them with the chat's rules, as today.

## Tasks

1. **Planned.** Local-Server: `ChatSandbox`, `chatSandboxSet`, the column, a create's record, and network kept on leaving.
2. **Planned.** Local-Server: the live switch. The session's reads, the gate's one read, the approval's side and the run from it, what is refused, subagents on the chat's row; the turn's pin, the stale-send refusal and the resend's interlock removed.
3. **Planned.** Local-Server: `sandbox_generation`, `Withdrawn`, and the three writes that compare it.
4. **Planned.** Local-Server: what the model is told: the section before a model call, the result's line, the refusal.
5. **Planned.** Local-Server: the per-message overrides and `ToolCallNetwork.Turn` removed; `make generate-desktop`.
6. **Planned.** The webview's state: `useChatSandboxSwitch`, the outbox entry's record, the sends.
7. **Planned.** The composer: the popover's Network row, the trigger's badge and tooltip, the dialogs' words, the withdrawn request.

## Acceptance cases

Each is a test named for its property, in Local-Server unless it says the webview.

**The switch is live**

- **Turning the sandbox on confines the next command.** A turn that started outside runs its next command sandboxed, unasked.
- **Turning it off makes the next command ask.** A turn that started in the sandbox asks before its next command, which then runs outside.
- **Both reach a subagent and a background agent** started before the change, at their next command.
- **An authorized command keeps its environment.** A command and a background command started in the sandbox with network stay sandboxed with network after the chat leaves and after network goes off; one started outside stays outside after the chat comes back in.
- **Outside asks under every mode.** A chat at Auto, outside, asks for each command.
- **An approved command not yet started runs as approved.** A command approved outside, whose chat comes in before its process starts, runs outside, and its row and result say so.
- **A monitor's commands are sandboxed with no network**, whatever any chat's record says.
- **The box does not follow the switch.** A turn is offered the same tools and system prompt on either side.

**Nothing falls back to an unconfined run**

- **An unread sandbox refuses the command**, on a machine with a sandbox and on one without.
- **A run with no side is refused.** A run handed the zero approval, or one naming no side, starts no process.
- **A sandboxed run that cannot be made does not run outside.**
- **With no sandbox, every command asks**, whatever the chat's record says.
- **A sandbox that does not confine asks for every command**, and offers none network.

**A request never crosses**

- **A waiting command is withdrawn when the chat comes in.** Its approval is `Withdrawn`, it does not run, and the model's refusal says commands run in the sandbox.
- **A waiting network request is withdrawn when the chat leaves.** The sandboxed command does not run outside.
- **A set between the gate and the request opens no request.** A command gated outside, whose chat comes in before its request is written, is withdrawn and never shown.
- **A set while an answer is confirmed withdraws it.** An approval whose waiter is claimed when the set commits is written `Withdrawn`, and so is one put back after a failed write.
- **A request does not come back with its side.** A command waits outside; the chat comes in and goes outside again: the first request is `Withdrawn`, and approving it runs nothing.
- **A command approved in the sandbox never runs outside it**, and the run takes its side from the approval, not the session.
- **A command has no more network than its approval.** A call gated with none runs with none when network goes on before it starts.
- **A set of network withdraws nothing**, and a request to read a file outlives a set of `enabled`.

**The model is told**

- **The model is sent the section before it writes its next command.** After a mid-turn change of the side, the network, a folder grant or a cloud platform's switch, the run's next model call carries the new section; with no change it carries none.
- **A result says a side its run was not told**, and with no difference it has no line.
- **Repeated switches reach the same agent.** A turn starts in the sandbox, the chat leaves and its next command asks, then the chat comes back in: its next command runs sandboxed, unasked. The model is sent the section at each change, the return included, though it matches the one the turn started with.
- **A subagent is sent the section** at its next model call after a change.
- **The next question and notice turn carry the new section.**

**The record**

- **Leaving keeps network.** A chat with network on leaves the sandbox: `sandbox.network` is still on. Back in, its next command reaches the internet with no further set.
- **One set, one revision.** A patch naming both fields writes both and moves `revision` once. An empty patch is refused.
- **A patch leaves the other field alone.** Two sets, one naming `enabled` and one `network`, both hold, in either order.
- **The machine's limits are refused.** `enabled: false` with no sandbox and `network: true` where network is unavailable are refused, on a set and on a create. `network: false` is accepted where network is unavailable.
- **A create stores its record**, `enabled: false` beside `network: true` included, and one with no record is refused.
- **A send proves no setting.** A send and a resend to an existing chat run under the chat's record, and `KUBETAIL_CHAT_SANDBOX_CHANGED` is not in the schema or the webview.
- **A resend and a set do not exclude each other.**
- **The overrides are gone.** `networkThisTurn`, `sandboxDisabledThisTurn` and `ToolCallNetwork.Turn` are not in the schema or the webview.

**The composer** (webview)

- **The popover sets network.** In a new chat and an existing one, on opens the dialog and only its confirm sets it; off sets at once.
- **Outside, the row is shown and held.** It draws the stored value, disabled, with its line. Coming back in asks nothing and draws it live.
- **Each confirm says its reach.** Network's dialog says the chat remembers the setting across the sandbox going off and on; leaving's says it reaches agents already working.
- **The trigger says each state.** The badge, the tooltip and the accessible name are the table's in each of its four states, the lock for a stored on where network is unavailable included, the label drawn does not change with network, and there is no badge or tooltip before the watch delivers the chat.
- **Unavailable network** cannot be turned on, the row says why, and a stored on turns off.
- **Presses merge.** Network pressed while the sandbox switch's set is out ends with both set, and Send is held until both are answered.
- **A set that fails after one that held draws the one that held.** Sandbox is pressed, then network while that set is out; the first commits and the second fails. The popover draws the committed sandbox and the chat's network, the draft is kept, nothing was sent, and Send is free.
- **A failed set sends nothing.** With a set out, the button and Enter send nothing. When the set fails, the draft is kept, the popover draws the chat's setting, and no message was sent.
- **A new chat's record rides its create**: network on, then outside, sends `enabled: false, network: true`.
- **A withdrawn request offers nothing** and says why.

## When it lands

- **A desktop ADR**, *A chat's sandbox is one live record, and its options sleep outside it*. It records why the switch is read per command, why a waiting request is withdrawn, and why network is kept. It amends:
  - [a chat's settings are its session's](../../../apps/desktop/docs/adr/2026-12-21-a-chats-settings-are-its-sessions-and-the-settings-panels-modes-start-new-chats.md): the sandbox from the next turn, and *A send proves only the sandbox it saw*;
  - [leaving the sandbox is the user's switch](../../../apps/desktop/docs/adr/2026-09-30-leaving-the-sandbox-is-the-users-switch-for-a-chat.md): the switch read once per turn;
  - [a new chat starts with its default](../../../apps/desktop/docs/adr/2026-11-27-a-new-chat-starts-with-its-default-and-a-message-can-leave-the-sandbox-for-its-turn.md): network cleared on leaving, the message's override;
  - [network is the user's switch](../../../apps/desktop/docs/adr/2026-10-04-network-is-the-users-switch.md): the toggle for one message;
  - [a new chat starts where its switch says](../../../apps/desktop/docs/adr/2026-12-19-a-new-chat-starts-where-its-switch-says.md): the override kept on the wire.
- **A security record** for the same, updating [outside the sandbox is the user's choice](../../../apps/desktop/docs/security/2026-09-30-outside-the-sandbox-is-the-users-choice.md), [network is the user's switch](../../../apps/desktop/docs/security/2026-10-04-network-is-the-users-switch.md) and [a chat's settings are its session's](../../../apps/desktop/docs/security/2026-12-21-a-chats-settings-are-its-sessions.md). It states the invariant and when a command is authorized, the gate and the run, what is refused, and the request's generation, and names the tests that pin each acceptance case.
- **The security model**: in `security-model/sandbox-network.md`, NET-3 for the record and network kept on leaving, NET-4 removed, NET-7 for the side beside the network, NET-14's note on the toggle removed; and wherever the model states the sandbox switch per turn or the stale-send refusal, the invariant and the withdrawn request in their place, each with its tests; and CMD-1 in `security-model/commands.md`, for the message's override it names and for the run that never falls back.
- **The guides**: `local-server/internal/agent/CLAUDE.md` (the record, what a turn reads once, the removed refusal and interlock, the withdrawn request), `local-server/internal/tools/CLAUDE.md` (sandboxed is the approval's, and the run takes it) and `apps/desktop/src/components/chat/CLAUDE.md` (the popover, the trigger, the one switch, the outbox entry, what Send waits on).
- **`apps/desktop/docs/persisted-data.md`** for the columns and the approval's status, and the schema's docs for `Chat`, `chatSend`, `chatResend`, `chatSandboxSet` and `ApprovalStatus`.
- **The prompts' goldens** (`make generate-local-server-prompts`), for the Sandbox section and the result's line.
- Delete this step's spec and its row in the README.
