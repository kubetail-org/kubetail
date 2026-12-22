# Security record — a chat's settings are its session's, 21 December 2026

**Subject:** a chat's mode, network, sandbox and model are its session's, read live, and the
Settings panel's cluster modes only start new chats. This supersedes [a chat's permission
mode](2026-12-16-a-chats-permission-mode.md). It updates [network is the user's
switch](2026-10-04-network-is-the-users-switch.md) for the stale-send refusal it removes, and [a new
chat starts where its switch says](2026-12-19-a-new-chat-starts-where-its-switch-says.md) for a
create's network. The decision is [ADR: a chat's settings are its session's, and the Settings
panel's modes start new chats](../adr/2026-12-21-a-chats-settings-are-its-sessions-and-the-settings-panels-modes-start-new-chats.md).
The living model is [security-model.md](../security-model.md) (KUBE-60, MODEL-61).

*Since 22 December 2026* a run holds the mode, network and sandbox it started with, and a chat's
sets reach only its next run. → [a run holds the settings it started
with](2026-12-22-a-run-holds-the-settings-it-started-with.md).

## What changes

- **The chat's mode decides alone on its cluster.** `readPolicy` reads the chat's
  `permission_mode` and the rules; a cluster account's mode no longer caps it
  (`TestReadPolicy_RunModeLooserThanClusterDecides`). A cloud account's mode still does: with an
  AWS account at read-only, a chat at auto is refused an AWS write
  (`TestReadPolicy_CloudAccountModeStillCaps`).
- **There is no ceiling.** `chatPermissionModeSet` takes a non-null mode and accepts Manual on a
  read-only cluster (`TestSetPermissionMode_HasNoCeilingAndRefusesAuto`,
  `TestChatPermissionModeSetServesTheChat`).
- **No write takes Auto yet.** `chatPermissionModeSet`, a create, `permissionModeSet` and
  `permissionDefaultModeSet` refuse it with `KUBETAIL_VALIDATION_ERROR`
  (`TestSetPermissionMode_HasNoCeilingAndRefusesAuto`, `TestSend_CreateWithoutModeIsRefused`,
  `TestAModeIsRefusedForAnAccountSettingsCannotList`, `TestAPermissionRefusalCarriesItsCode`). An
  Auto already stored is still decided as auto (`TestAStoredAutoIsReadAsAuto`).
- **A create names its mode**, which `chats.permission_mode NOT NULL` stores: one naming none is
  refused with `KUBETAIL_VALIDATION_ERROR`, and Manual on a read-only cluster is stored as Manual
  (`TestSend_CreateWithoutModeIsRefused`, `TestSend_CreateStoresManualOnReadOnlyCluster`).
- **Settings change only new chats.** Setting a cluster read-only leaves an existing chat's mode
  and its running work as they were (`TestSettingsModeChangeReachesNoExistingChat`).
- **A mode change reaches running work** at its next decision: the turn's and its subagent's next
  write is refused under read-only and runs unasked under auto
  (`TestASetOfARunsModeReachesThatRunAlone`, `TestARunsPermissionModeIsReadAtEachDecision`).
- **A send to an existing chat runs under the chat's mode and network**, whatever it names, and so
  does a resend, which names neither (`TestSend_ExistingChatRunsUnderChatModeAndNetwork`,
  `TestResend_RunsUnderChatModeAndNetwork`). `KUBETAIL_CHAT_PERMISSION_MODE_CHANGED` and
  `KUBETAIL_CHAT_NETWORK_CHANGED` are gone from the schema and the webview
  (`TestTheStaleModeAndNetworkRefusalsAreGone`, `chat-outbox.test.tsx`'s *draws no line of its own
  for %s*).
- **A create starts with the network it names**, and its first turn's command has it; network
  where none is available, or outside the sandbox, is refused
  (`TestSend_CreateStartsWithItsNetwork`, `TestSend_CreateNetworkRefused`). The composer names
  none yet.
- **A chat has a model, which a notice turn runs on.** A notice turn reads `Chat.model` as it
  starts, with its effort, and goes to that model's provider alone
  (`TestNoticeTurn_RunsOnChatModel`, `TestNoticeTurn_GoesToPickedProvider`); a chain of notice
  turns stays on it (`TestNoticeTurn_ChainDoesNotDrift`). Only `chatModelSet` changes it, which
  checks its model as a send does and moves the chat's revision
  (`TestSetModel_ChecksModelAndMovesRevision`, `TestChatModelSetServesTheChat`). A send, Edit,
  Reload, Ask again and Retry each run on their own model and leave the chat's
  (`TestOperationsRunOnTheirModel_LeaveChatModel`).

