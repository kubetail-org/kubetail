---
title: Key a new chat's outbox entry by cluster
date: 2026-12-17
scope: frontend
status: Accepted
amended_by: [Move a deleted chat's draft to the cluster it was typed on](2026-12-19-move-a-deleted-chats-draft-to-the-cluster-it-was-typed-on.md)
---

# Key a new chat's outbox entry by cluster

## Context

The [chat outbox](2026-10-17-the-chat-outbox-holds-each-chats-send-above-the-routes.md) keyed the
entry of a chat that has not started `new:<mode>`. A chat belongs to one cluster from its
creation, but that entry belonged to none: its draft stayed in the box when the window switched
cluster, and Send created the chat on whichever cluster the window was on.

*Investigate in chat* joins a draft naming a notification's cluster onto the new chat and switches
the window to that cluster. Switching again before Send asked the question on another cluster,
whose tools act there. The draft's `Cluster: <name>` line was text for the model, checked by
nothing. A draft the user typed went the same way.

This replaces the key in the outbox ADR's Decision. The rest of that ADR stands.

## Decision

**The entry of a chat that has not started is keyed `new:<mode>:<clusterID>`** (`outboxKey` in
`src/lib/chat-outbox.tsx`). Its draft, its held send and its pick wait on the cluster they were
written on, and no other cluster's composer reads them.

- `useAppendChatDraft(mode, clusterID, text)` joins text onto one cluster's new-chat draft, so
  *Investigate in chat* writes to the notification's cluster whatever the window is on.
- `moveDraft(null)` moves a deleted chat's draft to the new chat on the hook's `clusterID`, the
  window's. The notice's button waits for the clusters to load; with no cluster the draft moves
  to the clusterless entry, whose read-only box still shows it.
- With no cluster the new chat's box is read-only and its model picker is not drawn: there is no
  key to keep a draft or a pick under.
- A new chat's held send is its composer's cluster's. Retry names a cluster only for an open chat
  whose row has not yet said which cluster it is on.

## Alternatives considered

**An attachment on the entry, bound to a cluster.** The joined text is held apart from the box's
text with its cluster id, drawn as a chip, and Send stays shut on another cluster. It covers only
text joined from outside the composer, not a draft the user typed, and adds a type, a chip and a
shut Send for what the key gives by construction.

**Binding the draft to the cluster's server.** `chatSend` takes a server UID and Local-Server
refuses a send to another. The check covers one send: the chat's next turn, a resend, the
cluster's memories and its permission rules still follow the record to whatever server it
reaches. A kube-context that comes to reach another server is asked about once per cluster
([#1875](https://github.com/kubetail-org/kubetail/issues/1875)).

**Leaving the key and accepting the gap.** The same as typing a question, switching cluster and
sending. Rejected because *Investigate in chat* writes the draft for the user, about a cluster it
names.

## Consequences

- A new chat's draft cannot be sent on another cluster, typed or joined.
- A deleted chat's draft still goes where the window goes. A window that fell back to another
  cluster since the draft was typed takes it there, since an entry does not record its chat's
  cluster.
- A half-typed new-chat draft stays behind on a cluster switch, and nothing says it is waiting.
  One left on a cluster whose record is then removed cannot be reached again.
- The pick for a new chat is per cluster.
- The composer still checks a created chat's cluster before following it: a send in flight lands
  after the window may have moved on.

## Revisit when

Users lose drafts to a cluster switch often enough to want a sign that one is waiting.
