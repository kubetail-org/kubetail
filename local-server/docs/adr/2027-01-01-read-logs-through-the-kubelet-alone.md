---
title: Read logs through the kubelet alone
date: 2027-01-01
scope: local-server
status: Accepted
---

# Read logs through the kubelet alone

## Context

Amends [Keep a cluster cache's log lines in a file of its own, evicted by
read](2026-10-17-the-log-cache.md): its points that backends are tiered and that a chunk records
the grep pattern its fill ran under.

The log cache was built for several backends, tried in order, and for backends that grep on their
side. Only one was built, the kubelet, and it never greps. The rest was code with no caller:
`Service` held a list of backends with one entry, a gap carried the tier that should fill it, and
the filler threaded that tier through every read, handing a gap to a next tier that was never
there. A chunk carried a pattern that no fill set, and every chunk statement took one. Anyone
changing a read path had to understand all of it.

Step 0 of the logging refactor (`docs/specs/logging-refactor/`) removed the old page and tail
engine, and with it the code that passed tiers and patterns around. #2830 removed what was left in
`logstore`.

## Decision

**Local-Server reads logs through one backend, the kubelet, and the kubelet never greps.**

- **A gap is lost or not, with no tier.** `Gap.Lost` is set when the gap lies older than an
  at-beginning chunk, past an at-end chunk, or in a stream the kubelet does not serve.
  `CoverageOf` takes `served`, whether the kubelet serves the stream, in place of a list of
  backends. That is the old rule with one backend.
- **A chunk has no pattern.** It holds every line the kubelet served between its edges. Grep stays
  a Go filter over each stream's walk. `Store.Chunks` and `Reader.Chunks` take no pattern.
- **A chunk names no backend.** `Fill`, `Chunk` and `Store.OpenTail` carry none.
- **The schema keeps the `pattern` and `backend` columns**, written as `''` and `'kubelet'`. The
  chunk statements filter on `pattern = ''`, so the unique index
  `(stream_id, pattern, from_ns, from_ord)` still serves them. No release wrote a labelled chunk
  or another backend's name, so a file a release wrote opens and reads as before.

## Alternatives considered

- **Keep the tiers and the pattern as room for a later backend**, as the log cache decided. They
  cost every reader of a read path and were exercised only by tests of a backend that does not
  exist. A later backend such as the Cluster Agent offers seek, instance ids and rotated files;
  an interface built for it is designed around those, not around a tier list shaped for the
  kubelet.
- **A migration that drops the two columns.** A shipped migration is never edited, so it would be
  a new one, with its own test, to remove two columns that cost nothing but their fixed values.
- **Keep a backend field on `Fill` and `Chunk`**, written as `kubelet`. A field that can hold one
  value has no job.

## Consequences

The read paths lose a parameter each, and the tests that existed only for a second backend or a
labelled chunk are gone. `TestTheFileKeepsItsInvariant` holds the same invariant with one
backend: no chunk is missing a line the kubelet served into its range. No page or tail answers
differently.

The two columns stay in every file with fixed values. A reader of the schema learns from its
comments what they were for, not from the code.

## Revisit when

A second backend is built, such as the Cluster Agent. Its interface, and whether it needs a
backend or a pattern on a chunk, is designed then; the columns are there if it does.
