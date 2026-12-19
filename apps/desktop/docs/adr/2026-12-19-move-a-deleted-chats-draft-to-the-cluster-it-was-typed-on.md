---
title: Move a deleted chat's draft to the cluster it was typed on
date: 2026-12-19
scope: frontend
status: Accepted
amends: [Key a new chat's outbox entry by cluster](2026-12-17-key-a-new-chats-outbox-entry-by-cluster.md)
---

# Move a deleted chat's draft to the cluster it was typed on

## Context

When another window deletes a chat, its pane says so and offers *Start a new one*, which moves
the chat's draft to a new chat ([key a new chat's outbox entry by
cluster](2026-12-17-key-a-new-chats-outbox-entry-by-cluster.md)). That ADR sent it to the new chat
on the window's cluster, and accepted that a window which had moved since would take the draft
there, since an entry did not record its chat's cluster.

A window does move without the user. `useFixWindowCluster` replaces a cluster the settled list
lacks with the default, and keeps the `chat` param. A cluster removed with its chats leaves the
pane on the deleted chat and the window on the default, so the draft typed about one cluster
landed in another's composer, where Send asks it there.

The draft is not the only text the pane can lose. A deletion unmounts the transcript and the
Edit dialog with it, while the dialog's resend may still be in flight, held behind Retry, or
refused.

## Decision

**An outbox entry records `clusterID`, the cluster its text was written on**, set by `setDraft`
and by every send (`src/lib/chat-outbox.tsx`). The composer and transcript draw only for a chat
of the window's cluster, so it is the chat's. `moveDraft(null)` files the draft under that
cluster's new chat, whichever cluster the window is on, and falls back to the window's only for
an entry with none recorded, which has no text to move.

**The entry holds the only copy of an Edit a deletion leaves behind**, and `moveDraft` carries it
with the draft: one in flight, first or retried, held behind Retry, or refused at once. A refused
first resend keeps its text as `refusedEdit` until its dialog closes (`forgetRefusedEdit`) or
another resend starts the dialog's edit over.

## Alternatives considered

**Read the chat's cluster from the list at the press.** A deleted chat is gone from the list,
which is how the pane knows it was deleted.

**Keep the window's cluster and close the gap in `useFixWindowCluster`**, by clearing the
`chat` param when it falls back. The pane unmounts with the draft unmoved, and *Start a new one*
is never offered.

## Consequences

- A deleted chat's draft waits on its own cluster's new chat. A window on another cluster, or on
  none, does not show it until the user is back on that cluster.
- A draft whose cluster was removed moves under a key no window can select again. That loss is
  intended: the user removed the cluster the draft was about.
- *Start a new one* still waits for a live clusters list that names the window's cluster or says
  it has none, since the new chat it leaves for opens there.
- An Edit refused while its dialog is open is kept twice, by the dialog and by the entry. A
  dialog closed by its question leaving the transcript leaves the entry's copy behind, which a
  later deletion moves with the draft.
