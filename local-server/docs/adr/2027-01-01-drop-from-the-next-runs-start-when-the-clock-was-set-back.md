---
title: Drop from the next run's start when the clock was set back
date: 2027-01-01
scope: local-server
status: Accepted
---

# Drop from the next run's start when the clock was set back

## Context

Amends [Drop what a restart leaves unproven](2026-12-22-drop-what-a-restart-leaves-unproven.md),
which drops an earlier run's chunks that start in the second it finished in, once the file knows
that the next run started in that second.

A node's clock can be set back between two runs. The next run then starts in a second before the
one the earlier run finished in, and its lines lie inside the earlier run's time. A read under a
lagging mirror files them under the earlier run, as the restart inside one second does. The trim
keeps them, since they lie before the finish. The drop did not apply, since the next run did not
start in the finish second. A later page for the earlier run was answered from the file with the
next run's lines.

## Decision

**When the file knows that a run started in or before the second the run before it finished in,
it drops the earlier run's chunks that start in or past the second the later run started in**,
with their lines, and clears the run's `at_end` (`dropUnproven` in `logstore/trim.go`). A restart
inside one second is the case where the two seconds are the same. The pod's status names the two
runs, as before: their start times do not order them once the clock was set back.

The writer still refuses a read of the plain log only from a finish second a later run started in
(`unproven`). **A tail whose open chunk the drop deleted goes on in a chunk of its own**
(`chunkGone` in `logstore/writer.go`), as after a trim: extending the deleted chunk would claim its
start, its beginning and the lines it lost.

## Alternatives considered

- **Refuse stale writes from the next run's start as well.** The writer has no pod status and
  orders runs by start time, which a clock set back can reverse or put in one second: it would
  refuse the next run's own lines. Keeping the pod's order in the file instead needs a link per
  restart that every filing keeps whole, including a restart whose status the file never saw, and
  that outlives the rows it joins.
- **Drop the earlier run's lines from its start.** It needs no start of the next run, but drops
  every chunk a read of the earlier run's own log filed before the next run existed.

## Consequences

- A read of the plain log for the earlier run that is in flight when the drop runs can still
  file the next run's lines after it, when the clock was set back. Inside one second the writer
  refuses such a read; from an earlier second it does not, since it orders runs by start time,
  which a clock set back can reverse. We accept this. Closing it needs the file to know which log
  each read came from.
- The drop can take the earlier run's own lines from the next run's start second to its finish:
  any chunk starting there, whether a read of the previous log or a tail filed it. The gap is read
  again from the previous log, which brings them back only while it still holds them. A previous
  log that cannot be read is named in the page's `stream-skipped` notice; one rotated past them
  answers without them, and they are lost silently. Inside one second this cost is that second; on
  a clock set back it is the whole stretch.
- A clock set back past the earlier run's start drops every chunk of it that starts in or after
  the next run's start second.
- Every matched restart clears the earlier run's `at_end`, even when it drops no chunk, so a page
  reads the end of its log once more.
- A file that misfiled lines this way before this change keeps them when it already holds both
  times: the drop runs only at the filing that first gives the file both.
