# Step 1: Make the chat's settings the session's

## Goal

A chat's own settings decide its work, read live, and the Settings panel's modes only start new chats. Local-Server changes, plus the webview change that keeps what the composer shows equal to what runs. The model it builds is in the [README](README.md).

## Design

### The chat's mode decides alone

`readPolicy` decides an action on the chat's cluster under the chat's mode and the current rules. It no longer takes the stricter of the chat's mode and the cluster account's mode. An action on a cloud account still takes the stricter of the chat's mode and that account's mode.

The mode is read at each decision, as today, so a change reaches the running turn, its subagents and its background work at their next action. A pending approval is decided again when the user answers, under the chat's mode and the rules as they are then (`confirmAnswer`), as today. A failed read of the chat's mode decides as `ReadOnly`, as today.

### The chat stores its settings

- **`chats.permission_mode` becomes `NOT NULL`.** A chat no longer follows its cluster's mode. A send that creates a chat stores the mode it names, which is required on a create. `chatPermissionModeSet` takes a non-null mode and refuses nothing for being looser than the cluster's mode.
- **`chats` gains `provider`, `model` and `effort`**, `NOT NULL` but for `effort`. A send that creates a chat stores the model it names. A new `chatModelSet(chatID, providerID, modelID, effort)` changes them, refuses a model the catalog cannot run as a send does, and moves the chat's `revision`, as the other sets do.
- **The Settings panel's modes reach no existing chat.** They decide only what the composer of a new chat starts with.

`0001_init.sql` changes in place: no release has shipped.

### Notice turns run on the chat's model

A notice turn (`startNoticeTurn`) runs on `Chat.model`, read when it starts, in place of `lastAnswerRun`. That is the model the user last picked, as Claude Code reports a background task on the model `/model` names now. A chain of notice turns cannot drift from it.

**Picking a model authorizes sending the chat to it.** A notice turn carries the chat's history to the chat model's provider without a send. Only a selection in the picker changes the model: browsing the Provider submenu or opening the picker changes nothing.

**When that model cannot be resolved** (its provider is signed out, or the model left the catalog), no notice turn starts. The notices wait and ride the next user message, as a notice does today when its turn cannot start.

### Sends

- **A send to an existing chat runs under the chat's mode and network.** `networkEnabled` and `permissionMode` on `chatSend` are where a chat the send creates starts, and are ignored otherwise, as `mode` and `clusterID` are.
- **The sandbox still proves what the sender saw.** A turn's sandbox is fixed when it starts, so `sandboxDisabled` on `chatSend` and `chatResend` stays the sandbox its sender saw, and one that differs is refused with `KUBETAIL_CHAT_SANDBOX_CHANGED`, as today ([outside the sandbox is the user's choice](../../../apps/desktop/docs/security/2026-09-30-outside-the-sandbox-is-the-users-choice.md)). On a create it is where the chat starts.
- **`chatResend` drops `networkEnabled`.**
- **`KUBETAIL_CHAT_NETWORK_CHANGED` and `KUBETAIL_CHAT_PERMISSION_MODE_CHANGED` go away**, with the webview's handling of each. A mode or network change made in another window reaches the chat at its next action or command anyway.
- **A chat a send creates starts with the network it names.** Today a created chat always starts with network off. A create naming network on stores it, and its first turn's commands have network. Network where none is available, and network outside the sandbox, are refused with `KUBETAIL_VALIDATION_ERROR`, as are outside where there is no sandbox.

**Which model a turn runs on.** No operation but a selection in the picker changes `Chat.model` on an existing chat:

| Operation | Model and effort |
| --- | --- |
| A send | What the sending composer shows |
| Edit, Reload | The original answer's, as today |
| Ask again | The original answer's, as today |
| Retry | The original request's, as today |
| A notice turn | `Chat.model`, read when it starts |

A send from a window that has not yet seen another window's pick runs on the model it shows, and a notice turn after it runs on `Chat.model`. That is the rule, not a race to fix: the send names its model, and the notice turn has no sender.

