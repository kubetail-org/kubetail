---
title: Saved logs leave the file only through the byte budget
date: 2026-12-22
scope: local-server
status: Accepted
amended_by:
  - [Hold unread lines, and evict by position](2027-01-01-hold-unread-lines-and-evict-by-position.md)
---

# Saved logs leave the file only through the byte budget

## Context

A view shows each container's previous and current run, for pods that exist now ([show the previous
and current runs of living pods](2026-12-22-show-the-previous-and-current-runs-of-living-pods.md)).
The log file still holds the lines of deleted pods and of older runs, which no view reads. It also
kept each pod's controllers in a table, `pod_owners`, whose one use was to find a deleted pod's
streams from its workload.

## Decision

**A sweep deletes a saved line only to hold the file to its byte budget, and each stream to its share
of it.** The janitor does not ask whether a view can still read a line. It evicts what was never
read, then what was read longest ago, as [the log cache](2026-10-17-the-log-cache.md) decided. Once
a deleted pod's stream has no chunk left, a sweep removes its row.

**The file has no `pod_owners` table.** Nothing reads it, so nothing writes it.

## Alternatives considered

- **Delete the logs no view reads on each sweep.** The file would hold only what a view can show.
  Deciding what is dead takes a rule over container status, and that rule would be the one place a
  readable log could be lost for good. It would also destroy lines a later feature may want to show.

## Consequences

- A deleted pod's lines, and an older run's, stay on disk, unseen by any view, until the budget
  evicts them.
- Those lines count against the budget, so a line a view can read may be evicted before one it
  cannot.
- A feature that finds a deleted pod's streams from its workload has to record the pod's owners
  again.

## Revisit when

A view offers the saved lines of deleted pods or older runs, or those lines crowd out ones a view
reads.
