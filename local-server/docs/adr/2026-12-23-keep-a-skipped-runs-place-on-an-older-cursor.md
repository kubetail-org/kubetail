---
title: Keep a skipped run's place on an older cursor
date: 2026-12-23
scope: local-server
status: Accepted
---

# Keep a skipped run's place on an older cursor

## Context

A log page skips a container run whose read fails for a moment, names it in a notice and serves the
others. A page read oldest first loses nothing: its cursor holds each stream's last line. A page
read newest first carried one position for every stream, so its `Prev` started the skipped run at
the oldest line the others gave. The run's newer lines were never read. A window with a fixed end
has no `Follow` to reach them either.

## Decision

**An older cursor holds one position, and beside it a place for each run read less far back than
that position** (`pageCursor.unread`). A place names the run by its runtime id, since a container's
previous and current runs share a name. The position never moves newer. A run loses its place once a
page reads it back to the position.

**A live window's first page splits a skipped run's lines between its two cursors.** `Follow` reads
what is newer than the page, and `Prev` what is left, so no line is on both.

The field is new in the cursor's JSON and optional, so a cursor already handed out still decodes.

## Alternatives considered

- **Hold every page at the skipped run.** Lines would stay in time order. But one failing container
  would stop a view of a hundred from scrolling back.
- **An entry for every stream, as a newer cursor holds.** It is one rule for both directions. But
  the entries are keyed by container name, which cannot tell two runs apart, and most older pages
  need no entry at all.
- **Leave a skipped run to `Follow` alone.** A window with a fixed end has none.

## Consequences

- A skipped run's lines can arrive on a page after older lines of other containers. Each container's
  own lines stay in log order.
- A run whose pod restarted while the page read it is not given a place: the next page resolves the
  pod's runs again and reads them from the position.
- A first page read oldest first with counted padding before it finds that padding in a second read.
  A run that fails in that read alone still loses the padding lines newer than where it stopped.
