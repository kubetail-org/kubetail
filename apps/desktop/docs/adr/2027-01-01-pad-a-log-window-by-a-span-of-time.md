---
title: Pad a log window by a span of time
date: 2027-01-01
scope: cross-cutting
status: Accepted
amended_by: 2027-01-01-count-a-log-pages-context-above-the-page-engine.md
---

# Pad a log window by a span of time

## Context

Amends [A log read is a window over a range](2026-10-23-a-log-read-is-a-window-over-a-range.md):
its point that a window's `Before` and `After` are each a count of lines or a span.

Where a span of padding ends is known before a page reads. Where a count ends is known only once
the lines are read, across every container of the view. So a count needed a second read on the
first page, an edge and two counters in the page cursor, a share of the download budget and a
notice for a count that came up short. That was 40% of `position.go` and 28% of `fetch.go`, by
estimate, and it drew its own bugs (#2944, #2949). Only the model's `LogsRead` sends padding. The
viewer sends none.

## Decision

**The page engine pads by a span of time alone, 0 to 7 days.** Its `checkWindow` refuses a count of
lines: a window with one is `bad-padding`, and a page cursor that holds one is `cursor-invalid`. A
count is the service's, composed above the engine from pages that hold none: [Count a log page's
context above the page engine](2027-01-01-count-a-log-pages-context-above-the-page-engine.md).

## Alternatives considered

- **Keep the count in the engine.** "Ten lines before" is easier to ask for than a span, and always shows
  something on a quiet log. It does not pay for the code it takes in every page and cursor.
- **Turn a count into a span.** The service cannot know how much time ten lines take without
  reading them, which is the cost to avoid.
- **No count anywhere.** A short span shows nothing on a quiet log, so a caller has to ask again
  with a longer one.

## Consequences

A window's two edges are moments, known when its first page is resolved. No cursor, reader or read
budget knows of a count.

## Revisit when

The Cluster Agent, which reads the log file on the node, can give the lines around a match whatever
their time.
