---
title: Name a SQLite column by one convention in all three databases
date: 2026-12-07
scope: local-server
status: Accepted
---

# Name a SQLite column by one convention in all three databases

## Context

[Name a cache column after its Kubernetes field, by one
convention](2026-12-07-name-a-cache-column-after-its-kubernetes-field-by-one-convention.md) gave
the cluster cache one naming rule, stated in the cluster guide. The Local Server keeps two more SQLite
files that ship in the same release, `app.db` and the log cache, and neither followed it
([#2136](https://github.com/kubetail-org/kubetail/issues/2136)). Most of their flags were bare
(`enabled`, `sandboxed`, `open`), and `baseline` read as a value beside
`monitor_targets.baselines`, a JSON object of times. No column that stored JSON said so. The log
cache's `read_at_ms` was the one time with a unit, in a file whose every other moment was
nanoseconds. Its streams named a pod, a node and a container `pod`, `node` and `container`, where
the cache has `node_name`. Token counts were `input_tokens` and its like, an ordinal was `seq` in
one table and `number` in another, and most `app.db` indexes ended in `_idx` where the cache's did
not.

An agent that edits `app.db` or the log cache never loads the cluster guide, so the rule did not
reach the code that broke it. `desktop/v0.1.0` had not shipped, so each `0001_init.sql` could
still change.

## Decision

**One convention names every table, column, view, index and trigger in `app.db`, the cluster cache and the
log cache**, and [`docs/schema-naming.md`](../../../apps/desktop/docs/schema-naming.md) states it, every rule once with its
exceptions. The Local Server guide's *Persisted formats* section, which every agent editing a schema
reads, links it; the cluster guide states none.

It keeps the cache's rules: a cache column takes its Kubernetes field's name in full, a time ends
in `_at`, a count in `_count`, stored JSON in `_json`, a flag starts with `is_` or `has_` and carries
`CHECK (x IN (0, 1))`, a view keeps each column's name, and `write_seq` is the last write to a row
rewritten in place. It widens or adds these:

- **A time carries no unit, and each file's times share one**, stated in its schema's header. The
  log cache's `read_at` is stored in nanoseconds, as its lines' moments are.
- **A Kubernetes object's name in another object's row ends in `_name`**: the log cache's
  `pod_name`, `node_name` and `container_name`.
- **`position` is an item's place in a list read from elsewhere; `seq` is the order a row was
  made in**, across the file or within its parent, and never given again. A tool call's place
  among a reply's blocks becomes `position`; an occurrence's `number` becomes `seq`, in its
  GraphQL field and Go field too, as a chat message's is.
- **An index is `<table>_<columns>`**, the words spelled out, with no `_idx`.
- **A flag that says where its row sits starts with `at_`**: the log cache's `at_beginning` and
  `at_end` keep their names, which `is_at_` would only lengthen. A time ends in `_at`, so the
  position of the word tells the two apart.

Each store's `TestEveryFlagIsZeroOrOne` calls `sqlitemigratetest.FlagsNotZeroOrOne`, which lists
every flag without its `CHECK`. `tool_calls.env_json` is NULL on a call shown no variables, where
`env` was `''`, so every JSON column holds JSON or NULL.

## Alternatives considered

- **Keep the convention the cache's alone**, and say so in its ADR. Each schema would read
  consistently on its own, but the three are edited by the same people and agents, KubeQuery's
  model reads the cache beside a transcript stored in `app.db`, and a bare `enabled` in one file
  beside `is_enabled` in another is the guess the convention exists to remove.
- **State the rules in the Local Server guide itself.** It is the one guide every schema's editor
  loads, but its byte budget is spent, and the rules with their exceptions run to a page. A
  linked document keeps each rule in one place, which the guide points at.
- **Keep `tool_calls.env` as `''` and name it `env_json`, saying what it holds.** A JSON column
  that holds a non-JSON value on most rows is the exception the suffix should rule out, and NULL
  costs one `COALESCE` on the read.
- **Keep the log cache's `read_at` in milliseconds, without the suffix.** The file's header says
  every moment is nanoseconds; a column that silently differs is a wrong comparison waiting.

## Consequences

One document names every column of the three files, so a new column has one obvious name and a
reviewer has one page to check it against. One API field follows its column:
`IncidentOccurrence.number` becomes `seq`. The GraphQL fields, the webview and the host name no
other renamed column. The convention names the schema; a Go field
that carries a column is named in Go's idiom and the package's own vocabulary
(`logstore.Chunk.Open`, `logstore.Stream.Pod`), and is renamed with its column only where the
two already shared a name.

A rename after `desktop/v0.1.0` is a migration, so the convention binds from now on: a new column
follows it, and an old one keeps its name until a migration has another reason to touch it.

The exceptions are listed in the guidelines with their reasons: an event's `count` and a cache
history's `at`, the event columns that follow one API's naming, the views' built JSON,
`cost_usd_micros`, `settings.value`, the log cache's `_ns` and `_ord` positions, and
`llm_calls.request` and `response`, reserved and always NULL.
