# Security record — a run holds the settings it started with, 22 December 2026

**Subject:** a run works under a permission mode and a sandbox record of its own, and a change in the
composer reaches no active run. It updates [a chat's settings are its
session's](2026-12-21-a-chats-settings-are-its-sessions.md) and [a chat's sandbox is one live
record](2026-12-22-a-chats-sandbox-is-one-live-record.md). The decision is [ADR: a run holds the
settings it started with](../adr/2026-12-22-a-run-holds-the-settings-it-started-with.md). The living
model is [security-model.md](../security-model.md) (CMD-2, CMD-5, KUBE-60, MODEL-17, NET-3).

## The invariant

**A run works under the settings on its own row. Only a write to that row changes them.**

- **A chat's change reaches no active run**: a turn, a subagent and a background command keep their
  mode, switch and network (`TestAChatsChangeReachesNoActiveRun`).
- **A chat's change withdraws nothing**: a command waiting to run outside still waits after the chat
  comes in, and runs outside once approved (`TestAChatsChangeWithdrawsNothing`).
- **An answer is not decided under the chat's policy** (`TestAnAnswerIsNotDecidedUnderTheChatsPolicy`).

## Where a run's record comes from

The transaction that inserts a run writes its record, as it reads the source.

- **A send's, a resend's and a notice turn's take the chat's**, and a create's the ones it names. A
  notice turn does not inherit from the run whose task ended
  (`TestTheNextRunStartsWithTheChatsSettings`).
- **A subagent's takes its parent run's**, whatever the chat became since
  (`TestASubagentStartsWithItsParentRunsSettings`). Its brief says what the insert read, and lists
  the folders when the parent came into the sandbox meanwhile
  (`TestASubagentsBriefSaysWhatItsInsertRead`).
- **A monitor's is the narrowest**: read-only, in the sandbox, every capability off
  (`TestAMonitorRunsSettingsAreTheNarrowest`).

Neither column has a default, so an insert that names no record fails.

## The gate reads the run's row

- **A set of a run reaches its next action and command**
  (`TestARunsPermissionModeIsReadAtEachDecision`, `TestASetReachesTheTurnsNextCommand`), and **that
  run alone** (`TestASetOfARunsModeReachesThatRunAlone`, `TestASetReachesARunningSubagentAlone`).
- **A set of a run's switch withdraws that run's waiting commands**, and no other run's
  (`TestAWaitingCommandIsWithdrawnWhenItsRunComesIn`, `TestASetOfARunWithdrawsItsOwnRequestsAlone`,
  `TestAWaitingNetworkRequestIsWithdrawnWhenItsRunLeaves`). A set of a capability withdraws none
  (`TestWhatASetDoesNotWithdraw`). A run's sets go one at a time, each withdrawing before the next
  commits, so a late one ends no newer request (`TestASetWithdrawsBeforeTheNextSetCommits`).
- **An answer is decided again under the run's policy** (`TestAnAnswerThePolicyNowRefusesWritesNoRule`).
- **A run that cannot be read fails closed**: its mode is read-only and its commands are refused
  (`TestARunsPermissionModeThatCannotBeReadIsReadOnly`, `TestARunsSessionReadsItsSandboxLive`).
- **A set reaches a finished run's session** while its background command runs
  (`TestAFinishedRunsSessionReadsItsModeLive`). No mode lets that command change the cluster: its
  write is refused before the policy is read (`TestABackgroundGrantRefusesWrites`).

## What reads, sets and stops a run

The webview does, over GraphQL, with the authority it has over the chat's own settings.

- **`chatRunCollectionWatch` serves one chat's runs**: never another chat's, nor a monitor's
  (`TestTheRunSnapshotIsEveryRunOfTheChat`, `TestAMonitorsRunIsNeverServed`). A failed read ends it
  with an error (`TestAFailedRunReadEndsTheWatch`).
- **`chatRunPermissionModeSet` and `chatRunSandboxSet` write through the setters above**, leave the
  chat alone and carry each refusal's code (`TestChatRunSetsServeTheRun`,
  `TestChatRunSandboxSetRefusesWhatTheMachineLacks`). Each answers the run its transaction left
  (`TestASetReturnsTheRunItCommitted`).
