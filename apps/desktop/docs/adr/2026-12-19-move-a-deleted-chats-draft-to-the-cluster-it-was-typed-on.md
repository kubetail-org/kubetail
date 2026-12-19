---
title: Move a deleted chat's draft to the cluster it was typed on
date: 2026-12-19
scope: frontend
status: Accepted
amends: 2026-12-17-key-a-new-chats-outbox-entry-by-cluster.md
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
landed in another's composer, where Send asks it there. The window's own cluster is no guide
either way: a window draws a chat its URL names before that cluster's record arrives.

The draft is not the only text the pane can lose. A deletion unmounts the transcript and the
Edit dialog with it, whatever the dialog's send is doing.

## Decision

**An open chat's outbox entry records the chat's cluster** (`clusterID`, set by `OpenChat`
through `recordCluster` from the chat's own record, `src/lib/chat-outbox.tsx`). `moveDraft(null)`
files the draft under that cluster's new chat, whichever cluster the window is on. Text reaches
an existing chat's entry only through a composer or dialog `OpenChat` drew for a chat it had
read, so an entry with text has a cluster recorded.

**The entry mirrors the open Edit dialog's text** (`editing`, written by the dialog on every
change). The transcript clears it whenever its dialog closes — Cancel, a send that closes it, a
question another window deleted — and leaves it when the transcript unmounts, which a deletion
does. `moveDraft` carries it with the draft, as it carries a held Edit's text.

## Alternatives considered

**Read the chat's cluster from the list at the press.** A deleted chat is gone from the list,
which is how the pane knows it was deleted.

**Copy the edit into the entry when its send is refused.** The copy goes stale as the user
revises the still-open dialog, and a refusal that lands after Cancel restores an edit the user
dropped.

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
- Every keystroke in an Edit dialog writes the outbox, which every outbox reader re-renders on,
  as every keystroke in a composer already does.
