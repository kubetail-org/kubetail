# Security record — a sandbox is one stored record, 22 December 2026

**Subject:** a chat's sandbox is stored as one versioned JSON value, a switch and its capabilities,
with network the first capability. It updates [a chat's sandbox is one live
record](2026-12-22-a-chats-sandbox-is-one-live-record.md), whose invariant and rules hold. The
decision is [ADR: a sandbox is one stored record](../adr/2026-12-22-a-sandbox-is-one-stored-record-of-a-switch-and-its-capabilities.md).
The living model is [security-model.md](../security-model.md) (CMD-2, CMD-5, NET-3, NET-8).

## The invariant

**A stored record gives a command no more than it plainly says.** The columns' CHECKs refused a bad
flag. The JSON column checks only that it holds an object, so the reader is what fails closed.

- **A record of no version, or of one this build does not know, is confined**: in the sandbox, every
  capability off, whatever its fields say (`TestAnyStoredSandboxRecordReadsWhole`). Its chat's
  command runs in the sandbox with no network (`TestAnUnusableSandboxRecordConfinesTheCommand`).
- **An `enabled` that is no boolean is on**, the confined side.
- **A capability of the wrong type is off**, and one the record lacks is its declared default, which
  for network is off (`TestAMissingCapabilityIsItsDefault`).
- **Every read is whole**, so a bad record cannot hide a chat from the list or stop its watch.
- **The column holds an object and has no default**: a chat with no record is refused
  (`TestAChatsSandboxIsAnObject`).

## The writes

- **A create and a set write the whole record at this build's version**
  (`TestSend_CreateStoresItsSandbox`, `TestSetSandbox_WritesTheRecordWhole`). A set starts from the
  record as it reads, so a set of network on a confined record leaves it in the sandbox: a stored
  `enabled: false` that was not honoured does not come back.
- **A patch that names no field is refused**, an empty `capabilities` included
  (`TestChatSandboxSetServesTheChat`).
- **What the machine cannot do is refused** as before (`TestSetSandbox_RefusesWhatTheMachineCannotDo`,
  `TestSend_CreateRefusesItsSandbox`).

## A request is good for its side

This replaces the generation of [a chat's sandbox is one live record](2026-12-22-a-chats-sandbox-is-one-live-record.md).
A command's request names its side, and stands while the chat's commands run there.

- **Opening a request and committing its approval compare the sides**, each in its own transaction on
  the one writer (`TestASetBetweenTheGateAndTheRequestOpensNone`,
  `TestASetWhileAnAnswerIsWrittenWithdrawsIt`). So no command runs on a side the chat is not on when
  its approval commits.
- **A set ends every waiting command of the other side**
  (`TestAWaitingCommandIsWithdrawnWhenItsRunComesIn`, `TestASetOfARunWithdrawsItsOwnRequestsAlone`,
  `TestAWaitingNetworkRequestIsWithdrawnWhenItsRunLeaves`).
- **With no sandbox the side is outside**, whatever the record says, so a request there stands
  (`TestARequestStandsOnAMachineWithNoSandbox`).

## Residuals

- **A request can outlive a round trip.** When a chat leaves a side and comes back before the first
  set's withdrawal runs, or before the request opens, the request stands
  (`TestARequestStandsOnceItsRunIsBackOnItsSide`). It runs only once the user approves it, on the
  side it shows, which is the chat's. A withdrawal that runs late can also end a newer request, and
  the model asks again.
  *Since the same day* the sets of a run's sandbox go one at a time, each withdrawing before the next
  commits. A request outlives a round trip made before it waits, or while its approval is being
  written. →
  [a run holds the settings it started with](2026-12-22-a-run-holds-the-settings-it-started-with.md).
- **A build that meets a newer record drops its settings.** The chat is confined, and the next set
  overwrites the record at the older version. That loses a setting, never confinement.
- **A script in the webview can call `chatSandboxSet`**, as before.
