---
title: A log page is complete or an error, and a tail gives up after a limit
date: 2026-12-23
scope: local-server
status: Accepted
---

# A log page is complete or an error, and a tail gives up after a limit

## Context

A page merges its containers by time. When one container's read failed, the page went on without it
and said so in a `stream-skipped` notice. The container's lines came on a later page, after newer
lines, or, for a previous run the pages had passed, on none. So a page could not say that the lines
between its first and its last were all there were, and a reader had to notice a line of small text
to know it.

A tail from the past sent each container's old lines as they were read, so they arrived out of time
order. And a tail tried a failing container for ever, without a word.

## Decision

**A page is complete or it is an error.** Every line Kubetail can read between a page's first and
last line is on it, in time order. A container whose read fails is tried three times
(`Service.pageWaits`), from where it broke. One that still fails refuses the page with
`read-failed`, which names the container (`refusal.Stream`). There is no cursor on an error: the
same request, sent again, misses nothing.

**What is not a failure leaves the page complete.** A deleted pod, a container yet to start, a
previous log the node no longer has and a container the user may not read (403) are answers.
`stream.failed` is the one test. The last two are named in a notice. A page of nothing but 403s is
`unauthorized`.

**A read the server does not answer in 30 seconds fails** (`Service.answerWait`,
`kubelet.ErrNoAnswer`), as a 503 does. A page's tries and a tail's outage count it like any other
failure, so a server that hangs ends a page or a tail as one that refuses does.

**A tail catches up in time order, then goes live.** It reads the lines stamped before it opened as
pages (`cursorTail.catchUp`), under a page's rules, and opens its readers where the last page
stopped. Its end is the moment the tail opened, so it always gets there.

**A live tail goes on through an outage, for two minutes** (`Service.outageLimit`). It names the
container in one notice, keeps sending the others' lines and tries again under its backoff. A try
has worked once it brings a line, or stays connected for ten seconds (`Service.steady`). An outage
past the limit ends the tail with `read-failed`. An answer that explains nothing ends it at once.

**The limit is for a container's newest run.** An older run that a newer one waits for keeps the
rule of [a tail reads by instance](2026-12-22-a-tail-reads-by-instance-in-restart-order.md): it is
retired after `instanceWait`, and the tail goes on.

This replaces a part of two decisions. [Show the previous and current runs of living
pods](2026-12-22-show-the-previous-and-current-runs-of-living-pods.md) let a page go on with the
current run when the previous one's log failed for a moment. A tail reads by instance let a failing
reader try without end.

## Alternatives considered

- **Keep skipping, and make the notice louder.** The lines would still be missing from the middle
  of the page, and an agent that reads a page has no way to see a hole.
- **Cut the page at the failed container's last line.** The page would be complete as far as it
  went, but one broken container would hold every page at the same line with no reason given.
- **End a tail at the first failure, as a page does.** A live tail is not in time order, so a
  container that drops out for a moment breaks nothing: its lines come when it is back.
- **Try for ever and only say so.** A tail nobody watches would look healthy while a container's
  lines were missing.
- **Count tries, not time.** A try that hangs would never be counted.

## Consequences

- One container that cannot be read keeps a whole view from loading until it recovers or leaves the
  view. The error names it.
- A page over a failing container answers later, by up to the waits.
- A 200 that breaks after a line starts a new outage each time, so a tail over such a container
  sends a notice an outage and does not end.
- A connection Kubetail itself replaces starts no outage: no container failed.
- `read-failed` is the one `Ended` after which tailing again can work.

## Revisit when

A view can be read without one of its containers by the user's choice.
