---
title: A send is refused by the server, and the view that sent it draws why
date: 2026-12-19
scope: cross-cutting
status: Accepted
---

# A send is refused by the server, and the view that sent it draws why

## Context

[A send is refused by the server, and the composer draws why](2026-12-19-a-send-is-refused-by-the-server-and-the-composer-draws-why.md)
stopped the composer predicting what Local-Server would refuse, but left the transcript's Ask
again, Reload and Edit checking `catalogRuns`. One chat then held two rules: the composer sent a
model that had left and explained the refusal, while the row above it greyed its buttons out and
said nothing.

## Decision

**Local-Server refuses a send it cannot run, under a code that says why, and the view that sent
it draws that code.** Three codes name a model that cannot run: `KUBETAIL_MODEL_UNAVAILABLE`,
`KUBETAIL_MODEL_EFFORT_UNAVAILABLE` and `KUBETAIL_MODEL_PROVIDER_HAS_NO_MODELS`, shared by chat
and triage. `KUBETAIL_TRIAGE_MODEL_HAS_NO_TOOLS` is the triage's own. Two name a chat's cluster
that cannot run a turn: `KUBETAIL_CHAT_CLUSTER_DISABLED` and
`KUBETAIL_CHAT_CLUSTER_NOT_IN_KUBECONFIG`.

- `chat.send` returns `llm.Resolve`'s refusal as it is (`ErrUnknownModel`, `ErrBadEffort`,
  `ErrProviderHasNoModels`), `ErrClusterDisabled` (`checkChat`) and `ErrClusterNotInKubeconfig`
  (`ClusterCards.NotInKubeconfig`). A retry is still answered by its key first.
- **A resend is admitted once**, in `checkResend`, before it stops a task: it runs on the target
  admitted there, and a model or cluster that changes after it refuses it no more.
- `Monitor.Triage` asks the integration's `Triager.CheckModel` before it queues, against the box
  the run is offered (`monitorBox`).
- The outbox lands each code as a `Refusal` carrying what the send named (`refusalOf`), and
  `RefusalLine` draws one line for it. `no-model` is the webview's own: a press with no pick once
  the catalog has answered empty.
- **The composer and Ask again draw the refusal in the composer.** Ask again's line says Ask
  again was not sent and names Ask again, not Send, so it is not read as an instruction to send
  the draft above it.
- **A Reload or Edit draws it in `RewindDialog`, whose state is the chat's outbox entry**: the
  question, the edit and the last refusal, or that it was refused with no line of its own. A
  refusal leaves an open dialog's text as the user left it, and opens a closed one again with
  what it sent, whether it was closed, the send held behind Retry, or the transcript unmounted
  meanwhile. Accepted or held, the send closes
  it. A chat deleted with the dialog open hands an Edit's text to the new chat's draft, and the
  refusal goes with the deleted chat.
- Ask again, Reload and Edit ask on the model their answer ran on, so a model refusal's line
  says another model is the composer's.
- **A draft runs on the model drawn beside it.** Its first text pins the seed
  (`pickFromSeed`), an emptied draft drops it, and only the user moves a pick.
- `ModelPicker` offers *Reset effort* for an effort the model does not offer.

No pick is checked against the catalog. Send waits only on what a send echoes. Ask again, Reload
and Edit also wait for a delivered transcript and the window's cluster `ready`, as every
transcript action does: a press on a cluster that cannot run is a round trip only from the
composer.

## Alternatives considered

- **Keep predicting, and make the prediction agree with the server.** Each check would be written
  twice, on two reads that update at different times, and a catalog held through a reconnect
  would still disagree. The server decides at the transaction; the webview cannot.
- **Keep the transcript's check, since its model cannot be changed there.** The buttons went grey
  with no reason, and a catalog that lagged the server disabled them for a model that still ran.
- **Keep the dialog's state in the transcript, and route a refusal to the composer when the
  dialog is gone.** Which of the two owned a refusal turned on when the dialog closed or the
  transcript unmounted, and each case lost the edit or the reason.
- **Move a pick the catalog lacks to the seed.** It sent a model the user had not chosen, at
  another cost, without asking.
- **Map the refusals onto `KUBETAIL_VALIDATION_ERROR` with a message.** The webview would match
  on text to draw its words. A code is the contract a client matches on.

## Consequences

- A press on a model that cannot run is a round trip, and the user reads the server's reason.
  What was sent stays, and the next send clears the line.
- A dialog the user closed opens again when its refusal lands.
- A new refusal of a send needs a code in `graph/errors`, a row in `chatRefusals`, a `Refusal`
  kind and a line in `RefusalLine`. `TestTheChatRefusalTableIsPinned` counts the rows.
- `catalogRuns` is read by `ModelPicker` alone, to offer *Reset effort*.
