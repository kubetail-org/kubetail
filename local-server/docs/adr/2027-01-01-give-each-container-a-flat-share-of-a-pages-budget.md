---
title: Give each container a flat share of a page's budget
date: 2027-01-01
scope: local-server
status: Accepted
---

# Give each container a flat share of a page's budget

## Context

A page's containers shared its 64 MiB through a pool
(→ [backward log reads assume normal logs](2026-10-18-backward-reads-assume-normal-logs.md)). A
container's first window spent an allowance. Each later window reserved four times a quarter of
the container's share of what the pool held, under a lock, and gave back what it did not use. A
container that finished gave its share back too.

The pool was tuning: a sparse grep over many containers took fewer pages. No guarantee rested on
it. What a page owes is a bound on its bytes, an edge at every cut, and a cursor that moves.

## Decision

**Each instance a page reads has its own budget, fixed when the page starts** (`kubelet.Limits`):
the smaller of 16 MiB and 64 MiB ÷ the instances read. Nothing is shared after that, so the limits
hold no lock. The 16 GETs stay a count per instance. An excluded instance takes no share.

- **A wide window is stopped** at the smaller of 16 MiB and what is left of the budget
  (`Limits.windowCap`).
- **A stream's first GET of a query always runs**, whatever its budget. So a page still moves when
  the division leaves an instance nothing. A try after a failure runs too.
- **Past its budget an instance keeps its reserve**: one line going newer, one second going older.
- **A tail's fill has the same budget** (`kubelet.FollowLimits`), and reads every second whole.

Of the first ADR this replaces the allowance, the pool and the reservation in the paragraph on the
limits. Of
[the fixed rule for windows](2027-01-01-size-a-backward-reads-windows-by-a-fixed-rule.md) it
replaces what stops a wide window, and the consequences that rest on the pool. The limits' sizes,
the cuts and the loud seconds stand.

## Alternatives considered

- **Keep the pool.** It saves pages where most containers are quiet. It costs reservations, counts
  of who still reads, and a lock, in every window.
- **Divide again when a container finishes.** It is the pool with fewer parts: a container's budget
  would still hang on when the others end.

## Consequences

- **A view of one busy container and 99 quiet ones takes more pages.** The busy one gets a
  hundredth of the page's bytes, about 670 KB, where the pool gave it what the others left.
  Measured on 8.9 MB of log beside 99 short ones, a grep that keeps one line in twenty takes 14
  pages going newer where it took 4, and 32 going older where it took 4, for 5% and 59% more
  bytes.
- **Going older, a container too busy for its share moves one second a page.** A wide window
  that is stopped keeps none of its lines and leaves no budget for a narrower one, so the
  one-second window alone runs. With 100 instances that starts near 67 KB a second.
- **Going newer, a second larger than the share moves one line a page** once the cursor is
  deeper into it than the share: each read starts at the second's top, and those bytes count.
  It needs more than 64 instances.
- **A page downloads less than its budget** when some of its containers need little.
- **How far an instance reads depends on its own log alone**, and on how many instances the page
  reads.

`TestAStreamReadsWithinItsBudget` holds the budget, and
`TestInstancesWithNoShareOfTheBytesAreReadToTheEnd` that pages move without one.

## Revisit when

Views of many quiet containers and a few busy ones are often slow to page.
