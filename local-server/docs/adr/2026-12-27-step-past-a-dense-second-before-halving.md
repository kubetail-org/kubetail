---
title: Step past a dense second before halving toward the point
date: 2026-12-27
scope: local-server
status: Superseded by [size-a-backward-reads-windows-by-a-fixed-rule](2027-01-01-size-a-backward-reads-windows-by-a-fixed-rule.md)
---

# Step past a dense second before halving toward the point

## Context

A backward log read is a run of windows of time, each one GET
(→ [backward log reads assume normal logs](2026-10-18-backward-reads-assume-normal-logs.md)). A
window due to hold far more than planned is stopped. Stopped in its first second, it was halved
toward the point, on the reasoning that a dense stretch begins there and its newest second lies
somewhere before the point.

Most dense seconds stand alone: a start-up banner, a stack trace, a batch job's report, then
silence. For those the halving is slow. The half nearer the point is empty, and an empty window
widens the next one eight times, back to the dense second, where it is stopped again. Each halving
costs two GETs, and the second learns nothing. 500 lines at one moment, read from half an hour
later, took 25 GETs, past the 16 a stream may send for one query, so the page was cut before it
read the burst. Each stop also downloaded the same first lines and wrote them as an island again.

## Decision

**A second a window was stopped in is dense, and the read keeps the newest one as `dense`**
(`reader.timeWindows` and `reader.replace` in `kubelet/read.go`). A window that would cross it
starts at the second after instead, or, once the read has every line from there, is the
one-second window at it. An older dense second is forgotten, and found again by a stop.

**A stopped window is replaced from the second after its stop, wherever in the window that was.**
A dense second most often stands alone, and then the next window reads the quiet stretch past it
whole.

**While the read searches past a dense second, a stopped window is halved toward the point.** A
window searches when it replaced a stopped one, or was moved to the second after `dense`. A stop
then shows that the dense seconds run on, close together or apart.

- **A dense second alone costs three GETs**: the window stopped in it, the window from the second
  after, and the one-second window. The same 500 lines take 7 GETs.
- **A dense stretch is still found by halving**, in about as many GETs as before.
- **Dense seconds a second apart are found by halving too.** Stepping from each to the next would
  cost a GET a second.

This replaces one clause of the earlier ADR's decision: "replaced from the second after its stop,
or halved when stopped in its first second". The rest of it stands.

## Alternatives considered

- **Always step to the second after the stop.** A dense stretch of a minute, or bursts every
  other second, would cost a GET a second.
- **Step once, at the first stop in a first second, and keep the rest as it was.** A window
  stopped in a middle second still stepped, so bursts a second apart cost a GET each: 500 lines
  every two seconds for a minute spent the stream's 16 GETs before a window completed.
- **Halve without going back to the dense second**, one GET a halving. It still costs eleven GETs
  for half an hour of silence, where the step costs two.
- **Raise the 16 GETs.** Each GET makes the node scan the file from its first byte. The limit is
  what bounds that, and the wasted GETs would stay wasted.
- **Stop projecting a burst's rate over the stretch left.** A window that is not stopped reads a
  real dense stretch whole, which is what the stop prevents.

## Consequences

Scrolling up onto a burst after a quiet stretch reads it in one page.

The rule is tuned for that case and no further. Several bursts with quiet between them can cost a
few GETs more than halving alone did, where a half the search tries is empty, and a log of them
after a long silence can pass 16 GETs and cut the page. The page then goes on from an empty
window's start, so a cut costs the user a page, not lines.

## Revisit when

Pages cut on bursty logs turn out to be common. A reader on the node (the Cluster Agent) seeks
and greps the file, and needs no search.
