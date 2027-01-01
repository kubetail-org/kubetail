---
title: Size a backward read's windows by a fixed rule
date: 2027-01-01
scope: local-server
status: Accepted
amended_by: [Give each container a flat share of a page's budget](2027-01-01-give-each-container-a-flat-share-of-a-pages-budget.md)
---

# Size a backward read's windows by a fixed rule

## Context

A backward log read is a run of windows of time, each one GET
(→ [backward log reads assume normal logs](2026-10-18-backward-reads-assume-normal-logs.md)). Each
window was sized from a rate: the saved lines above the gap, the window before, and a rolling rate
as the window streamed. A window due to hold far more than planned was stopped, written as an
island, and replaced by a search that stepped past the dense second it met and then halved
(→ [step past a dense second](2026-12-27-step-past-a-dense-second-before-halving.md)).

That was the hardest code in the read, and it backed no guarantee. What a page owes is that every
cut has an edge and that no line is lost. The rates only saved requests, and only through the
kubelet. The Cluster Agent reads a file backward and needs none of it.

## Decision

**No window is sized from a rate** (`reader.timeWindows`, `widen` and `reader.timeWindow` in
`kubelet/read.go`).

- **The first window of time reaches back ten seconds** (`defaultReach`), also after a `tailLines`
  window.
- **The next one reaches twice as far back after a window that held a line in range**, kept by the
  grep or not, **and eight times as far after one that held none**, as far as a duration goes.
  The read's lower bound or the log's first line ends it. The line the read goes on from, which
  the caller has, is no such line.
- **A wide window is stopped** once its lines in range hold what it reserved (`Limits.take`, four
  times its target), or at a second past 1 MiB. A window is wide when it starts before the second
  its end lies in. Its lines are dropped: the file holds none of them, and they prove nothing.
- **A stopped window is read again at half its reach, from the same end**: 10 seconds, 5, 2.5,
  1.25, then the one-second window. Once the stream has reached a limit, the one-second window
  comes next.
- **The one-second window is never stopped.** It reads its second whole, or a loud second ends the
  read there.

**A `tailLines` window with no whole line fails the read**, and `logsync.Tries` tries it again,
as any transient failure.

This supersedes the step past a dense second. Of the earlier ADR it replaces the paragraph on
windows sized from nearby rates. Its limits, its cuts and its loud seconds stand.

## Alternatives considered

- **Keep the rates.** They save a few requests on a quiet log and read a far burst in fewer. They
  cost a sampler, a plan, a search and the islands, in two packages.
- **Widen eight times after every window.** A busy log would meet its reservation on the second
  window, and the read would pay for a stopped one.
- **Keep a stopped window's lines as an island.** They save a later download only where a page goes
  back over them, and each later stop wrote the same lines again.
- **Start each retry at the second after the stop.** That is the rule this one replaces. It needs
  the read to remember the seconds it was stopped in.

## Consequences

- **A loud second near the point costs up to log2 of the reach in stopped windows before one
  completes**: four for a window of ten seconds.
- **A window stopped at its reservation is mostly followed by the one-second window, then the
  cut.** A stream's first window reserves its whole allowance, the smaller of 16 MiB and 64 MiB ÷
  containers. Stopped there, the stream has spent its cap, or the pool is empty unless other
  streams gave bytes back. The steps of 5, 2.5 and 1.25 seconds run only after a loud second, or
  while the pool still holds bytes.
- **So a busy view going older can move one second a page.** Take 100 containers that each log
  steadily above about 67 KB/s, read older from a bound. Ten seconds of one pass its allowance of
  about 670 KB. Each page downloads about 64 MiB, drops it, and moves back one second. It still
  ends at an edge, and no line is lost.
- **A steady loud log can pass its stream's cap before it is cut.** One stream at 450 KB/s reads
  windows of 10 and 20 seconds, 13.5 MB. The window of 40 seconds reserves the 13 MB then left
  to it and is dropped. About 27 MB are downloaded and 14 MB kept.
- **A stopped window's cost is bounded.** It has passed its reservation by less than one
  line of in-range lines. The bytes charged can be more: the lines of its first second before a
  bound inside that second, and what the buffer read ahead.
- **A window clamped to the log's first line can be read again by the same GET**, since its reach is
  halved and not its width. With the log's first line 30 minutes back, its newest 15 minutes
  silent and a loud second 20 minutes back, three GETs in a row are the same.
- **The limits count all of it**, so a page over a burst is cut sooner and the burst takes more
  pages. No line is lost: every cut has an edge.
- **A burst far past a quiet stretch costs more than log2.** A half that comes back empty widens
  the next window eight times, back onto the burst. A loud second half an hour back spends the
  stream's 16 GETs, and the next page goes on from an empty window's start.
- **A quiet log takes a few more GETs**, since a window that held one line only doubles the next.
  At one line an hour, a hundred lines under a bound take 11 GETs of the 16 a stream may send.
- **A steady log can read three times what it needs**, since a window takes no account of the
  lines still missing.

`TestABackwardReadsWindows` holds the sequence, and `TestPagesOverABurstLoseNoLine` that pages over
a burst lose no line.

## Revisit when

Pages of quiet or bursty logs are often cut at their GETs. A reader on the node (the Cluster Agent)
seeks in the file, and needs no search.
