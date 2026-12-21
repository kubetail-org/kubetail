# Make each chat's settings live, like a Claude Code session

This sequence covers [issue #2723](https://github.com/kubetail-org/kubetail/issues/2723). Each step is one implementation PR into `wip/live-chat-settings`, built after the step before it has landed there. Each carries its own tests, passes CI on its own, and lands the docs its *When it lands* section lists.

A draft PR from `wip/live-chat-settings` into `main` opens once this README is accepted. It shows the integrated change as it grows, is where the integrated review happens, and lands the sequence once step 2 is done.

| Step | Spec | Builds |
| --- | --- | --- |
| 1 | [Make the chat's settings the session's](1-chat-settings.md) | Local-Server, and the webview change that keeps what the composer shows equal to what runs |
| 2 | [Let the composer set every setting](2-composer.md) | The composer and Settings |

## Goal

A chat's settings work like a Claude Code session's. The settings in the chat's composer are the chat's own, and every decision reads them live: a change reaches the running turn, its subagents and its background work at their next decision, as Shift+Tab and `/model` do in Claude Code. The modes in the Settings panel are defaults for new chats, as `defaultMode` in `settings.json` is for new sessions.

For example, a chat on `prod` is at **Manual**. The user asks the agent to roll out a change, and it starts a background subagent to watch the rollout. The user switches the chat to **Read-only**. The subagent's next write is refused. Changing `prod`'s mode in Settings instead changes only the chats opened on `prod` after it.

## The model every step builds on

**A chat has four settings, set in its composer**:

- **sandbox**: in or out;
- **network**: on or off, only in the sandbox;
- **permission mode**: `ReadOnly`, `Manual` or `Auto` (Read-only, Manual and Auto in the UI);
- **model**: a provider, a model and an effort.

**Each is the chat's session state, and each is read at its own moment**:

- **The permission mode** is read at each action, as today, by the running turn, its subagents and its background work.
- **Network** is read as each command starts, as today. A background command's process keeps the network it started with: a process's sandbox is fixed when it starts.
- **The sandbox** takes effect from the chat's next turn, as today: a turn's tools and the context the model is told are built for one side of the sandbox.
- **The model** is read as each turn starts: a send runs on the model its composer shows, and a notice turn on the chat's model when a background task ends. Picking a model is the chat's `/model`: the next notice turn goes to that model's provider without a send.

**The Settings panel's cluster modes are defaults for new chats.** "Every cluster" and each cluster's mode decide what a new chat starts with. They never reach an existing chat. There is no ceiling: a chat can run under a mode looser than its cluster's default.

**What stays live in the Settings panel**, as today, because it is not a default:

- **Rules**: allow, ask and deny. A deny rule added mid-turn refuses the next matching action.
- **Cloud accounts' modes**, which keep capping every chat.

**A send proves only the sandbox it saw.** A mode or network change made in another window reaches the chat anyway, so those two stale-setting refusals go. The sandbox is fixed for a turn, so a send still names the sandbox its sender saw, and one that differs is refused (`KUBETAIL_CHAT_SANDBOX_CHANGED`), as today.

## Not in scope

- **Seeing and managing running subagents and background tasks.** That is [Discussion #2722](https://github.com/orgs/kubetail-org/discussions/2722).
- **A ceiling on a chat's mode**, until real users ask for one.
- **Cloud accounts' modes.** They keep capping a chat per account.
- **How a subagent picks its model.** The Agent tool's choice stays as it is.
- **A sandbox switch that reaches a running turn.**
- **The per-message overrides** `networkThisTurn` and `sandboxDisabledThisTurn`, which stay as they are.
