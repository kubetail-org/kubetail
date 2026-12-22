# Give each chat its own settings, and each run the ones it started with

This sequence covers [issue #2723](https://github.com/kubetail-org/kubetail/issues/2723). Each step is one implementation PR into `wip/live-chat-settings`, built after the step before it has landed there.

The draft PR from `wip/live-chat-settings` into `main` shows the integrated change, is where the integrated review happens, and lands the sequence.

Steps 1 to 3 have landed on the branch.

| Step | Spec | Builds |
| --- | --- | --- |
| 4 | [The sandbox record](4-sandbox-capabilities.md) | The sandbox record as one stored value, with network its first capability. `is_network_enabled` and the `network` fields beside the switch go |
| 5 | [A run's settings](5-run-settings.md) | Each run's own permission mode and sandbox record, copied when it is created. A chat's change reaches no active run |
| 6 | [Run controls, the backend](6-run-controls.md) | The read of a chat's runs, the set of one active run's mode or sandbox, and the cancel of one run |
| 7 | [Cloud platforms and defaults](7-cloud-platforms-and-defaults.md) | Each cloud platform as a capability of the sandbox record, and every capability starting at its scope's default |

**The sequence ignores migration.** The app has no real users yet, so `0001_init.sql` changes in place, and no step converts or reads data in an older shape.

## Goal

A chat's settings are its own, set in its composer, and a run works under the settings it started with.

For example, a chat on `prod` is at **Manual**. The user asks the agent to roll out a change, and it starts a background subagent to watch the rollout. The user switches the chat to **Read-only**. The subagent keeps working at Manual, and the chat's next message runs Read-only. To hold the subagent to Read-only, or to stop it, the user acts on that run. Changing `prod`'s mode in Settings changes only the chats opened on `prod` after it.

## The model

**Each scope starts the one below it, and reaches nothing that exists.**

| Scope | Set in | Starts |
| --- | --- | --- |
| Every cluster, then a cluster | The Settings panel | A new chat |
| The chat | Its composer | The chat's next run |
| A run | The run's own set | Nothing: it is what works |

**A chat has three settings, set in its composer**:

- **sandbox**: on or off, with its capabilities: network, and each cloud platform its commands reach. Each is on or off, kept while the sandbox is off and applied in it;
- **permission mode**: `ReadOnly`, `Manual` or `Auto` (Read-only, Manual and Auto in the UI);
- **model**: a provider, a model and an effort.

**A run holds all three from its creation.** A send's, a resend's and a notice turn's run take the chat's mode and sandbox. A send's and a resend's run on the model the send names, and a notice turn's on the chat's. A subagent's takes its parent run's mode and sandbox.

**A run's mode and sandbox are read from its own record**: the mode at each action, the sandbox as each command is authorized. So a set on the run reaches its next action or command. A running command keeps the environment it started with: a process's sandbox is fixed when it starts. A run's model never changes.

**What stays live for every run**, because none is a setting of a chat:

- **Rules**: allow, ask and deny. A deny rule added mid-run refuses the next matching action.
- **Folder grants**, in each of their scopes.
- **Cloud accounts' modes**, which cap every run, and **each cloud platform's switch**, which stops the platform for every run.
- **The machine's network**: where a sandboxed command cannot be given the internet, none gets it.
- **The user's variables and the sandbox `PATH`**, at each command.

**A send proves no setting.** Its run takes the chat's mode and sandbox as its transaction reads them.

## After this sequence

- **The run controls' UI**: seeing a chat's active runs, and stopping or setting each ([Discussion #2722](https://github.com/orgs/kubetail-org/discussions/2722)). Step 6 is its backend. It is next.
- **Cloud accounts' modes and cloud platforms' switches.** Both still reach every run live from the Settings panel, unlike a cluster's mode and the sandbox defaults. Decide whether each should start chats and runs as the other settings do, and what then stops a platform everywhere at once.

The PR that lands the sequence moves these to `apps/desktop/docs/TODO.md`.

## Not in scope

- **A ceiling on a chat's mode**, until real users ask for one.
- **How a subagent picks its model.** The Agent tool's choice stays as it is.
