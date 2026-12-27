---
title: Set a running task's settings, and stop it, from its card in the context panel
date: 2026-12-27
scope: cross-cutting
status: Accepted
---

# Set a running task's settings, and stop it, from its card in the context panel

## Context

Each run works under the sandbox and mode on its own row
([a run holds the settings it started with](2026-12-22-a-run-holds-the-settings-it-started-with.md)),
and the composer sets only what the next run starts with. Local-Server already served a chat's runs
(`chatRunCollectionWatch`) and the mutations that set or stop one, but the webview drew none of it:
to hold running work back, the user had to stop it. A background command or log watch outlives the
turn that started it, so the transcript, which draws by message, says little of what is still
running, and nothing of the settings it runs under.

## Decision

**Chat mode's right sidebar has a Running dock**: a card per piece of the chat's running work, below
Context and Permissions. `runningWorkOf` (`src/lib/chat-runs.tsx`) derives the cards from the run
watch and the messages watch: the chat's turn and each subagent while unfinished, and each background
command and log watch while its task runs.

- **A card's controls set its run**: the run itself, or for a background command the run whose call
  started it. They are the composer's `SandboxPopover` and `ModePopover` over `chatRunSandboxSet` and
  `chatRunPermissionModeSet`, with `runScope`'s words (`src/lib/when-settings-apply.ts`). A command's
  card names that run ("its turn", "its agent"), and the words say a change reaches the run's next
  actions, not the commands already running. A log watch sends nothing through the sandbox and has
  none.
- **A command's card says where the command runs, from its own call's `sandbox`.** A running command
  keeps the side and network it started with, so its run's settings can differ from it.
- **A card's Stop stops that work alone**: `chatRunCancel` for a run, `backgroundTaskStop` for a
  task. A run's tasks have cards of their own, so stopping a run never ends work still on screen.
- **`ToolCall.runID` names the run each call belongs to**, joined through its model call, so the
  webview maps a task to its run and finds what a run is doing and waits on without reading
  arguments.
- **A run's set is not a chat switch**: no send waits on it. The dock holds one set per run and
  field for all its cards, so the turn's card and its commands' cards hold together.
- **`ChatRun.revision` orders the watch against a set.** Each run set moves it up and returns the
  revision it committed, and a set holds from the press until the watch shows the run at or past
  it. The watch re-reads the run and need not send every value in between, so no value the
  webview compares, and no frame's arrival, says a set was delivered.
- **A set whose answer is lost hands its control back, saying the change is unconfirmed.** It may
  have committed, or commit later, and the card shows the run as the watch last had it. A later set
  writes only the fields it names, so a press on a stale card sets what the user chose.
- **The dock is drawn for every chat, below the panel's scroller, at a height the user drags its
  top edge to**, kept as chrome shape. Its cards scroll inside it, so a card coming or going, or
  a turn starting or ending, moves nothing above it, where Revoke shows on hover. A short window
  shrinks the dock before the scroller drops below its floor. Until both reads answer it draws
  its heading alone; then an empty list says *Nothing running*.
- **Either read failing before its first snapshot draws a line in the dock**, which keeps the cards
  the other read gives: an empty dock would read as nothing running.

## Alternatives considered

- **Read the run again after a lost answer.** A read cannot say whether this set committed: the
  request can still be committing when the read runs, and another window's set moves the revision
  too. Knowing would take an id per set that Local-Server could be asked about.
- **Release a run's set when the watch shows its value.** Another window can set the value back
  before this window's watch sends it, and an earlier set from another window can change the
  field first: the control stays locked, or unlocks on the old value.
- **Draw the controls in the transcript, on each call.** A background command's call sits in an old
  message, scrolled away; the turn and a subagent have no single row to hang them on.
- **Route the run sets through `ChatSwitchProvider`.** It holds Send until the chat's watch shows a
  revision. No send runs under a run's set, so holding Send would only delay the user.
- **Find a task's run by reading the call's arguments or its position in the transcript.** The
  webview never parses arguments, and position says nothing of which run a subagent's call is in.
- **Put the dock at the top of the panel.** A card arriving would push Context and Permissions down
  under the pointer.
- **Draw the dock only while something runs, as tall as its cards.** Its border and first card
  appearing as each turn starts, and vanishing as it ends, resized the panel above every turn.

## Consequences

- The user holds running work back by loosening or tightening that run, not only by stopping it.
- Changing a run's side withdraws its commands waiting for an answer. The popover says so before the
  change, and the confirm to leave the sandbox says it again.
- The dock reads the chat's messages on a connection of its own, as each other consumer of the
  unshared watch does.
- A monitor's run is not in the run watch, so it has no card.