### The schema

- `Chat.permissionMode` becomes non-null.
- `Chat` gains `model: ChatModel!`, with `providerID`, `modelID` and `effort`.
- `chatModelSet` is new; `chatResend` loses `networkEnabled`; `chatSend`'s `networkEnabled` and `permissionMode` apply on a create alone.

**Read contracts.** `Chat.permissionMode` and `Chat.model` are item fields of the chat list's collection watch, `chatCollectionWatch` (a subscription), read in the webview through `useChats`. Neither changes the contract.

### The webview: what it shows is what runs

Once Local-Server drops the ceiling, the stricter-of calculation in `ModePopover` would draw a mode stricter than the one the chat runs under: a chat at Manual on a cluster at Read-only would show Read-only and run Manual. So this step changes the composer too, as little as that takes:

- **The mode button draws the chat's mode**: `Chat.permissionMode` for an existing chat; for a new chat, the outbox entry's pick, else the cluster's mode, which the creating send names. The stricter-of calculation and the menu's "Not allowed on prod" state go. Auto stays *Coming soon*.
- **The model picker draws the chat's model**: `Chat.model` for an existing chat, and a pick there calls `chatModelSet`. A new chat keeps its pick in its outbox entry until the send creates the chat. The outbox's seed (`pickFromSeed`) goes for an existing chat.
- **A model pick is a chat switch** (`useChatSwitch`, as the sandbox and network switches are). A model and an effort change go through the same mutation. Send waits until the chat list watch shows the revision the set committed; a later pick wins over an earlier one's answer; a failed set leaves the committed model shown. `useChatSwitch` keeps one pending set per key and does not order answers or commits by itself, so model sets are serialized, or pending picks coalesced into the newest, so that neither an answer nor a commit arriving out of order can leave an older pick in place.
- **The picker says what a pick means**: "Background tasks can resume on this model and share this chat's history with its provider." It says so beneath the picked model, and never asks for a confirm.
- Sends and resends drop what Local-Server no longer reads, and the handling of the two removed codes goes. The handling of `KUBETAIL_CHAT_SANDBOX_CHANGED` stays.

Everything else on screen waits for step 2.

## Tasks

1. **Planned.** The chat's mode decides alone; `chats.permission_mode` non-null.
2. **Planned.** The chat's model: the columns, `chatModelSet`, `Chat.model`, and notice turns on it.
3. **Planned.** Sends and resends: the removed arguments and refusals; `make generate-desktop`.
4. **Planned.** The webview: the mode button and the model picker draw what runs.

## Acceptance cases

Each is a test named for its property, in Local-Server unless it says the webview. Cases that need `Auto` run against Local-Server, since the composer offers it only from step 2.

