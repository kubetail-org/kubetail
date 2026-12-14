---
title: Name a cache column after its Kubernetes field, by one convention
date: 2026-12-07
scope: local-server
status: Superseded by [2026-12-07-name-a-sqlite-column-by-one-convention-in-all-three-databases](2026-12-07-name-a-sqlite-column-by-one-convention-in-all-three-databases.md)
---

# Name a cache column after its Kubernetes field, by one convention

## Context

The cache's schema (`kubestore/migrations/0001_init.sql`) grew a table at a time, and its column
names drifted ([#2131](https://github.com/kubetail-org/kubetail/issues/2131)). One concept had
several names: Kubernetes' `restartCount` was `restart_count` in `objects` and `restarts` in
`containers`, and KubeQuery's `objects` view renamed the counts again, to `ready`, `total` and
`restarts`. Some columns abbreviated the field they held (`involved_ns`, a selector term's `op`
and `vals`). Most times ended in `_at`, but an event's were `first_seen` and `last_seen`.

SQLite has no boolean type. A flag is an `INTEGER`, and its name is the only sign of what it holds.
Most flags were bare (`init`, `sidecar`, `ready`, `relisted`), while `is_controller` and `is_crd`
took a prefix. Several bare names read as something else: `init` as a command, `sidecar` as a
container's name, the `owners` view's `controller` as an owner's name or uid.

KubeQuery's views are a contract the model reads, so every inconsistency there is a guess the model
has to make. `desktop/v0.1.0` had not shipped, so `0001_init.sql` could still change.

## Decision

**A column takes its Kubernetes field's name, in snake_case**, unless the name disambiguates or
flattens one: `running_image` beside the spec's `image`, `last_reason` from
`lastState.terminated.reason`, `owner_uid`, `cpu_request`. An abbreviation is spelled out.
`values_json` holds a selector term's `values`, a word SQLite reserves.

**A name says what kind of value the column holds.** A time ends in `_at`. A count ends in
`_count`. A flag starts with `is_`, or with `has_` when it says something is present, and a `CHECK`
holds it to 0 or 1. A column that stores JSON ends in `_json`: `raw_json`, `schema_json`,
`printer_columns_json`, `changes_json`.

**A write's position has two names, for two things.** `write_seq` is on a row that is rewritten
in place (`objects`, `events`): the position of the last write that changed it. `seq` is on a row
that is written once (a history, `spec_changes`, `deleted_objects`, `deleted_events`, `deletes`):
the position of the write that made it. Both come from the counter in `cluster_seq`.

**KubeQuery's views expose each column under its table's name.** A column a view computes follows
the same rules: the `refs` view's flag is `is_to_kind_listed`. The Go fields that carry a column
take its name too (`statusReading.RestartCount`, `containerRow.IsInit`).

The cluster guide (`internal/services/cluster/CLAUDE.md`) states the convention.

## Alternatives considered

- **Bare flags throughout**, dropping `is_` from `is_controller` and `is_crd`. Shorter, but a bare
  `init`, `sidecar` or `controller` reads as a name or a command, and nothing in SQLite says the
  column is a flag.
- **Kubernetes' names verbatim**, `restartCount` and `involvedObject.namespace`. SQL is
  conventionally snake_case, every other column already was, and a quoted mixed-case name is a
  trap in every query the model writes.
- **Keep the views' own names** and rename only the tables. A view that renames a column gives one
  value two names, which is what made `restarts` ambiguous in the first place.

## Consequences

One rule names every column, so a new one has an obvious name and a reviewer can check it.
KubeQuery's prompt and its views use one name per value.

A rename after `desktop/v0.1.0` is a migration and a change to the prompt's contract, so the
convention binds from now on: a new column follows it, and an old one keeps its name until a
migration has another reason to touch it.

Names that disambiguate or flatten (`running_image`, the `last_*` columns, `created_at`) and the
event columns that follow one API's naming (`involved_*` from core/v1, `reporting_controller` from
events.k8s.io) are exceptions by this rule, not drift. So is an event's `count`: it is the field's
whole name in Kubernetes, and the first rule wins over the suffix. The views' `body`, `last_body`
and `labels` are JSON a view builds, not a stored column, and take no suffix.
