# Security record — A chat's permission mode, 16 December 2026

**Subject:** a chat can hold a permission mode of its own, beside its cluster's. `chats` gains
`permission_mode` in `0001_init.sql`, which no release has shipped, NULL while the chat follows
its cluster.
`Chat.permissionMode` serves it on the chat list watch; `chatPermissionModeSet` sets or clears
it; `chatSend` names the mode its sender saw, and the mode a chat it creates starts with. The
composer's menu that sets it is a later change (#2427). The living model is
[security-model.md](../security-model.md) (KUBE-60).

## What changes

- **A chat's action is decided under the stricter of two modes**: the chat's own and the mode of
  the action's account. `sessionFor`'s policy reads both at each decision, with the chat's rules
  and the always rules, in one read transaction (`policyFor`, `readPolicy`,
  `internal/agent/chat/grants.go`), and takes `permissions.Stricter`, which orders the modes
  read-only, then ask, then auto. One snapshot means a decision never pairs an account mode from
  before one write with a chat mode from after another, which could answer a mode neither held
  (`TestAPolicyIsReadFromOneSnapshot`); a policy whose read cannot begin is read-only with its
  rules unread (`TestAPolicyWhoseReadCannotBeginRefuses`). A stored `auto` under an account at `ask` decides as `ask`;
  a chat at `read-only` refuses every write whatever its account allows
  (`TestChatPermissionMode_NeverLoosensTheAccountMode`,
  `TestStricterNeverLoosensEitherMode`).
- **It caps every account the chat acts on**, a cloud platform's included, not its cluster's
  alone: tightening is always safe, and the menu's words (*For this chat only*) promise no
  exception (`TestAChatsPermissionModeIsReadAtEachDecision`).
- **It is read live**, as the network switch is, so a set reaches a running turn's next action and
  a subagent's (`TestAChatsPermissionModeIsReadAtEachDecision`,
  `TestChatPermissionMode_NeverLoosensTheAccountMode`).
- **A set looser than the cluster's account is refused** with `KUBETAIL_VALIDATION_ERROR`, on
  `chatPermissionModeSet` and on a `chatSend` that creates a chat; so is a mode Kubetail lacks
  (`TestSetPermissionModeRefusesAModeLooserThanTheAccount`,
  `TestASendThatCreatesAChatStartsItUnderItsMode`, `TestChatPermissionModeSetServesTheChat`).
  The check reads the account's mode before the write's transaction, so the account can tighten
  between the two; the decision's own *stricter of* is what holds then, never the check.
- **A send runs under the mode its sender saw.** `chatSend` carries the chat's mode as the
  composer showed it, and the transaction that reserves the turn refuses one that differs with
  `KUBETAIL_CHAT_PERMISSION_MODE_CHANGED`; a replay is answered by its key alone
  (`TestChatSend_RefusesAStalePermissionMode`). A resend names none: the mode is read at each
  decision, so nothing a resend pins depends on it
  (`TestAResendIntoAChatWithAPermissionModeRuns`).

## What fails closed

- **A pending request is decided under the policy as it is when the user answers.** An approving
  answer is decided again, modes and rules, in the transaction that writes a *Chat* or *Always*
  answer's rule (`confirmAnswer`, in `Approve`). A chat set to `read-only`, or a deny rule added,
  while a write's card waits refuses the write the user then approves: the approval is recorded
  `refused` with the policy's reason, the command is told that reason, and no rule is written.
  A *Command*, *Chat* or *Always* answer to an action an ask rule now asks for every time is
  refused the same way, since its card offered a duration the policy no longer grants. One to an
  action an allow rule or `auto` now allows holds once, so no rule outlives that allow (KUBE-14)
  (`TestAnAnswerThePolicyNowRefusesWritesNoRule`,
  `TestAnApprovalThePolicyRefusedNamesItsReason` in `kubeproxy` and `runproxy`).
- **A stored mode Kubetail cannot use reads as read-only** (`storedPermissionMode`), on the wire
  and in a decision, the empty string included: only NULL follows the cluster
  (`TestAnEmptyPermissionModeIsReadOnly`). The column enumerates nothing, as
  `permission_modes.mode` does not.
- **A failed read of the chat, or a chat that is gone, decides as read-only**
  (`TestAChatsPermissionModeThatCannotBeReadIsReadOnly`). The account's own failed read stays
  read-only (KUBE-35).
- **A set that cannot read the account's mode, or write, writes nothing**
  (`TestAPermissionModeSetThatCannotReadOrWriteWritesNothing`).

## What does not change

The modes' tables, the boundary, the rules and their order. An allow rule still allows a write
under `ask` and nothing allows one under `read-only`, as for an account at that mode. The monitor's
session has no chat and is unaffected.

## Script in the webview

A script in the page can call `chatPermissionModeSet`, as it can every settings mutation
(boundary 1). It can set a chat to any mode up to its cluster's account's, so it can loosen a
chat the user tightened: a chat at `read-only` under an account at `auto` can be set to `auto`,
and its ordinary writes then run unasked. It can also clear the chat's mode, which puts each
action back under its own account's mode, and a cloud account's may be looser than the
cluster's. A mode it sets on the chat cannot be looser than the cluster's account's; with the
chat's mode cleared, each action's ceiling is its own account's. It can already change the
accounts' modes themselves.

## Residuals

- **The reason a refusal names is the account's.** A write a chat at `read-only` refuses reads
  *this account is read-only*, though the chat's mode is what refused it.