- **A mode change reaches running work.** Send under Manual; the turn starts a background subagent. Set the chat to Read-only: the turn's next write and the subagent's next write are refused. Set it to Auto: the next write runs without asking.
- **A network change reaches the next command**, as today, and a running background command keeps the network it started with.
- **The sandbox takes effect from the next turn**, as today.
- **There is no ceiling.** On a cluster whose mode is Read-only, a chat at Manual runs under Manual, and `chatPermissionModeSet` accepts Auto.
- **Settings change only new chats.** Set "This cluster" to Read-only. An existing chat's mode and its running turn do not change. A chat created after starts under Read-only.
- **A create names its mode.** A send that creates a chat with no mode is refused with `KUBETAIL_VALIDATION_ERROR`, and one that names Manual on a Read-only cluster stores Manual.
- **Rules stay live.** A deny rule added mid-turn refuses the turn's next matching action. A pending approval answered after the deny rule is added is refused, with the policy's reason, and writes no rule.
- **A cloud account's mode still applies.** With an AWS account at Read-only, a chat at Auto is refused an AWS write.
- **A notice turn runs on the chat's model.** A background command started on model A ends after the user picked model B without sending. Its notice turn runs on model B with B's effort.
- **A notice turn goes to the picked model's provider.** A background command started on Anthropic ends after the user picked a local Ollama model. Its notice turn runs on that Ollama model, and nothing is sent to Anthropic.
- **Browsing picks nothing.** Opening the picker and browsing another provider's models changes neither `Chat.model` nor where a notice turn goes.
- **A chain does not drift.** A notice turn's own background command ends: the next notice turn still runs on the chat's model.
- **Unavailable model.** With the chat's model gone from the catalog, a task's end starts no notice turn, and the notice rides the next user message.
- **`chatModelSet` checks its model** and moves the chat's `revision`.
- **The removed refusals are gone.** A send to an existing chat naming a mode or network different from the chat's runs under the chat's, and the two codes are not in the schema or the webview.
- **The sandbox refusal stays.** Window A shows the chat in the sandbox. Window B moves it outside. Before A's watch delivers the change, A sends: Local-Server refuses it with `KUBETAIL_CHAT_SANDBOX_CHANGED`, and no turn starts outside the sandbox. The same holds for a resend.
- **A create starts with its network.** A send that creates a chat with network on stores it, and its first turn's command reaches the internet. One naming network on where none is available, or outside the sandbox, is refused.
- **Each operation runs on its model.** A send runs on the model it names; Edit, Reload and Ask again on the original answer's; Retry on the original request's; a notice turn on `Chat.model`. None of them changes `Chat.model`.
- **A failed read fails closed.** A chat whose mode cannot be read decides as `ReadOnly`, as today.
- **Monitor runs do not change.** They stay read-only, with no network.
- **The webview shows what runs.** An existing chat at Manual on a cluster at Read-only shows Manual. A new chat with no pick shows the cluster's mode, and its send names it. An existing chat's model picker shows `Chat.model`, and a pick there sets it.
- **A model pick is synchronized as a switch** (webview). Send waits until the watch shows the pick's revision. Two quick picks end on the second, including when the first's answer arrives after the second's. A failed pick leaves the committed model shown. The picker draws its line about background tasks.

## When it lands

- **A desktop ADR**, *A chat's settings are its session's, and the Settings panel's modes start new chats*. It supersedes the account mode's role as a ceiling for a chat in [permissions are access levels, a boundary, modes and rules](../../../apps/desktop/docs/adr/2026-11-25-permissions-are-access-levels-a-boundary-modes-and-rules-over-one-action.md). It records why the chat's settings are live, as in Claude Code, why there is no ceiling, and why picking a model sets where notice turns go.
- **A security record** superseding [a chat's permission mode](../../../apps/desktop/docs/security/2026-12-16-a-chats-permission-mode.md), and updating [network is the user's switch](../../../apps/desktop/docs/security/2026-10-04-network-is-the-users-switch.md) for the removed stale-send refusal and [a new chat starts where its switch says](../../../apps/desktop/docs/security/2026-12-19-a-new-chat-starts-where-its-switch-says.md) for a create's network. It keeps the sandbox's stale-send refusal as [outside the sandbox is the user's choice](../../../apps/desktop/docs/security/2026-09-30-outside-the-sandbox-is-the-users-choice.md) records it. It records that picking a model, like a send, authorizes sending the chat to that model's provider. It names the tests that pin each acceptance case.
- **The security model**: KUBE-60 and its tests in `security-model/cluster-proxy.md`, and in `security-model/model-providers.md` that a notice turn goes to the provider of the chat's model, which only a selection in the picker sets.
- **The guides**: `local-server/internal/agent/CLAUDE.md` (the chat's mode deciding alone, notice turns on the chat's model), and in `apps/desktop/src/components/chat/CLAUDE.md` the mode button, the model picker and the removed refusals.
- **The schema's docs** for `chatSend`, `chatResend`, `chatPermissionModeSet`, `chatModelSet` and `Chat`.
- Delete this step's spec and its row in the README.
