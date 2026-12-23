---
title: Hold a watch's last result at the fold
date: 2026-12-18
scope: frontend
status: Accepted
amended_by:
  - [A window names its cluster by ID in the URL](2026-12-19-a-window-names-its-cluster-by-id-in-the-url.md)
  - [Keep the permission mode on screen while it may be out of date](2026-12-23-keep-the-permission-mode-on-screen-while-it-may-be-out-of-date.md)
---

# Hold a watch's last result at the fold

## Context

A reconnect is a new subscription: the stream replays its first delivery, and
`useFoldedSubscription` folds it from nothing
([ADR: transport-status generation](2026-08-09-transport-status-generation.md)). Until the
replay landed, a hook returned no data, so a screen went blank on every redial.

A collection watch already kept its last whole list through the replay, through the reducer's
`restart`. A state watch and a keyed state watch did not. Views covered the gap one by one with
`useLastSettled`, nineteen calls that each kept the last value a hook returned while it was
whole. Three things went wrong with that.

- **A view held what its hook had already dropped**, so a hold could outlive the request it
  belonged to. A chat pane held the window's cluster through a move to another cluster, and
  drew the first cluster's chat on the second's page.
- **A view could not tell a refused replay from a slow one.** It kept drawing rows Local-Server
  had just refused to serve.
- **A held list read as a whole one.** A lookup that missed in it answered "gone", and the
  window fell back to the default cluster, or a chat read as deleted, before the replay reached
  the row.

## Decision

**The fold holds, and views hold nothing.** `stateWatchReducer` and `keyedStateWatchReducer`
carry a `restart` that returns the last value, as `collectionWatchReducer` carries one that
keeps the last whole list. `useFoldedSubscription` keeps the result on show from a reconnect's
`open` until the replay is whole, and returns the `phase` itself: a reducer's `delivery` says
whether a result is `partial`, `replaying` or `whole`. `use-last-settled.ts` is gone.

**The hold belongs to the request.** It is keyed on the request's own key, so a change of
variables or a pause holds nothing, and `reopen()` keeps it.

**A refused replay holds nothing.** `transport-status.ts` records `failedGeneration`, the
generation Local-Server last ended the subscription under. A result that was not whole under
that generation is dropped, and the phase is `failed`. A stream that was whole and then died
keeps its result as last-known. `keepRefused` keeps a refused one too, for a view that draws
the error over what it holds.

**A read that must be current opts out** with `stateWatchReducer(select, { hold: false })`: the
composer's permission modes, a new chat's sandbox default, the folder boundaries behind a
grant's wide warning, and the auth state.

**A held list answers "not known yet", never "none".** A caller that acts on a miss waits for a
list that can say so: `isAuthoritative(state, phase)`, live with a row for every item the watch
names, or `isAbsent(state, phase, id)` for a lookup by id. `useClusters()` answers
`authoritative` and `absent(id)`, `useIncidents()` answers `absent(id)`, `useActiveCluster()`
answers `known`, and `useActiveKubeContext()` resolves no context for a param a held list
lacks. A `Deleted` in a replay leaves the list on show at once, since it is a fact about now.

## Alternatives considered

**Keep the holds in views, and fix each.** Each view would need the request's key, the
refusal and the list's authority, which only the fold has. The nineteen calls had already
drifted apart.

**Hold every watch, with no opt-out.** A permission mode that changed during an outage would
draw as current, and a send naming it would be refused. A restarted Local-Server may have
signed the user out.

**Overlay the replay on the held list as it arrives.** Rows would show one by one, and a row
deleted during the outage would stay until the `Bookmark` with nothing to say it is stale. The
list swaps whole at the `Bookmark` instead, and only a `Deleted` shows early.

**Roll a second reconnect back to the list before the first.** The replay a second drop
interrupts is discarded, and the list on show is the last whole one either way.

## Consequences

- A screen keeps its rows, and its mounted state, through a redial without a hold of its own.
- `reconnecting` now covers a state watch too. A view that acts on a value, a save or a
  sign-in, tests for `live`: `useProviderCredentials()`, `useConnectors()` and `useModels()`
  answer `live` beside `snapshotComplete`, and `useMonitoringTriageModel()` beside its setting.
- A new caller that acts on a miss must ask whether the list is authoritative. Nothing fails
  if it does not: it reads a held list as whole.
- A reducer written by hand holds only if it sets `restart`, and reads as whole unless it sets
  `delivery`.
- A change of variables still lists from nothing. `routes/dashboard.tsx` keeps the last
  resolved kind through a namespace switch's first listing, the one hold a view keeps for that.

## Revisit when

A view needs the last result across a change of variables often enough that the hook should
offer it.
