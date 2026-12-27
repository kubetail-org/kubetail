# Security record — a chat's sandbox is one live record, 22 December 2026

**Subject:** a chat's sandbox switch is read as each command is authorized, network is kept while
the chat is outside, and a request to run a command is good for one side of the sandbox. It updates
[outside the sandbox is the user's choice](2026-09-30-outside-the-sandbox-is-the-users-choice.md),
[network is the user's switch](2026-10-04-network-is-the-users-switch.md) and [a chat's settings are
its session's](2026-12-21-a-chats-settings-are-its-sessions.md). The decision is [ADR: a chat's
sandbox is one live record](../adr/2026-12-22-a-chats-sandbox-is-one-live-record-and-its-options-sleep-outside-it.md).
The living model is [security-model.md](../security-model.md) (CMD-1, CMD-2, CMD-5, NET-3, NET-7).

*Since the same day* the record is one stored value and network its first
capability, and a request is good for its side, not for one generation. →
[a sandbox is one stored record](2026-12-22-a-sandbox-is-one-stored-record.md). The record read is
the run's own, which starts as its chat's, and a chat's set withdraws nothing. →
[a run holds the settings it started with](2026-12-22-a-run-holds-the-settings-it-started-with.md).
Each cloud platform is a capability beside network, and each starts at its cluster's default. →
[a sandbox's capabilities start at their scope's default](2026-12-22-a-sandboxs-capabilities-start-at-their-scopes-default.md).

## The invariant

**Every command runs under the chat's sandbox and network as they are when it is authorized,
whenever its turn or agent started. An authorized command keeps the environment it was authorized
with.** A command is authorized when its gate lets it run unasked, or when the user's approving
answer commits.

- **A set reaches the next command** of the running turn (`TestASetReachesTheTurnsNextCommand`) and
  of a subagent that started before it (`TestASetReachesARunningSubagentAlone`). Turning the sandbox on
  confines that command. Turning it off makes it ask.
- **What is authorized keeps its environment**: the run takes the side and the network from its
  approval and never reads the chat again (`TestTheRunTakesTheApprovalsSide`,
  `TestTheRunTakesTheApprovalsNetwork`, `TestABackgroundCommandKeepsItsNetwork`).
- **The box does not follow the switch**: a turn is offered the same tools and system prompt on
  either side (`TestTheBoxDoesNotFollowTheSwitch`).

## Nothing falls back to an unconfined run

- A sandbox that cannot be read refuses the command, on every machine
  (`TestAnUnreadSandboxRefusesTheCommand`).
- An approval that names no side starts nothing, and a sandboxed run that cannot be made fails
  (`TestNothingFallsBackToAnUnconfinedRun`).
- With no sandbox, or one that does not confine, every command asks
  (`TestASandboxedCallAsksNoOne`).

So a command runs unconfined only on an approval that names outside and that the user approved.

## A request is good for one generation

`chats.sandbox_generation` moves with each change of the side. A request stands only while it is the
one its gate read, and three transactions on the one writer compare it:

- **The set** withdraws every waiting command of an older generation, a subagent's included
  (`TestAWaitingCommandIsWithdrawnWhenItsRunComesIn`, `TestASetOfARunWithdrawsItsOwnRequestsAlone`,
  `TestAWaitingNetworkRequestIsWithdrawnWhenItsRunLeaves`).
- **Opening the request**: one whose chat moved since its gate is never shown
  (`TestASetBetweenTheGateAndTheRequestOpensNone`).
- **The approving answer**: one whose chat moved is written `Withdrawn`
  (`TestASetWhileAnAnswerIsWrittenWithdrawsIt`). A denial stays a denial
  (`TestADenialIsNeverWithdrawn`).

A withdrawn command never runs, and outside, in and outside again does not bring its request back
(`TestARequestDoesNotComeBackWithItsSide`). A set of network withdraws nothing, and a request to
read, write, edit or fetch and a sandboxed command's cluster or cloud action stay
(`TestWhatASetDoesNotWithdraw`). The transcript draws a withdrawn request with no buttons
(`transcript.test.tsx`).

## The record

- **`chatSandboxSet` writes what its patch names** in one statement and leaves the other field alone
  (`TestSetSandbox_IsWrittenAndWatched`, `TestSetSandbox_LeavesTheOtherFieldAlone`,
  `TestChatSandboxSetServesTheChat`).
- **Leaving keeps network**, and back in the sandbox the next command has it
  (`TestAChatBackInTheSandboxHasItsNetworkAgain`). Outside, a command has the machine's network
  whatever the record says.
- **What the machine cannot do is refused**, on a set and on a create: outside with no sandbox, and
  network on where it is unavailable (`TestSetSandbox_RefusesWhatTheMachineCannotDo`,
  `TestSend_CreateRefusesItsSandbox`).
- **A create stores the record it names**, and one that names none is refused
  (`TestSend_CreateStoresItsSandbox`, `TestSend_CreateRefusesItsSandbox`).
- **A send to an existing chat proves no setting** and runs under the chat's record. No turn holds a
  side, so a send has none to prove (`TestASendProvesNoSetting`,
  `TestSend_ExistingChatRunsUnderChatModeAndNetwork`). `KUBETAIL_CHAT_SANDBOX_CHANGED` and the
  per-message overrides are gone from the schema.

## What the user sees

- **Every move toward outside, and network on, still confirms.** Leaving's dialog says it reaches
  agents already working and that commands already approved or running keep their access; network's
  says it comes back with the sandbox (`sandbox-switch.test.tsx`, `full-network-switch.test.tsx`).
- **The composer's button says what a command gets**: a lock with no network, a globe with it, and
  *Sandbox disabled* outside (`sandbox-popover/popover.test.tsx`).
- **Send waits for a set the user made**, so a message runs under it. A set that fails sends nothing
  (`composer.test.tsx`, `chat-sandbox-switch.test.tsx`).

## What the model is told

The enforcement does not rest on it. The `## Sandbox` section goes again before a run's next model
call when it changed, the return included (`TestTheModelIsToldBeforeItsNextCommand`,
`TestEveryChangeIsToldTheReturnIncluded`, `TestASubagentIsToldOfAChange`). A result says where its
command ran when that differs from what its run was told
(`TestAResultSaysWhereItRanWhenItsRunWasToldOtherwise`).

## Prompt injection

An instruction in cluster text can make the model ask the user to leave the sandbox. It cannot move
the switch, and it gains nothing by waiting: a request made on one side is never approved into the
other.

## Residuals

- **A set stops nothing already authorized.** A command approved outside runs outside even when its
  process starts after the chat comes back in, and a background command keeps its side and network
  until it ends. The dialogs say so.
- **Network comes back unasked.** A chat with network on that leaves and returns has it again with
  no dialog. The dialog that turned it on said so, and the button's globe shows it.
- **A script in the webview can call `chatSandboxSet`** for any chat, reaching agents already
  working. Outside, each command still asks.