## Picking a model authorizes its provider

A notice turn has no sender: it carries the chat's history to the chat model's provider without a
send. So the user's selection in the picker is the gesture that lets the history go there, as a
send is for the model it names. Only a selection calls `chatModelSet`: opening the picker or
browsing its Provider submenu changes nothing (`model-picker.test.tsx`'s *lists the browsed
provider's models alone*). The picker does not say that a pick does this.

## What the composer shows is what runs

- **The mode button draws the chat's mode**: an existing chat at Manual on a read-only cluster
  shows Manual (`mode-popover.test.tsx`'s *shows an existing chat at Manual on a Read-only cluster
  as Manual*, `composer.test.tsx`'s *shows an open chat at Manual on a Read-only cluster as
  Manual*). A new chat with no pick shows its cluster's mode, and its send names it
  (*shows a new chat with no pick at its cluster's mode, and its send names it*). Auto stays
  *Coming soon*.
- **The model picker draws the chat's model**, and a pick there sets it (*draws an open chat's
  model, and a pick there sets it*). A pick is a chat switch: Send waits until the list watch
  shows the revision the set committed (`chat-model-switch.test.tsx`'s *sets the model, and holds
  Send until the watch shows the revision it committed*). A switch's next set goes only once the
  one out answers, the newest pending pick alone, so two quick picks end on the second whatever
  order the answers come in (*ends two quick picks on the second, whatever order the answers come
  in*, *sends only the newest of the picks made while a set is out*, `chat-switch.test.tsx`'s
  *commits a switch made while one is in flight after it, only the newest*). A failed set leaves
  the committed model shown (*leaves the committed model shown when the set fails*).

## What still holds

- **The sandbox's stale-send refusal stays**, as [outside the sandbox is the user's
  choice](2026-09-30-outside-the-sandbox-is-the-users-choice.md) records it: a turn's sandbox is
  fixed when it starts, so a send or resend naming another sandbox than the chat's is refused with
  `KUBETAIL_CHAT_SANDBOX_CHANGED` and starts no turn outside (`TestASendThatSawTheOtherSwitchIsRefused`,
  `TestARefusedResendDeletesNothing`).
  *Since 22 December 2026* the sandbox is read as each command is authorized, and that refusal is
  gone → [a chat's sandbox is one live record](2026-12-22-a-chats-sandbox-is-one-live-record.md).
- **Network is read as each command starts**, and a background command keeps what it started
  with (`TestTheSwitchIsReadLive`, `TestABackgroundCommandKeepsItsNetwork`).
- **Rules stay live.** An answer to a pending request is decided again under the chat's mode and
  the rules as they are then; one the policy now refuses is refused with its reason and writes no
  rule (`TestAnAnswerThePolicyNowRefusesWritesNoRule`).
- **A failed read fails closed.** A chat whose mode cannot be read, or that is gone, decides as
  read-only, and a policy whose read cannot begin refuses with its rules unread
  (`TestARunsPermissionModeThatCannotBeReadIsReadOnly`, `TestAPolicyWhoseReadCannotBeginRefuses`).
  A stored mode Kubetail cannot use reads as read-only (`TestAPermissionModeKubetailCannotUseIsReadOnly`).
- **Monitor runs do not change**: read-only, with no network, asking nobody
  (`TestTheMonitorSessionIsReadOnlyAndAsksNobody`).

## Script in the webview

A script in the page can call `chatPermissionModeSet` with Manual, so it can loosen a chat past a
read-only cluster's default; it can already set any account's mode. Neither mutation takes Auto. It can call
`chatModelSet` with any model the catalog runs, so the chat's next notice turn sends its history
to that model's provider; it can already send the chat to any provider with `chatSend`.

## Residuals

- **A chat can run looser than its cluster's default.** Tightening a cluster in Settings protects
  only chats opened after; each existing chat's mode is set in its own composer.
- **A notice turn sends without a send.** A pick sends the chat's history to its provider at the
  next background task's end, and the picker does not say so.
- **A pick in one window is not seen by a send another window makes first.** That send runs on
  the model it shows, and the next notice turn on the chat's model.
