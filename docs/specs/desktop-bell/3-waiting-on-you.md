# Step 3 — Waiting on you

Prerequisite: step 2b on `wip/desktop-bell`. [The sequence's README](README.md) holds the decisions.

A chat whose agent waits on an approval is listed first in the bell, and keeps the dot on until it is answered.

## Design

```
Waiting on you (1)
  deploy-fix · prod-eu                         →
```

**The chat service is the second source**, registered as `chats`. `chat.Service.GetBellSection` answers `info` while any chat has a pending approval, and none otherwise. It ignores the mark: a request blocks an agent until it is answered. Its `Head` is 0, so its mark stays 0 and `BellMark` gains no field for it. Its notice rides `appdb.KeyChats`, which a chat's `awaitingApproval` already moves.

The bell state watch keeps its contract and its value. Only what lights it grows.

**The section reads `chatCollectionWatch`**, through `useChats()`, which already returns every cluster's chats: every chat with `awaitingApproval`, in every mode and on every cluster, newest `updatedAt` first. Until `useChats()`'s snapshot has landed (its `phase`), the section says *Loading…*, so a bell lit by a waiting chat never opens on *Nothing needs your attention.* A row shows the chat's title and its cluster's name, both through `VisibleText`. It shows nothing of the request: approving is a click on the request the chat draws, and nowhere else.

**A row opens its chat in this window**, in the chat's mode. A chat on another cluster switches the window's cluster first, as the cluster picker does.

**The section sits above Incidents and lists every waiting chat**, not the newest three: it has no *View all*, since no one view lists the waiting chats of every cluster. The popup scrolls when its sections outgrow it.

A monitor run never asks, so a triage never appears here.

## Tasks

| Task | Status | PR |
| --- | --- | --- |
| 1. Source | Planned | — |
| 2. Section | Planned | — |

1. **Source.** `GetBellSection`, which reads what the chat list's `awaitingApproval` reads, its notice, and its place among the service's sources.
2. **Section.** The component, the row's navigation, and its place above Incidents.

## Acceptance

- A pending approval sends `Info` on the bell state watch, and `MarkSeen` leaves it on.
- Answering it, or cancelling its chat, clears it. A new warning incident beside it sends `Warning`.
- An agent that waits under a settled answer keeps its chat listed.
- The section lists a waiting chat of another cluster, and a press opens it under that cluster.
- With four chats waiting across two clusters, the heading says four and all four are listed.
- With a chat waiting, opening the bell leaves the dot `Info`.
- With no chat waiting the section is not drawn.
- With a waiting chat the only item, a popup opened before the chat snapshot lands says *Loading…*, never *Nothing needs your attention.*
- The row draws no part of the command, path or request (`a_waiting_row_shows_nothing_of_its_request`).

## When it lands

- `apps/desktop/sidecar/internal/agent/CLAUDE.md` says the chat service is a source of the bell state, and that it ignores the mark.
- `apps/desktop/src/components/shell/CLAUDE.md`'s *The bell* lists the section and where a row opens.
- `apps/desktop/docs/security-model/commands.md` gains a row: that the bell names a waiting chat and offers no way to answer it, pinned by the acceptance test above.
