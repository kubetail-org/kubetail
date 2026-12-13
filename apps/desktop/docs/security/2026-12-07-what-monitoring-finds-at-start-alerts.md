# Security record — What monitoring finds at start alerts, 7 December 2026

**Subject:** the monitor's baseline is removed. An incident's first occurrence alerts, or, with
automatic triage on, queues its triage, whether or not the failure predates monitoring. The rule is
`monitor/alert.go`; the decision is [ADR: alert at an incident's first occurrence, with no
baseline](../adr/2026-12-07-alert-at-an-incidents-first-occurrence-with-no-baseline.md). It changes
what [automatic triage](2026-11-28-automatic-triage.md) recorded as *A baseline occurrence is never
triaged unasked*; the model drops that protection, MON-6.

## What widens

**Automatic triage runs on what a cluster already has wrong.** With the setting on, turning
monitoring on, or a target reaching a new server, queues a triage for each failure present once it
has held for its open-after. A cluster with a backlog spends model calls unasked at once.

## What holds it

- **The cap bounds the spend.** At most 6 automatic triages start per target per hour (MON-5). One
  the cap refuses fails `cap_reached` and alerts its incident untriaged, so a backlog past the cap,
  and a new failure in that hour, still reaches the user
  (`TestTheSeventhAutomaticTriageOfAnHourTakesNoRun`).
- **Off is still the default.** With the setting unset no run starts without the user's press
  (MON-1, `TestNoTriageStartsUnaskedWhileAutomaticTriageIsOff`).
- **The occurrences that queue are fixed.** The one that opens an incident and its third queue a
  triage; no other does (`TestAnOccurrenceAlertsOrQueuesByTheRule`,
  `TestTheFirstAndThirdOccurrencesQueueATriage`).

## What narrows

Nothing a model or a cluster controls. A failure present at start now reaches the user as a
notification, which it never did.

## Residuals

- The cap is per target: many targets turned on at once can each spend 6 triages in their first
  hour.
