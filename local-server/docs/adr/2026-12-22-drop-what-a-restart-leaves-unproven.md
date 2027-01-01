---
title: Drop what a restart leaves unproven
date: 2026-12-22
scope: local-server
status: Accepted
amended_by: 2027-01-01-drop-from-the-next-runs-start-when-the-clock-was-set-back.md
---

# Drop what a restart leaves unproven

## Context

The kubelet serves a container's current log without saying which run wrote it. The mirror names
the run, and it lags a restart, so a read can file the next run's lines under the one that ended.
The log file trims them once it learns when the run finished, at the end of that second, since a
container's times are whole seconds.

A first restart is often immediate, so the next run can write in the same second. Its lines there
survived the trim, and a view of both runs showed them twice. The read that filed them also marked
the old run's log as beginning there, which hid the old run's own lines.

A line's moment cannot tell the two runs apart inside the second. A chunk can: its lines come from
reads of one run's log.

## Decision

**When the file first knows that a run started in the second the run before it finished in, it
drops the earlier run's chunks that start in that second**, with their lines, and clears the run's
`at_end` (`dropUnproven` in `logstore/trim.go`). The next read fills the gap from the previous log,
which is the earlier run's own.

A chunk that starts before the second stays whole: the next run had not started, so the chunk is
the earlier run's.

It happens once, at the write that gives the file both times: the first filing of the later run, or
a later one when a time came late. It touches only the run just before, since the previous log
serves no older one. The pod's status names the two runs: start times are whole seconds and can be
missing, so they give no order. From then on a page reads the earlier run through the previous log
alone, past any tailer still on that run. A tailer reads the current log, so the writer refuses its
lines for such a run, unless the chunk they go on starts before the second (`unproven`). The writer
has no pod status, so it orders the runs by start time, and by the order they were filed when that
does not tell. It drops nothing the file holds, which may be what the previous log brought back.

## Alternatives considered

- **Read the previous log first, and keep only the lines it returns.** Nothing is dropped unless
  the log answers. It needs a read of its own before every page and tail, and a mark in the file to
  say it was done. When the log cannot be read, the lines still show twice.
- **Drop a line the next run also holds.** Position and text identify a line well enough. But the
  next run's lines are not in the file yet when the earlier run is filed, and the false beginning
  would still hide the earlier run's lines.
- **Drop the whole second.** It is simpler, and loses the last lines of a run that was followed to
  its end, often the ones that say why it crashed, when the previous log is gone.

## Consequences

- The fix is in the log file, but for a page passing over a tailer left on a previous run. It
  corrects what is read after it, not what an open view was already sent: that view may show a line
  under both runs, or miss one of the earlier run's, until it is reloaded. We accept this. The
  kubelet does not say which run wrote a line, so an exact answer needs another source, such as a
  logging provider or a cluster add-on.
- A restart inside one second costs one more read of the previous log.
- A chunk that starts in the second can be the earlier run's own: read in that second before the
  next run started, or cut there by the chunk size. Its lines come back with the next read. If the
  previous log cannot be read, they are lost, and the page's `stream-skipped` notice names the
  container.
- A read checks the mirror, then saves. If another view files the later run between the two, the
  read's lines land after the drop, and a line in that second stays under both runs. We accept this:
  the moment is short, and closing it needs the file to know which log each read came from.
- A view of the previous run alone does not file the later one, so it shows the misfiled lines until
  a view reads both.
