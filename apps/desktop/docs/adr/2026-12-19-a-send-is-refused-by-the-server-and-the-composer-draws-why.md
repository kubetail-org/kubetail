---
title: A send is refused by the server, and the composer draws why
date: 2026-12-19
scope: cross-cutting
status: Superseded by [a-send-is-refused-by-the-server-and-the-view-that-sent-it-draws-why](2026-12-19-a-send-is-refused-by-the-server-and-the-view-that-sent-it-draws-why.md)
---

# A send is refused by the server, and the composer draws why

## Context

The composer predicted what Local-Server would refuse. It held Send shut for a cluster that was
not `ready`, for a pick the catalog did not run, and for an effort the model no longer offered,
and it moved a pick the catalog lacked to the seed. A placeholder said why. The triage button did
the same with reasons of its own.

The prediction disagreed with the server. Local-Server accepted a send on a disabled cluster and
on one whose context had left the kubeconfig, and refused a bad model as
`KUBETAIL_VALIDATION_ERROR`, a code the composer could not name. The triage accepted a model that
could not run and failed it later. The pick an unpicked entry ran on was the seed, recomputed
each render, so the model drawn beside a draft could change before the press.

## Decision

**Local-Server refuses a send it cannot run, under a code that says why, and the webview draws
that code.** Three codes name a model that cannot run: `KUBETAIL_MODEL_UNAVAILABLE`,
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
- The outbox lands each code as a `Refusal` carrying what the send named (`refusalOf`), and the
  composer draws one line for it. `no-model` is the webview's own: a press with no pick once the
  catalog has answered empty.
- **A draft runs on the model drawn beside it.** Its first text pins the seed
  (`pickFromSeed`), an emptied draft drops it, and only the user moves a pick.
- `ModelPicker` offers *Reset effort* for an effort the model does not offer.

Send waits only on what a send echoes. The pick is never checked against the catalog.

## Alternatives considered

- **Keep predicting, and make the prediction agree with the server.** Each check would be written
  twice, on two reads that update at different times, and a catalog held through a reconnect
  would still disagree. The server decides at the transaction; the composer cannot.
- **Move a pick the catalog lacks to the seed**, as before. It sent a model the user had not
  chosen, at another cost, without asking.
- **Map the refusals onto `KUBETAIL_VALIDATION_ERROR` with a message.** The webview would match
  on text to draw its words. A code is the contract a client matches on.

## Consequences

- A press on a cluster or a model that cannot run is a round trip, and the user reads the
  server's reason. The draft stays and the next send clears the line.
- A new refusal of a send needs a code in `graph/errors`, a row in `chatRefusals`, a `Refusal`
  kind and a line in `refusalLine`. `TestTheChatRefusalTableIsPinned` counts the rows.
- The transcript's Ask again, Reload and Edit still check `catalogRuns`: they run on the row's
  model, which the user cannot change there.
