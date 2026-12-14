---
title: Key a deleted event by its uid, and search events with LIKE
date: 2026-11-30
scope: local-server
status: Accepted
---

# Key a deleted event by its uid, and search events with LIKE

## Context

The cluster cache keeps a deleted event in `deleted_events`
([previous ADR](2026-11-30-keep-a-deleted-event-in-a-table-of-its-own.md)). That design also kept
one full-text index, `events_fts`, over both tables. To keep it consistent, an event kept one
`AUTOINCREMENT` id for its whole life, a `deleted_events` row took over its `events` row's id, and
four triggers and the `events_text` view kept the index in step.

Only KubeQuery read the index, through `rowid IN (SELECT rowid FROM events_fts(…))`. The
dashboard, GraphQL and the webview never did. [#1821](https://github.com/kubetail-org/kubetail/issues/1821)
weighed it:

- **It saved little.** Live events last about an hour in the cluster, and `deleted_events` is
  capped at 150,000 rows. In memory, a `LIKE '%…%'` scan over `reason` and `message` of 200,000
  synthetic events took about 40 to 50 ms.
- **It cost every write.** `events_fts_update` fired on every update of `events`. A recurring
  event moves `count` and `last_seen` on each report, so the writer deleted and re-inserted its
  index entry each time. `AUTOINCREMENT` wrote `sqlite_sequence` on every upsert.
- **It misled the model.** FTS5 matches whole tokens, so `events_fts('PullBackOff')` misses
  `ImagePullBackOff`, and its query syntax errors on unquoted input such as `10.0.1.5:8080` or
  `foo-bar`.

No release had shipped the cache's schema, so `0001_init.sql` could still change in place.

## Decision

The cache has no full-text index over events. `events_fts`, `events_text` and their triggers are
gone, and so is `AUTOINCREMENT`.

- **Both tables are keyed by `uid`**, `uid TEXT PRIMARY KEY`, as `objects` and `deleted_objects`
  are. A `deleted_events` row carries no id over from its `events` row.
- **A uid written again is live again.** The `events_insert_takes_deleted` trigger removes its
  `deleted_events` row.
- **The caps order by `(seq, uid)`**, as the deleted objects' count limit does, since one prune
  gives every event it removes one `seq`. `deleted_events_warning_seq` and
  `deleted_events_other_seq` hold `uid` after `seq`. The age limit selects by `rowid`, which
  `deleted_events_at` covers.
- **KubeQuery's `events` view has no `rowid`.** Its `body` is looked up by `uid`, and the prompt
  reads bodies by `uid` once the rows are picked.
- **The prompt searches with `reason = …` and `message LIKE '%…%'`.** The first matches the exact
  text and case. `LIKE` matches inside a word and ignores the case of ASCII letters only, so the
  prompt tells the model that an empty search is no proof the event never happened.

The rest of the previous ADR holds: a table of its own, no body, the three limits and the view
over both tables.

## Alternatives considered

- **Keep the index and fix its misuse in the prompt.** Quoting every term and adding prefix
  queries would make the model write FTS5 syntax right every time, and the write cost and the
  id handoff would stay.
- **Index only `deleted_events`.** The live table would still need a scan, and the prompt two
  forms of search.
- **Keep an integer `rowid` in the view.** The two tables' rowids overlap, so a deleted event
  could read a live event's body. `uid` names one event in both.

## Consequences

A search scans `reason` and `message` of every event, live and deleted: tens of milliseconds at
the caps. An event update writes only its row and indexes. A deleted event takes less space than
the 675 bytes measured with its search entry, so the caps fit the size budget with room to spare.
Adding full-text search back after `desktop/v0.1.0` takes a migration that builds the index and
its triggers, then an FTS `rebuild`.

## Revisit when

A `LIKE` search over the events grows slow enough to hold a KubeQuery call back, or the caps grow
far past 150,000.
