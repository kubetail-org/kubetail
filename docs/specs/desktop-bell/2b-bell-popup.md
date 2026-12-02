# Step 2b — Bell popup

Prerequisite: step 1 on `wip/desktop-bell`. [The sequence's README](README.md) holds the decisions.

The bell's popup becomes a summary with a section per kind of item, and its number becomes the dot. This step builds the frame and the Incidents section.

## Design

```
Notifications
──────────────────────────────────────────
Incidents (2 open)
  CrashLoopBackOff · Deployment default/web    →
  PodPending · Job jobs/etl                    →
  Since you were away: 1 resolved
  ImagePullBackOff · Deployment api/gw  Resolved →
                                      View all →
```

**The popup is a list of sections.** A section has a heading with its count, its newest three items and, where its source has a fuller view, a link to it. A section with no fuller view lists all its items. An empty section is not drawn. A section whose snapshot has not landed says *Loading…*. Once every section's snapshot has landed and every section is empty, the popup says *Nothing needs your attention.*, above the line of each target that is off or cannot be read, as now.

**The dot is the bell state's.** A new hook, `useBellStateWatch` in `src/lib/bell.tsx`, folds `bellStateWatch` with `stateWatchReducer`. The bell draws a dot in the colour of `newSeverity` and no number. Before the first frame it draws none. Its accessible name is `Notifications`, `Notifications: new critical`, `Notifications: new warning` or `Notifications: new information`.

**Opening the bell marks it seen; closing it does nothing.** On open, the bell sends `bellSeenMark` once and holds the mark it returns as the open's *away mark* until the popup closes, so what is listed as new stays while the user reads it. Until the result arrives the Incidents section says *Loading…*. The window never supplies a mark of its own: one opened before its first frame, or beside a window that has just marked the bell, gets the mark its own open replaced.

- *A change after the mark* is listed live while the popup is open, lights the dot again, and stays new until the next open.
- *A refused open*, where the mutation returns an error, marked nothing: the popup lists the open incidents and no *Since you were away*, and the dot stays.
- *An open whose reply is lost* has marked the bell all the same: what it would have listed under *Since you were away* is seen, and the next open does not list it.

**The Incidents section** reads `IncidentsProvider`, as the bell does now.

- *Open*: the counted incidents that are open, newest start first, the newest three. The heading counts them all.
- *Since you were away*: the counted incidents that are not open and either ended `Resolved` past the away mark or whose triage finished `Done` past it, newest change first, the newest three. A `Stopped` or `Stale` ending is never news on its own: such an incident is listed only for its triage, marked *Triage finished* alone. A `Resolved` one is marked *Resolved*, *Triage finished* or both. Its line counts them all.
- The two lists are capped apart, so older open incidents never push a new resolution out of view.
- An open incident whose triage finished `Done` past the away mark is marked *Triage finished*. A `Failed` triage is never marked.
- "Past the away mark" compares a position in `Incident.news` with the mark's `incidents`, as `BigInt`s, by `isNewSince(incident, mark)` and its kin in `src/lib/incidents.tsx`, never a time.
- *View all* opens the Incidents dialog on none; a row opens it on its incident.

**The counting rule is one function**, `isCounted(incident)` in `src/lib/incidents.tsx`: `alertedAt` is set and `dismissed` is false. It replaces the bell's `!baseline` filter and its *Dismissed by triage* line.

**Each section is its own component** under `app-bar/notifications/`, so step 3 adds a section without touching another's. Every string a target returned goes through `VisibleText`.

The design library has no screen for the popup: it is built from the popover and list-row tokens the bell uses now, and the dot's three colours are tokens.

## Tasks

| Task | Status | PR |
| --- | --- | --- |
| 1. Dot | Planned | — |
| 2. Sections | Planned | — |
| 3. Away | Planned | — |

1. **Dot.** The hook, the dot and the accessible name, and the mark on open. The number goes.
2. **Sections.** The section frame, the Incidents section over `isCounted`, and the empty state.
3. **Away.** The away mark from the mutation's result, the *Since you were away* list and the *Triage finished* mark.

## Acceptance

- The bell draws the dot of each severity, none without one, and never a number.
- Opening the bell sends `bellSeenMark` once, and closing it sends nothing. A frame that clears the severity clears the dot with the popup closed.
- With the monitor's head at 41, an open marks 41. A resolution numbered 42 while the popup is open is listed live and relights the dot; after the close the dot stays, and the next open returns 41 as its away mark and lists the resolution under *Since you were away*.
- A popup opened before the first frame lists under *Since you were away* only what ended past the mark its mutation returned.
- Two windows opened one after the other, before either sees the watch's next frame: the second lists nothing the first listed under *Since you were away*.
- A refused `bellSeenMark` leaves the open incidents listed, no *Since you were away* and the dot on: the next open lists the resolution that happened while the user was away.
- A `bellSeenMark` committed with its reply lost: the dot clears, and the next open does not list what ended before it.
- A `baseline` incident, one never alerted and one a manual triage dismissed are not listed and not counted, even after a later automatic triage. One an automatic triage dismissed after it alerted is listed.
- A triage that failed past the away mark is not marked *Triage finished*.
- An incident that ended `Resolved` after the away mark is listed under *Since you were away* while the popup stays open, and is gone at the next open. One that ended `Stopped` or `Stale` is not listed for its ending, and is listed as *Triage finished* alone when its triage finished `Done` past the mark.
- With three older open incidents and one resolved past the mark, the resolution has a row.
- A resolved incident, already seen, whose triage then finishes lights a blue dot and is listed under *Since you were away* as *Triage finished*: the popup is never empty under a dot.
- An incident that alerts while the popup is open is listed, and stays new after the close.
- With no counted incident and none resolved while away, the section is not drawn.
- A target's label and a subject's label holding a control character are spelled out.
- Before the incident snapshots land the popup says *Loading…*.

## When it lands

- `apps/desktop/src/components/shell/CLAUDE.md`'s *The bell* says what a section is, that the dot is the bell state's, and when the bell marks itself seen. It names `src/lib/bell.tsx` among what the area owns.
- `apps/desktop/src/components/monitoring/CLAUDE.md` says the bell lists the counted incidents (`isCounted`), in place of the line on `baseline`.
- `apps/desktop/design/CLAUDE.md`, if the dot's colours add tokens.
