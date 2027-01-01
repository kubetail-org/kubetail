---
title: Start a log tail from Since or a cursor
date: 2027-01-01
scope: cross-cutting
status: Accepted
---

# Start a log tail from Since or a cursor

## Context

Amends [A log read is a window over a range](2026-10-23-a-log-read-is-a-window-over-a-range.md): its
point that a follow, now called a tail, starts from now, `Since`, or a page's `Next` or `Follow`.

A tail that named no start began each instance at the newest line its log held. No caller opened one.
The viewer goes on from the page it shows, so it sends that page's cursor. `LogsWatch` sends the
current time as `Since` when the model names no time.

The unused start had rules of its own. A pod that joined later was read from the tail's opening by
another clock than the other instances. A resume was approximate, since the caller did not hold the
line each instance started at.

## Decision

**A tail names exactly one start: `Since`, or a page's `Next` or `Follow` as `Cursor`.**
`TailFromCursor` refuses a request with neither as `conflicting-parameters`, as it refuses one with
both. `LogsTailInput` says so. A caller that wants new lines alone sends the current time as `Since`.

## Alternatives considered

- **Keep the start from now.** It is exact on a node whose clock is wrong, which `Since` is not. No
  caller used it, and it cost a branch in opening and in catching up, a read of the file for each
  instance, and a resume that could not be exact.
- **Take a request with neither as `Since` at the current time.** The caller would not know which
  moment to send again when it resumes, and a request that forgot its start would look like one
  that meant it.

## Consequences

- Every start is a moment or a position the caller holds, so a resume sends the same start again.
- "New lines alone" is judged by each node's clock. On a node whose clock is behind, a tail from the
  current time leaves out new lines until that clock reaches `Since`. `LogsWatch` already reads so.

## Revisit when

A caller needs each instance's newest line as its start, whatever its node's clock says.
