---
title: Send a tail's instances as they are read
date: 2027-01-01
scope: local-server
status: Accepted
---

# Send a tail's instances as they are read

## Context

Supersedes [A tail reads by instance, in restart
order](2026-12-22-a-tail-reads-by-instance-in-restart-order.md). That ADR decided two things: a
tail has one reader per container instance, and a container's instances are sent one after another,
in restart order.

The second half made a later instance's reader wait for the earlier one's. While the node could not
serve the earlier instance's log, the new instance's lines were held, though the tail had them: for
the two minutes an outage runs, and for longer behind a read that was only slow. They are the lines
a person watching a restart wants most.

The wait also cost a mechanism of its own: a turn per container, a held state, a timer that woke the
reader that held others up, and a rule for each way a reader can stop so that the turn passed on. A
missed case left an instance silent for good.

Each record names its instance, so a caller can tell the lines of two instances apart whatever order
they come in.

## Decision

**A tail has one reader per instance, whichever sources lead to it.** The request that serves an
instance is worked out when it is made (`stream.ask`), from its container's two ids in the latest
resolve. A line's `previous` flag describes its instance as of that resolve. These stay as they
were.

**Live, a reader with a walk to make makes it.** No reader waits on another instance of its
container (`tail.takeTurn`). Lines keep log order within an instance, and have no order between two.
The tail holds its readers by instance (`tail.byKey`), with no order among a container's.

Catching up is paging, and still merges instances by timestamp.

## Alternatives considered

- **Keep restart order.** It reads well when both logs are served at once. When the earlier one is
  not, it holds back lines the tail has.
- **Wait for the earlier instance for a short time, then go on.** The order would hold most of the
  time, so a caller would still have to handle the other order. It keeps the whole mechanism and
  adds a limit to choose.
- **Sort the instances in the caller.** A caller that wants restart order can group lines by
  instance. That needs nothing from the tail, so it is left to the caller.

## Consequences

- A new instance's lines are sent at once, whatever state the earlier one's log is in.
- The order between two instances is lost in an ordinary restart too, not only in an outage: when
  the earlier instance's last read is slower than the later one's first, the earlier one's last
  lines come after the later one's first.
- A caller cannot take a line of a later instance to mean that the earlier one is finished. To
  resume, it keeps the last line of each instance.
- The turn, the held state and the timer are gone.

## Revisit when

A caller needs restart order and cannot get it from the instance each record names.
