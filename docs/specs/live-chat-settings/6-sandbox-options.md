# Step 6: Give the sandbox its options

## Goal

A sandbox record has a set of options: network, and each cloud platform its commands reach as the user. The composer sets each one for the chat, Settings says where each starts for new chats, for every cluster or for one, and a run takes its chat's as it takes the rest of the record. It builds on steps 4 and 5. The model it builds is in the [README](README.md).

Today network is a column of the chat and of the run, and always starts off. A cloud platform has one switch for the whole app, so a chat cannot leave `aws` out, and no cluster can start its chats without it.

## The rule

**Each option follows the [README's model](README.md#the-model)**, and a run's option decides what its next sandboxed command gets.

**Two limits stay live and cap every run**, since neither is a default:

- **The machine's network.** Where a sandboxed command cannot be given the internet, none gets it.
- **A cloud platform's switch in Settings** (`sandboxCloudAccessSet`). Off, no run's command reaches the platform, a running one's next request included. It is how the user stops a platform everywhere at once. The README lists this switch to revisit.

So a sandboxed command has an option when its run's option is on and its limit allows it.

## Design

### The options

```graphql
"An option of a chat's sandbox: what its sandboxed commands get beyond the sandbox itself."
enum SandboxOption {
  "The internet."
  Network
  AWS
  GitHub
  GCP
  Azure
}
```

A cloud platform's option is named as its `PermissionTarget` is. A build offers `Network` and the platforms it has (`sandboxCloudAccessGet`).

### The record

The chat and the run share it: `Chat.sandbox` and `ChatRun.sandbox`.

```graphql
type ChatSandbox {
  enabled: Boolean!
  "The options that are on, in the enum's order. They apply only in the sandbox."
  options: [SandboxOption!]!
}

input ChatSandboxInput { enabled: Boolean!, options: [SandboxOption!]! }
input ChatSandboxPatch { enabled: Boolean, options: [SandboxOptionInput!] }
input SandboxOptionInput { option: SandboxOption!, enabled: Boolean! }
```

- `ChatSandbox.network`, `ChatSandboxInput.network` and `ChatSandboxPatch.network` go. Network is `options` holding `Network`.
- `chatSandboxSet` and `chatRunSandboxSet` write the options their patch names and leave the rest, in one transaction; the chat's moves its `revision` once. A patch naming one option twice is refused.
- A create names the record whole, as today: the options it lists are on and every other is off.
- **Local-Server refuses only what it cannot do**, with `KUBETAIL_VALIDATION_ERROR`: `Network` on where network is unavailable, as today, and an option the build lacks. A platform whose Settings switch is off is stored on: the limit holds it, and it applies when the switch comes back.

**Storage.** `chats.is_network_enabled` and `agent_runs.is_network_enabled` go. A row is an option that is on, in a table for each owner:

```sql
CREATE TABLE chat_sandbox_options (
  chat_id TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
  option  TEXT NOT NULL CHECK (option <> ''),
  PRIMARY KEY (chat_id, option)
) STRICT, WITHOUT ROWID;
```

`agent_run_sandbox_options` is the same over `run_id`, which references `agent_runs(id)`.

- `option` is spelled as the enum is. The schema enumerates none: an option the build cannot use reads as off.
- **A run's rows are written with the run**, copied from its chat's or its parent run's in the transaction that inserts it. A monitor's run has none.
- **One statement reads a run with its options**, so the gate's read stays one read, and one reads a chat with its.
- **`Chat` stays comparable by value**, as the chat watch needs: the Go record holds one bool per option, as `settings.CloudPlatformSwitches` does, never a slice.

### An option sleeps outside the sandbox

Step 3's rule holds for every option, on a chat and on a run: leaving the sandbox leaves the rows as they are, and coming back applies them unasked. A set of a run's option moves no `sandbox_generation` and withdraws no waiting command.

### The gate and the run

- **The gate's one read of the run takes the options with the switch.** The approval holds the network, as today, and the platforms the run has on.
- **The run mounts the platforms its approval names whose Settings switch is on** as the run is made. Today it mounts every platform whose switch is on.
- **An authorized command keeps what it was authorized with.** A platform turned off on the run stays mounted for a command already running. Its Settings switch still stops its next request, as today.
- To a command, a platform its run has off looks as one whose Settings switch is off looks today.
- A monitor's and the Sandbox console's runs mount no platform, as today. A command's own request for network still asks when its run's `Network` is off.

### The model is told

The `## Sandbox` section's `network` and `cloud` keys say what the run's sandboxed commands get: each option on in the run and allowed by its limit. The section goes again before the run's next model call when it changed, as step 3 built.

### The defaults

Each option's default is a `settings` entry a cluster can override, as `sandbox.disabled` is. Its key is `sandbox.default.<option>`, the option in lowercase as in `sandbox.aws.enabled`.

With no row, `Network` is off and each cloud platform is on, as every chat has it today. A value Kubetail cannot use reads as off.

```graphql
type SandboxDefault {
  sandboxDisabled: Boolean!
  clusterOverride: Boolean!
  "One per option the build has, in the enum's order."
  options: [SandboxOptionDefault!]!
}

"Where an option starts in a new chat, in one scope."
type SandboxOptionDefault {
  option: SandboxOption!
  "The cluster's own value, else every cluster's, else the option's default."
  enabled: Boolean!
  "Whether the cluster has a value of its own; `false` for every cluster."
  clusterOverride: Boolean!
}
```

- `sandboxOptionDefaultSet(clusterID: ClusterID, option: SandboxOption!, enabled: Boolean!): SandboxDefault!` writes one scope's value; a null `clusterID` is every cluster.
- `sandboxOptionDefaultReset(clusterID: ClusterID!, option: SandboxOption!, enabled: Boolean!): SandboxDefault!` takes a cluster back to every cluster's. `enabled` is the value the caller saw it would land on; a reset that lands elsewhere is refused with `KUBETAIL_CONFLICT`, as `sandboxDefaultReset` is, since the caller confirmed for another value.
- Both are refused as `sandboxDefaultSet` is, and for an option the build lacks. `Network` on is stored where network is unavailable: it is a default, and the composer starts it off there.
- **The chat service reads no default**, as today. The new-chat composer starts from `sandboxDefaultStateWatch`, with `Network` off where the machine has none, and its create names the options.

### Read contracts

No contract changes.

- `Chat.sandbox.options` is an item field of the chat list's collection watch, `chatCollectionWatch` (a subscription), read in the webview through `useChats`.
- `ChatRun.sandbox.options` is an item field of `chatRunCollectionWatch`, a collection watch (a subscription), which no surface reads yet.
- `SandboxDefault.options` is part of the value of the state watch `sandboxDefaultStateWatch` (a subscription), read through `useSandboxDefault`.
- A platform's Settings switch is the Get `sandboxCloudAccessGet` (a query), read through `useSandboxCloudAccess`, which the popover now reads too. The hook gains the platforms that are off, which it drops today. The machine's network is the Get `sandboxStateGet`, read through `useSandbox`, as today.

### The composer

**The sandbox popover lists the options under its switch**: Network, as step 3 drew it, then a row per cloud platform the build has, named by `CLOUD_PLATFORM_NAMES`.

| State | An option's row |
| --- | --- |
| In the sandbox | Set at once. It starts with the chat's next run, as the switch does. |
| Outside | Drawn with its stored value, disabled, under "Applies when the sandbox is on." |
| Its limit refuses it | On is disabled and the row says why: the machine's words for network, "Off in Settings › Sandbox" for a platform. A stored on still turns off. |
| A held send | Disabled, as the sandbox switch is. |

- Turning Network on confirms, as today. A platform's row sets at once either way: what a command sends a platform is still decided by the permission mode, the account's mode and the rules.
- The trigger's badge does not change. It says the side and the network; platforms are in the popover.

### Settings

**Settings › Sandbox says where each option starts**, beside where the sandbox switch starts: every cluster's with the status card's switch, and one cluster's in *New chats on a cluster*, each with a reset where the cluster has a value of its own.

- Turning Network on in either scope, or a reset that would, confirms in a `Dialog`: today's network words, then that every new chat in the scope starts with network on.
- No surface draws a cloud platform's switch yet, and this step does not: `apps/desktop/docs/TODO.md` plans it. That entry gains a line for the switch to say: off, no run reaches the platform, whatever its option says.

### The webview's state

- **`useChatSandboxSwitch` stays one switch over a patch.** A press of one option while another's set is out merges into the next, by option.
- **A new chat's outbox entry holds its `sandbox` record with `options`**, which start at its cluster's default from `useSandboxDefault`. Send waits for the default and while a change of it is in flight, as today.
- A held send keeps the record it named.

## Not in scope

- **Folder grants.** They already have the three scopes in `folder_grants`, joined live at each command, since a grant only adds. They stay there, and `ChatGrants` lists them.
- **`SandboxDefault.sandboxDisabled`.** It keeps its name and its mutations.
- **A call's platforms on its row.** `tool_calls` keeps `is_sandboxed` and `network`; what a command sent a platform is already the call's sandbox actions.
- **A history of a chat's setting changes.**
- **Cloud accounts' modes**, which keep capping a chat per account.
- **Tools that are not sandbox options**: the tools a chat is offered stay in Settings › Tools.

## Tasks

1. **Planned.** Local-Server: `SandboxOption`, both options tables, and `ChatSandbox.options` on a create, a run's insert and both sets, with network read from it; the `is_network_enabled` columns and the `network` fields removed; `make generate-desktop`, and the webview's use of `network` moved to `options`.
2. **Planned.** Local-Server: a platform as an option: the session's read, the approval, the run's mounts, and the `## Sandbox` section.
3. **Planned.** Local-Server: the defaults: the `settings` entries, `SandboxDefault.options` and the two mutations; `make generate-desktop`.
4. **Planned.** The webview's state: the switch's patch, the outbox entry's record and its start from the defaults.
5. **Planned.** The composer: the popover's option rows.
6. **Planned.** Settings: the options' defaults in each scope, and the confirm.

## Acceptance cases

Each is a test named for its property, in Local-Server unless it says the webview.

**The options**

- **A run reaches only the platforms it has on.** A sandboxed command of a run with `AWS` off mounts no AWS route while AWS's Settings switch is on, and a run with it on mounts it.
- **A run starts with its chat's options, and a subagent with its parent run's.** A chat's change of an option reaches no run in progress.
- **A set on a run reaches its next command**, turning a platform off or on, and that run alone.
- **An authorized command keeps its platforms.** A running command keeps a platform its run turned off, and has none its run turned on since.
- **An option sleeps outside.** A run with `Network` and `AWS` on leaves the sandbox: both rows stay. Back in, its next command has both with no further set. A chat keeps its rows the same way.
- **A set of an option withdraws nothing** and moves no generation.
- **One set, one revision.** A patch naming `enabled` and two options writes all three and moves `revision` once. A patch naming one option twice is refused.
- **A patch leaves the other options alone.** Two sets naming different options both hold, in either order.
- **A create stores its record.** The options it lists are on, every other is off, and one naming an option the build lacks is refused.
- **Network on is refused where it is unavailable**, on a set and on a create; off is accepted.
- **An unreadable option row is off.** A row spelling no option of the build gives its chat nothing.
- **A chat is deleted with its options and its runs'**, by the one `DELETE`.

**The limits**

- **A platform off in Settings reaches no run**, one with its option on included, and stops a running command's next request.
- **An option is kept while the limit holds it.** A set of `AWS` on is stored while AWS's Settings switch is off, and the run's next command reaches AWS once the switch is back on.
- **Network on where it has become unavailable gives none.**
- **A monitor's and the Sandbox console's runs mount no platform**, whatever any chat's options say.

**The model is told**

- **The section says what the run gets.** Its `cloud` key names the platforms on in the run and in Settings, and its `network` key follows the run's `Network` and the machine.
- **A set of a run's option reaches its next model call**. With no change, the section is not sent again.

**The defaults**

- **A cluster's value wins, then every cluster's, then the option's default**: network off, each platform on.
- **A default reaches no chat that exists.** A chat keeps its options after every scope's default changes.
- **A reset that lands elsewhere is refused** with `KUBETAIL_CONFLICT` and writes nothing.
- **A stored default Kubetail cannot use is off.**
- **An option the build lacks is refused**, on a set and on a reset.

**The composer** (webview)

- **The popover lists the build's options**, Network first, and sets each.
- **Network on confirms and a platform sets at once.**
- **Outside, each row is shown and held**, and coming back in lets it be set.
- **A platform off in Settings cannot be turned on**, its row says why, and a stored on turns off.
- **Presses merge by option.** Two options pressed while a set is out end with both set, and Send is held until both are answered.
- **A new chat starts at its cluster's defaults**, and its create names the options the popover shows, a change made before the first send included.
- **A default of Network on starts off where network is unavailable**, and the first send is accepted.
- **A new chat's options stay with its cluster.** Switching cluster draws the other cluster's defaults.

**Settings** (webview)

- **Each scope draws each option's default**, and a cluster with a value of its own offers its reset.
- **Network on confirms in each scope**, a reset that would land on it included, and off does not.

## When it lands

- **A desktop ADR**, *A sandbox's options start at their scope's default*. It records why the wider scopes are defaults and not live layers, why two limits stay live, and why the options are rows. It amends:
  - [a chat's sandbox is one live record](../../../apps/desktop/docs/adr/2026-12-22-a-chats-sandbox-is-one-live-record-and-its-options-sleep-outside-it.md): `network` as a field of the record;
  - [network is the user's switch](../../../apps/desktop/docs/adr/2026-10-04-network-is-the-users-switch.md): a new chat's network always off;
  - [a new chat starts where its switch says](../../../apps/desktop/docs/adr/2026-12-19-a-new-chat-starts-where-its-switch-says.md): the options beside the switch.
- **A security record** for the same, updating [cloud platforms are on by default](../../../apps/desktop/docs/security/2026-11-18-cloud-platforms-are-on-by-default.md), [a chat's sandbox is one live record](../../../apps/desktop/docs/security/2026-12-22-a-chats-sandbox-is-one-live-record.md) and [network is the user's switch](../../../apps/desktop/docs/security/2026-10-04-network-is-the-users-switch.md). It states the rule, the two limits and what a default can start, and names the tests that pin each acceptance case.
- **The security model**: in `security-model/cloud-platforms.md`, CLOUD-1 for the run's option under the switch and CLOUD-3 for the command that keeps a platform its run turned off; in `security-model/sandbox-network.md`, NET-3 for network as an option and its default; `security-model/not-protected.md` follows both.
- **The guides**: `local-server/internal/agent/CLAUDE.md` (the options' tables, the copy into a run, the one read, the section), `local-server/internal/tools/CLAUDE.md` (the run mounts what its approval names), `apps/desktop/src/components/chat/CLAUDE.md` (the popover's rows, the switch's patch, the outbox entry's start) and `apps/desktop/src/components/settings/CLAUDE.md` (the options' defaults).
- **`apps/desktop/docs/persisted-data.md`** for the tables, the removed columns and the `settings` keys, and the schema's docs for `SandboxOption`, `ChatSandbox`, `SandboxDefault` and the mutations.
- **`apps/desktop/docs/TODO.md`**: the new line of *Draw each cloud platform's switch in Settings*.
- **The prompts' goldens** (`make generate-local-server-prompts`), for the Sandbox section.
