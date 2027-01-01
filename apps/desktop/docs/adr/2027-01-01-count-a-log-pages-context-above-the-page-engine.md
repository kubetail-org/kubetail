---
title: Count a log page's context above the page engine
date: 2027-01-01
scope: cross-cutting
status: Accepted
---

# Count a log page's context above the page engine

## Context

Amends [Pad a log window by a span of time](2027-01-01-pad-a-log-window-by-a-span-of-time.md): the
engine keeps that rule, and the log service takes a count above it.

People and the model ask for context as "ten lines before and after". A span does not answer that.
On a quiet log `PT30S` shows nothing, and on a busy one it shows thousands of lines. A count inside
the engine needs an edge and counters in every cursor and a count shared across pages. Joining
whole pages needs none of them.

## Decision

**`Service.Fetch` takes `Before` and `After` as 0 to 100 lines, and builds them from ordinary first
pages** (`services/logs/context.go`). For a range from S to U, the lines after are a first page from
U+1ns, oldest first, and the lines before are a last page up to S−1ns, newest first. Neither has a
grep. A line's place is its timestamp, so no line is on two pages. The page engine beneath is never
sent a count. `LogsRead` and GraphQL's `logsFetch` both pass theirs to `Fetch`.

- **A side is read on the page that reaches its end of the range**: `Before` with no `Prev`, `After`
  with no `Next` and no `Follow`. So nothing is remembered between calls: a caller sends the count
  again beside each cursor. The cursors answered are the range's own.
- **Beside a cursor, only the side that page reads toward is read.** A poll of a quiet live range has
  no `Prev` either, and would give the lines before it each time.
- **The range comes first.** The context gets what the range leaves of `MaxPageBytes`, each side a
  share. `LogsRead` alone trims lines of context that do not fit its answer.
- **A side with fewer lines than asked for says why**, in a `padding-short` notice. A failed side
  keeps the range's lines. A container one read fails on is left out of the next, and a side short
  without it says so rather than that no line is left. That container is not excluded from the
  view: the side's own notice names it, and the range's cursors still read it. A server move
  refuses the call.
- **The response counts nothing per side.** A line is context when it is stamped outside the echoed
  bounds.
- **A tail takes no count.** It has no range to be around.

## Alternatives considered

- **A duration alone.** The caller has to guess how much time ten lines take, and ask again.
- **The count in the page engine.** Its cost is in the ADR this amends.
- **The composition in `LogsRead`.** GraphQL then has no count, and a second caller would write it
  again.
- **The context on every page.** A page in the middle of a range would show lines far from its own,
  and each page would repeat them.
- **Context around each match of a grep.** It needs a read for each match. A caller reads around one
  match by its timestamp.

## Consequences

A page with both sides is three reads, under the caller's one deadline. The context is read after
the range, so on a log still being written the two are not one snapshot. `LogsRead` reads the range
alone until it fits its answer, then once more with the count, so a slow side cannot lose a range
already read. That is one more range page for each call with a count, normally from the log file.
Its stored action keeps a count in
the `lines` field `LogsPadding` already has, so the contract stays `logsread/v1`.

## Revisit when

The Cluster Agent, which reads the log file on the node, can give the lines around each match in
one read.