- **`chatRunCancel` stops the run it names alone** (`TestACancelStopsATurnsRun`,
  `TestACancelStopsASubagentsRun`, `TestACancelReachesOneSubagentAlone`,
  `TestACancelOfAnEarlierRunLeavesTheTurn`), and not a finished run's background command
  (`TestACancelOfAFinishedRunLeavesItsTask`). A monitor's run and an unknown id are not found
  (`TestACancelRefusesARunItCannotName`).
- **A cancel that answers true decides how the run ends**
  (`TestACancelThatClaimsFirstWinsOverATurnsAnswer`,
  `TestACancelThatClaimsFirstWinsOverASubagentsEnd`), and one that answers false changes nothing
  (`TestACancelAfterATurnsEndIsFixedAnswersFalse`,
  `TestACancelAfterASubagentsEndIsFixedAnswersFalse`), a repeat once the cancelled end is written
  included (`TestACancelAfterATurnsCancelledEndIsWrittenAnswersFalse`,
  `TestACancelAfterASubagentsCancelledEndIsWrittenAnswersFalse`).
- **A subagent cancelled before it starts never asks its model**, and its run is kept, whichever of
  its cancel and its parent's came first (`TestACancelBeforeASubagentStartsKeepsItsRun`). One that comes as the loop launches
  reaches it before its first model call
  (`TestAStopAfterTheLaunchIsDecidedReachesTheLoop`, `TestACancelAsASubagentLaunchesAsksNoModel`). Once the
  parent's has claimed the start's rollback, the subagent's answers false
  (`TestACancelAfterTheRollbackIsClaimedAnswersFalse`).

## What a set refuses

Each refusal writes nothing.

- A monitor's run and an unknown id are not found, and a run that is not active is not active
  (`TestASetRefusesARunItCannotChange`).
- A finished run whose background command still runs takes a set, and refuses one once its last task
  has ended (`TestAFinishedRunIsActiveWhileItsTaskRuns`). A set that meets the run's end lands before
  it or is refused (`TestASetRacingTheRunsEndIsWrittenOrRefused`).
- `Auto`, an empty patch and what the machine cannot do are refused
  (`TestASetRefusesWhatTheChatsRefuses`).

## What stays live for every run

Rules (`TestARuleReachesEveryRun`), folder grants (`TestAChatsSessionReadsItsFoldersLive`), a cloud
account's mode (`TestReadPolicy_CloudAccountModeStillCaps`) and the cloud platforms' switches
(`TestSwitchingACloudPlatformOffClosesItsRoute`).

## What the user and the model are told

- The dialogs that leave the sandbox and turn network on say when the change applies, and that
  running work keeps its settings (`sandbox-switch.test.tsx`, `full-network-switch.test.tsx`). The mode
  and sandbox popovers say the second too (`mode-popover.test.tsx`, `sandbox-popover/popover.test.tsx`).
- The model reads of its own run's commands, never of the chat's
  (`TestNoSandboxPromptSaysWhereAChatsCommandsRun`, `TestTheModelIsToldBeforeItsNextCommand`). A
  withdrawn command's refusal says where its run's commands run now
  (`TestAWaitingCommandIsWithdrawnWhenItsRunComesIn`).

## Residuals

- **Tightening a chat does not tighten its running work.** A subagent at Manual keeps asking to
  change the cluster after the chat goes Read-only, and one outside the sandbox keeps asking to run
  there. Each such request still waits for the user. A command already in the sandbox with network
  keeps it unasked. Stopping the work is what ends it.
- **A subagent can be looser than its parent**, when the parent is set tighter after it started.
- **The run's read, sets and cancel are served before the webview calls them** (WEB-14). Their UI
  follows this sequence. A compromised page gains the set and the cancel of one run, where it could
  already set the chat, send under it and stop its turn and its agents.
- **A cancel promises the claim, not the write.** A cancelled subagent whose last writes fail stays
  running on its row until the next start marks it failed
  (`TestACancelledSubagentWhoseEndIsUnwrittenStaysRunning`).
