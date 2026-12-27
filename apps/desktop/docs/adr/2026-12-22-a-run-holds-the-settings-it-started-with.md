---
title: A run holds the settings it started with
date: 2026-12-22
scope: cross-cutting
status: Accepted
amended_by: [Set a running task's settings, and stop it, from its card in the context panel](2026-12-27-set-a-running-tasks-settings-and-stop-it-from-its-card-in-the-context-panel.md)
---

# A run holds the settings it started with

## Context

A chat's mode and sandbox were read live by every run on the chat, at each action and each command
([a chat's settings are its session's](2026-12-21-a-chats-settings-are-its-sessions-and-the-settings-panels-modes-start-new-chats.md),
[a chat's sandbox is one live record](2026-12-22-a-chats-sandbox-is-one-live-record-and-its-options-sleep-outside-it.md)).
A chat can have several active runs: its turn, its subagents, and finished turns whose background
commands still run. A change in the composer reached them all at once. A user who loosened the chat
for the next message loosened a subagent already at work, one who tightened it changed work they had
not meant to touch, and nothing said which run worked under what. A run's model was already its own.

## Decision

**A run works under the settings on its own row, and only a write to that row changes them.**
`agent_runs` holds `permission_mode` and `sandbox_json` as `chats` does. The transaction that
inserts a run writes both, as it reads their source:

- a send's, a resend's and a notice turn's run take the chat's;
- a subagent's takes its parent run's;
- a monitor's is read-only, in the sandbox, with every capability off.

**The composer sets what the chat's next run starts with.** `chatSandboxSet` and
`chatPermissionModeSet` reach no active run and withdraw no request.

**The gate still reads the row at each decision.** A run's session reads its mode at each action and
its sandbox as each command is authorized. `SetRunPermissionMode` and `SetRunSandbox` write one
active run's row, so a set reaches that run's next action or command. A request is good for the side
its run is on, and a waiting answer is decided again under its run's policy.

**A run is active while a background task it started still runs**, since that command works under
the run's record after the answer is written.

**The user acts on one run by its id.** `chatRunCollectionWatch` serves every run of a chat with its
status, its settings and whether it is active. `chatRunPermissionModeSet` and `chatRunSandboxSet` set
an active one and answer the run their transaction left. `chatRunCancel` stops one, and leaves the
background tasks it started.

**A cancel and the run's own end claim its outcome under one lock, and the first decides it.** A run
fixes its outcome before the write lands, so its row can say running after it has ended. The cancel
answers whether it claimed, not whether the end is written. A subagent's start makes the same choice
just before its loop launches: its own cancel keeps the run, cancelled, and its parent's takes the
start back.

Rules, folder grants, cloud accounts' modes and the cloud platforms' switches stay live for every
run: none is a setting of a chat.

## Alternatives considered

- **Keep the chat's settings live.** One switch then changes work of different ages and purposes at
  once, and no run can be held apart from the others.
- **Copy the settings into memory when a run starts.** A set on one run would need a second path to
  reach it, and the record of what a run worked under would go with the process.
- **Have a subagent follow the chat.** It would then start under settings its parent never had, when
  the chat moved after the parent started.
- **Have a subagent follow its parent live.** A set on one run would reach others, which is what this
  removes.
- **Have a change that tightens reach active runs.** The composer would then mean two things,
  depending on the direction. Stopping or setting a run is an act on that run.

- **Answer a cancel from the run's row.** The row trails the outcome, so a late cancel would answer
  true for a run that then ends succeeded.
- **Let a parent's cancel always take back a subagent's start.** A cancel of the subagent that had
  answered true would then leave no run to show.

## Consequences

- Turning the sandbox on, or picking Read-only, holds the next message to it and no work already
  running. The dialogs and both popovers say so. Until the run controls have a UI, the user stops
  that work to hold it back.
- A subagent can end up looser than its parent, when the parent is tightened after it started.
- A run's row says what it works under now, not what each of its past calls ran under. A call's own
  row says where it ran.

## Revisit when

The run controls' UI ships, and users still expect the composer to reach running work.
