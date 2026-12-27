# Security record — a sandbox's capabilities start at their scope's default, 22 December 2026

**Subject:** each cloud platform is a capability of a chat's and a run's sandbox record, beside
network, and a new chat starts each capability at its cluster's default. It updates [cloud platforms
are on by default](2026-11-18-cloud-platforms-are-on-by-default.md), [a chat's sandbox is one live
record](2026-12-22-a-chats-sandbox-is-one-live-record.md) and [network is the user's
switch](2026-10-04-network-is-the-users-switch.md). The decision is [ADR: a sandbox's capabilities
start at their scope's default](../adr/2026-12-22-a-sandboxs-capabilities-start-at-their-scopes-default.md).
The living model is [security-model.md](../security-model.md) (CLOUD-1, CLOUD-3, NET-3).

## The rule

**A sandboxed command has a capability when its run's record has it on and its limit allows it.**
The two limits are live: the machine's network, and each platform's switch in Settings.

- **A run mounts only the platforms its approval names whose switch is on**
  (`TestACommandKeepsThePlatformsItsApprovalRead`, `TestACloudPlatformThatIsOffHasNoRoute`), and the
  approval reads the run's record as it is then (`TestARunsSessionReadsItsSandboxLive`).
- **A run starts with its chat's capabilities, a subagent with its parent run's**, and a chat's
  change reaches no active run (`TestTheNextRunStartsWithTheChatsSettings`,
  `TestASubagentStartsWithItsParentRunsSettings`, `TestAChatsChangeReachesNoActiveRun`).
- **A command keeps the platforms it was authorized with**, one waiting on the user included, and a
  set of a capability withdraws nothing (`TestACommandKeepsThePlatformsItsApprovalRead`,
  `TestWhatASetDoesNotWithdraw`). The switch in Settings still stops its next request
  (`TestSwitchingACloudPlatformOffClosesItsRoute`).
- **A monitor's runs and the Sandbox console's mount no platform** (`TestAMonitorHasNoPlatform`,
  `TestTheProbeHasNoPlatform`, `TestAMonitorRunsSettingsAreTheNarrowest`).

## The record

- **Three fallbacks differ.** A record that lacks a platform's key has it on, one with no
  `schemaVersion` or an unknown one has every capability off (`TestAnyStoredSandboxRecordReadsWhole`,
  `TestAnUnusableSandboxRecordConfinesTheCommand`), and a create that leaves one out stores it off
  (`TestSend_CreateStoresItsSandbox`).
- **A platform the build lacks is refused**, on a create, a set and a default
  (`TestSetSandbox_RefusesWhatTheMachineCannotDo`, `TestSend_CreateRefusesItsSandbox`,
  `TestSandboxDefaultsSetRefusals`).
- **A patch leaves the capabilities it does not name** (`TestSetSandbox_SetsEachCapabilityAlone`), and
  one its switch holds is stored (`TestSetSandbox_KeepsAPlatformItsSwitchHolds`).

## What a default can start

- **A default reaches no chat that exists.** Local-Server reads none for a chat: the composer does,
  and its create names what it shows (`composer.test.tsx`, `chat-pane.test.tsx`).
- **Network on as a default confirms**, a clear that would land on it included: every new chat in the
  scope starts with it, with no dialog of its own (`sandbox-new-chats.test.tsx`). A clear that would
  land elsewhere than the user saw is refused and writes nothing
  (`TestASandboxDefaultsClearThatLandsElsewhereIsRefused`).
- **A stored default Kubetail cannot use is the confined one**: in the sandbox, the capability off
  (`TestASandboxDefaultKubetailCannotUseIsConfined`).
- **Where the machine has no network a new chat starts with it off** (`composer.test.tsx`).

## What the user and the model are told

- The popover lists each capability with its stored value, and says when Settings holds a platform
  off. It reads the switches from a watch it does not hold through a reconnect
  (`sandbox-popover/popover.test.tsx`, `sandbox-cloud-access.test.tsx`).
- The `## Sandbox` section's `cloud` key names the platforms on in the run and in Settings
  (`TestTheModelIsToldBeforeItsNextCommand`). The enforcement does not rest on it.

## Residuals

- **A chat can have network on without its own dialog**, from a default the user confirmed once. The
  badge shows it.
- **Turning a platform off in a chat stops no running work.** Its switch in Settings does, a request
  waiting on the user included. No surface draws that switch yet.
- **A script in the webview can write a default** and start later chats with network on. It could
  already create a chat that names it.
