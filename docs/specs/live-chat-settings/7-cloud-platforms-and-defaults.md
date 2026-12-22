# Step 7: Make each cloud platform a sandbox capability, and give every capability a default

## Goal

Each cloud platform a sandboxed command reaches as the user is a capability of the sandbox record, beside network. The composer sets each one for the chat, Settings says where each capability starts for new chats, for every cluster or for one, and a run takes its chat's as it takes the rest of the record. It builds on steps 4 to 6. The model it builds is in the [README](README.md).

Today network is the record's one capability, and always starts off. A cloud platform has one switch for the whole app, so a chat cannot leave `aws` out, and no cluster can start its chats without it.

## The rule

**Each capability follows the [README's model](README.md#the-model)**, and a run's capability decides what its next sandboxed command gets.

**Two limits stay live and cap every run**, since neither is a default:

- **The machine's network.** Where a sandboxed command cannot be given the internet, none gets it.
- **A cloud platform's switch in Settings** (`sandboxCloudAccessSet`). Off, no run's command reaches the platform, a running one's next request included. It is how the user stops a platform everywhere at once. The README lists this switch to revisit.

So a sandboxed command has a capability when its run's capability is on and its limit allows it.

## Design

### The record

```graphql
type SandboxCapabilities {
  network: Boolean!
  "Each cloud platform is null where the build has none."
  aws: Boolean
  github: Boolean
  gcp: Boolean
  azure: Boolean
}
```

`SandboxCapabilitiesInput` and `SandboxCapabilitiesPatch` gain the same four, each nullable.

- **A platform's field is its `PermissionTarget` in lowercase**, and so is its key in the stored record. `github` is `git` and `gh` both.
- **A platform is declared, stored, set and copied into a run as network is.** Its default is on, as every chat has it today, so a chat or run whose record lacks its key reaches it, and the record's `schemaVersion` stays 1.
- **A create's platform left out is off.**
- **Local-Server refuses only what it cannot do**, with `KUBETAIL_VALIDATION_ERROR`: `network: true` where network is unavailable, as today, and a platform the build lacks. A platform whose Settings switch is off is stored on: the limit holds it, and it applies when the switch comes back.

### A capability sleeps outside the sandbox

Step 3's rule holds for every capability, on a chat and on a run: leaving the sandbox leaves the capabilities as they are, and coming back applies them unasked. A set of a platform withdraws no waiting command, as a set of network does not.

### The gate and the run

- **The approval names the run's platforms.** It holds the network, as today, and the platforms the run has on.
- **The run mounts the platforms its approval names whose Settings switch is on** as the run is made. Today it mounts every platform whose switch is on.
- **A command's platforms are fixed when its approval is built**, as the gate reads the run's record. A platform turned off on the run stays mounted for a command already running. A command waiting on the user keeps the platforms its approval names too, and runs with them once approved: a set of a capability withdraws nothing. Its Settings switch still stops either's next request, as today.
- To a command, a platform its run has off looks as one whose Settings switch is off looks today.
- A monitor's and the Sandbox console's runs mount no platform, as today. A command's own request for network still asks when its run's network is off.

### The model is told

The `## Sandbox` section's `network` and `cloud` keys say what the run's sandboxed commands get: each capability on in the run and allowed by its limit. The section goes again before the run's next model call when it changed, as step 3 built.

### The defaults

The sandbox switch's default and each capability's are `settings` entries a cluster can override. The switch's key is `sandbox.default.enabled`, in place of `sandbox.disabled`, and a capability's is `sandbox.default.capabilities.<key>`, with the capability's own key.

With no `settings` row, a scope has the declared default: the sandbox on, network off and each cloud platform on. A value Kubetail cannot use reads as the confined one: the sandbox on, a capability off.

```graphql
"Where a new chat's sandbox starts, in one scope."
type SandboxDefault {
  "Always `true` on a machine with no sandbox."
  enabled: SettingDefault!
  capabilities: SandboxCapabilityDefaults!
}

type SandboxCapabilityDefaults {
  network: SettingDefault!
  "Each cloud platform is null where the build has none."
  aws: SettingDefault
  github: SettingDefault
  gcp: SettingDefault
  azure: SettingDefault
}

"A setting's value in one scope, and the scope it comes from."
type SettingDefault {
  value: Boolean!
  source: SettingSource!
}

enum SettingSource {
  "The cluster's own value."
  Cluster
  "Every cluster's value."
  Global
  "The value Kubetail declares, with no `settings` row."
  BuiltIn
}

"The value each named default lands on once its cluster's own is cleared, as the caller saw it."
input SandboxDefaultExpected { enabled: Boolean, capabilities: SandboxCapabilitiesExpected }
input SandboxCapabilitiesExpected { network: Boolean, aws: Boolean, github: Boolean, gcp: Boolean, azure: Boolean }
```

- **`SandboxDefault` has one shape for every default**, as `PermissionAccountMode` pairs a mode with its `source`. `sandboxDisabled` becomes `enabled.value`, with its sense turned, and each `clusterOverride` becomes a `source` of `Cluster`.
- `sandboxDefaultSet(clusterID: ClusterID, patch: SandboxSettingsPatch!): SandboxDefault!` writes one scope's value of each default the patch names; a null `clusterID` is every cluster. It takes the patch in place of `sandboxDisabled`.
- `sandboxDefaultClear(clusterID: ClusterID!, expected: SandboxDefaultExpected!): SandboxDefault!` takes a cluster back to every cluster's, for each default `expected` names, as `permissionModeClear` takes an account back to its target's. It replaces `sandboxDefaultReset`. Each value is what the caller saw it would land on; a clear that lands elsewhere is refused with `KUBETAIL_CONFLICT` and writes nothing, since the caller confirmed for another value.
- Both are refused as `sandboxDefaultSet` is today, for a patch or an `expected` naming none, and for a platform the build lacks. `network: true` is stored where network is unavailable: it is a default, and the composer starts it off there.
- **The chat service reads no default**, as today. The new-chat composer starts from `sandboxDefaultStateWatch`, with network off where the machine has none, and its create names the capabilities.

### Read contracts

One read changes its contract; the rest gain fields.

**A platform's Settings switch becomes a state watch.** Today it is the Get `sandboxCloudAccessGet`, which the Settings panel asks again each time it opens. The composer's popover now draws the switch as a limit, and another window can move it, so the value changes without its reader acting: a query alone no longer fits. It is family State, kind value: the whole list of platforms and their switches.

| Surface | The read |
| --- | --- |
| Go | The settings service's `WatchSandboxCloudAccessState` |
| GraphQL | `sandboxCloudAccessStateWatch: [CloudAccess!]!`, with `CloudAccess.on` named `enabled`, described "A state watch of one row per cloud platform this build has…" |
| The webview | `SandboxCloudAccessStateWatch`, folded by `stateWatchReducer(select, { hold: false })` in `useSandboxCloudAccess`, which also gains the platforms that are off |

- **The first frame is the whole list, sent at once**, and each write of a switch sends it again. A read that fails ends the watch with its error.
- **`sandboxCloudAccessGet` is removed**: the watch leaves it no caller. `sandboxCloudAccessSet(target: PermissionTarget!, enabled: Boolean!)` takes `enabled` for `on`, and returns the list as the watch then delivers it.
- **The read is not held through a reconnect**, as `useSandboxDefault`'s is not: a stale switch would offer a platform the user turned off.

**The reads that gain fields**, each keeping its contract:

| Read | Family, kind | Go | GraphQL | The webview |
| --- | --- | --- | --- | --- |
| A chat's `sandbox.capabilities` | Collection, items, a subscription | `WatchCollection` | `chatCollectionWatch` | `useChats` |
| A run's `sandbox.capabilities` | Collection, items, a subscription | `WatchRunCollection` | `chatRunCollectionWatch` | None yet |
| `SandboxDefault`, in its new shape | State, value, a subscription | The settings service's watch of the sandbox default | `sandboxDefaultStateWatch` | `useSandboxDefault` |

- **Each collection item stays whole**: a platform's field is nullable, and none has a resolver that can fail.
- **`SandboxDefault` stays one whole value.** A frame carries the switch's default and every capability's in the scope, and each mutation returns the value the watch then delivers.
- **The machine's network stays the Get `sandboxStateGet`**, read through `useSandbox`: it is fixed for the life of Local-Server, so nothing changes it under its reader.

### The composer

**The sandbox popover lists the capabilities under its switch**: Network, as it is drawn today, then a row per cloud platform the build has, in `CLOUD_PLATFORM_NAMES`' order and by its names.

| State | A capability's row |
| --- | --- |
| In the sandbox | Set at once. It starts with the chat's next run, as the switch does. |
| Outside | Drawn with its stored value, disabled, under "Applies when the sandbox is on." |
| Its limit refuses it | On is disabled and the row says why: the machine's words for network, "Off in Settings › Sandbox" for a platform. A stored on still turns off. |
| A held send | Disabled, as the sandbox switch is. |

- Turning Network on confirms, as today. A platform's row sets at once either way: what a command sends a platform is still decided by the permission mode, the account's mode and the rules.
- The trigger's badge does not change. It says the side and the network; platforms are in the popover.

### Settings

**Settings › Sandbox says where each capability starts**, beside where the sandbox switch starts: every cluster's with the status card's switch, and one cluster's in *New chats on a cluster*, each with a reset where its `source` is `Cluster`.

- Turning Network on in either scope, or a clear that would, confirms in a `Dialog`: today's network words, then that every new chat in the scope starts with network on.
- No surface draws a cloud platform's switch yet, and this step does not: `apps/desktop/docs/TODO.md` plans it. That entry gains a line for the switch to say: off, no run reaches the platform, whatever its capability says.

### The webview's state

- **`useChatSandboxSwitch` stays one switch over a patch.** A press of one capability while another's set is out merges into the next, by field.
- **A new chat's outbox entry merges the same way.** A change before the first send replaces one capability and keeps the rest; a shallow merge of the record would drop them.
- **A new chat's capabilities start at its cluster's default** from `useSandboxDefault`. Send waits for the default and while a change of it is in flight, as today.
- A held send keeps the record it named.

## Not in scope

- **Folder grants.** They already have the three scopes in `folder_grants`, joined live at each command, since a grant only adds. They stay there, and `ChatGrants` lists them.
- **A call's platforms on its row.** `tool_calls` keeps `is_sandboxed` and `network`; what a command sent a platform is already the call's sandbox actions.
- **A history of a chat's setting changes.**
- **Cloud accounts' modes**, which keep capping a chat per account.
- **Tools that are not sandbox capabilities**: the tools a chat is offered stay in Settings › Tools.

## Tasks

1. **Planned.** Local-Server: a platform as a capability: its fields and declarations, the approval, the run's mounts, and the `## Sandbox` section; `make generate-desktop`.
2. **Planned.** The wire and the webview together, as step 4's tasks say: the defaults: the `settings` entries, `SandboxDefault` in its new shape, `sandboxDefaultSet` over a patch and `sandboxDefaultClear`; `sandboxCloudAccessStateWatch` in place of the Get, and `enabled` for `on`; `make generate-desktop`; the webview's documents, `useSandboxDefault` over the new shape and `useSandboxCloudAccess` over the watch, with Settings' switch and reset on the new mutations.
3. **Planned.** The webview's state: presses merged by field, in the switch and in a new chat's outbox entry, and a new chat's start from the defaults.
4. **Planned.** The composer: the popover's platform rows.
5. **Planned.** Settings: the capabilities' defaults in each scope, and the confirm.

## Acceptance cases

Each is a test named for its property, in Local-Server unless it says the webview.

**The capabilities**

- **A run reaches only the platforms it has on.** A sandboxed command of a run with `aws` off mounts no AWS route while AWS's Settings switch is on, and a run with it on mounts it.
- **A run starts with its chat's capabilities, and a subagent with its parent run's.** A chat's change of a capability reaches no active run.
- **A set on a run reaches its next command**, turning a platform off or on, and that run alone.
- **An authorized command keeps its platforms.** A running command keeps a platform its run turned off, and has none its run turned on since.
- **A waiting command keeps its platforms.** A command asks for network with `aws` on, the run's `aws` is turned off, and the user approves: it mounts AWS, and the run's next command does not.
- **A capability sleeps outside.** A run with `network` and `aws` on leaves the sandbox: both stay on. Back in, its next command has both with no further set. A chat keeps its own the same way.
- **A set of a capability withdraws nothing.**
- **One set, one revision.** A patch naming `enabled` and two capabilities writes all three and moves `revision` once.
- **A patch leaves the other capabilities alone.** Two sets naming different capabilities both hold, in either order.
- **A create stores its platforms**, a key for each: on where it says, off where it leaves one out. One naming a platform the build lacks is refused, as a set naming it is.
- **A chat or run whose record lacks a platform's key reaches it**, under its Settings switch.
- **A record of an unknown `schemaVersion` reaches no platform.** With no `schemaVersion`, and with one past the build's, a chat's and a run's command mounts none, with every Settings switch on.
- **The three fallbacks differ, and each is pinned**: a version 1 record lacking a platform's key has it on, a create leaving it out stores it off, and an unknown version has every one off.

**The limits**

- **A platform off in Settings reaches no run**, one with its capability on included, and stops a running command's next request.
- **A capability is kept while the limit holds it.** A set of `aws` on is stored while AWS's Settings switch is off, and the run's next command reaches AWS once the switch is back on.
- **Network on where it has become unavailable gives none.**
- **The switches' watch sends the whole list first, then again on each write.** A failed read ends it with an error, and the set returns the list the watch then delivers.
- **A switch moved in another window reaches the popover** (webview), with no reopening, and nothing is drawn from a held list through a reconnect.
- **A monitor's and the Sandbox console's runs mount no platform**, whatever any chat's capabilities say.

**The model is told**

- **The section says what the run gets.** Its `cloud` key names the platforms on in the run and in Settings, and its `network` key follows the run's network and the machine.
- **A set of a run's capability reaches its next model call**. With no change, the section is not sent again.

**The defaults**

- **A cluster's value wins, then every cluster's, then the capability's default**: network off, each platform on.
- **A default reaches no chat that exists.** A chat keeps its capabilities after every scope's default changes.
- **A clear that lands elsewhere is refused** with `KUBETAIL_CONFLICT` and writes nothing, the capabilities that would have landed included.
- **A stored default Kubetail cannot use is the confined one**: the sandbox on, a capability off.
- **Each default says its source**: `Cluster` with a value of the cluster's own, else `Global` with every cluster's, else `BuiltIn`; every cluster's scope never says `Cluster`.
- **One set writes the switch's default and a capability's**, and one frame carries both.
- **A platform the build lacks is refused**, on a set and on a clear.

**The composer** (webview)

- **The popover lists the build's capabilities**, Network first, and sets each.
- **Network on confirms and a platform sets at once.**
- **Outside, each row is shown and held**, and coming back in lets it be set.
- **A platform off in Settings cannot be turned on**, its row says why, and a stored on turns off.
- **Presses merge by field.** Two capabilities pressed while a set is out end with both set, and Send is held until both are answered.
- **A new chat's changes merge by field.** Two capabilities changed one after the other before the first send both reach the create, with the third as its default left it.
- **A new chat starts at its cluster's defaults**, and its create names the capabilities the popover shows, a change made before the first send included.
- **A default of Network on starts off where network is unavailable**, and the first send is accepted.
- **A new chat's capabilities stay with its cluster.** Switching cluster draws the other cluster's defaults.

**Settings** (webview)

- **Each scope draws each capability's default**, and a cluster with a value of its own offers its reset.
- **Network on confirms in each scope**, a reset that would land on it included, and off does not.

## When it lands

- **A desktop ADR**, *A sandbox's capabilities start at their scope's default*. It records why the wider scopes are defaults and not live layers, and why two limits stay live. It amends:
  - [network is the user's switch](../../../apps/desktop/docs/adr/2026-10-04-network-is-the-users-switch.md): a new chat's network always off;
  - [a new chat starts where its switch says](../../../apps/desktop/docs/adr/2026-12-19-a-new-chat-starts-where-its-switch-says.md): the capabilities beside the switch.
- **A security record** for the same, updating [cloud platforms are on by default](../../../apps/desktop/docs/security/2026-11-18-cloud-platforms-are-on-by-default.md), [a chat's sandbox is one live record](../../../apps/desktop/docs/security/2026-12-22-a-chats-sandbox-is-one-live-record.md) and [network is the user's switch](../../../apps/desktop/docs/security/2026-10-04-network-is-the-users-switch.md). It states the rule, the two limits and what a default can start, and names the tests that pin each acceptance case.
- **The security model**: in `security-model/cloud-platforms.md`, CLOUD-1 for the run's capability under the switch and CLOUD-3 for the command that keeps a platform its run turned off; in `security-model/sandbox-network.md`, NET-3 for network as a capability and its default; `security-model/not-protected.md` follows both.
- **The guides**: `local-server/internal/agent/CLAUDE.md` (a platform as a capability, the approval, the section), `local-server/internal/tools/CLAUDE.md` (the run mounts what its approval names), `apps/desktop/src/components/chat/CLAUDE.md` (the popover's rows, the switch's patch, the outbox entry's start) and `apps/desktop/src/components/settings/CLAUDE.md` (the capabilities' defaults).
- **`apps/desktop/docs/persisted-data.md`** for the platforms' keys in `sandbox_json` and the `settings` keys, and the schema's docs for `SandboxCapabilities`, `SandboxDefault`, `sandboxCloudAccessStateWatch` and the mutations.
- **`apps/desktop/docs/TODO.md`**: the new line of *Draw each cloud platform's switch in Settings*.
- **The prompts' goldens** (`make generate-local-server-prompts`), for the Sandbox section.
