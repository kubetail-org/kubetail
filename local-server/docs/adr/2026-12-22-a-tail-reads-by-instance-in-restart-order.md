---
title: A tail reads by instance, in restart order
date: 2026-12-22
scope: local-server
status: Accepted
amended_by: [A log page is complete or an error, and a tail gives up after a limit](2026-12-23-a-log-page-is-complete-or-an-error.md)
---

# A tail reads by instance, in restart order

## Context

A container's log is one log per instance, one start-to-stop life of the container named by its
runtime id. The log file files lines that way. The kubelet cannot be asked that way: it serves the
current log or, with `previous=true`, the one before it, and a restart changes which instance each
of the two is.

A tail kept its streams by what was asked for, the current or the previous log. A view with both
sent the old instance's lines twice after a restart, a restart needed a mode of its own to read the
rest of the old instance, and the middle instance of two quick restarts was never read.

## Decision

**A tail has one reader per instance** (`instanceReader`, `reader.go`), with one watermark, whichever
sources lead to it. The resolve hands out each instance once, with its container's two ids.

**The request that serves an instance is worked out when it is made** (`stream.ask`), by comparing
the instance's id with the two ids of the latest resolve: a plain request, `previous=true`, or none.
Nothing keeps the answer, so a restart needs no mode.

**A container's instances are sent in restart order, one after another.** A reader sends nothing
while an earlier instance is being read, and once a later instance has sent a line no earlier one
sends again. A reader that holds up a later one is retired after `Service.instanceWait` with no
progress. What it could not read is a `Gap` on the container's next line.

**The order comes from the pod's status alone**: the last instance comes before the current one.

**A line's `previous` flag describes its instance, and names nothing.** It is true when a plain
request would serve another instance, as of the resolve the line was read under
(`stream.previous`), on a page and a tail alike. The source that led to the line plays no part. So
the lines of one instance say `false` before a restart and `true` after it.

## Alternatives considered

- **Order by start time or by file row.** A start time has whole seconds and can be missing, and
  rows are numbered as they were filed. Neither orders two quick restarts.
- **`seen` with an entry per instance.** The entries would grow with every restart, on the wire and
  in each page cursor. With the instances in order, a caller that holds a line of one instance was
  sent all the tail could send of the ones before it, so one line per container is enough.
- **Send the new instance at once, and the old one's rest as it comes.** The caller's `seen` would
  move back to the old instance, and a reopened tail would repeat the new one.

## Consequences

- Each line of an instance goes out once, and the middle instance of two restarts is read.
- A new instance's first lines can wait up to `instanceWait` for a previous log that stalls.
- The kubelet names no instance in its answer, and the mirror hears of a restart a moment late. A
  plain request sent in between can file the new instance's lines under the old one's id. The check
  before each write (`reading.serves`) and the trim at the old instance's end (`PutStreams`)
  narrow this and do not close it.

## Revisit when

The kubelet serves a container's log by runtime id.
