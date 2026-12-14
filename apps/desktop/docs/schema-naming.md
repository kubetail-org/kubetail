# Naming in the Local Server's SQLite schemas

These rules name every table, column, view, index and trigger in the Local Server's three databases: `app.db`
(`internal/appdb`), the cluster cache (`kubestore`) and the log cache (`logstore`). A new name
follows them. A name that breaks one is listed under *Exceptions*, with its reason. → [ADR: name
a SQLite column by one convention in all three databases](../../../local-server/docs/adr/2026-12-07-name-a-sqlite-column-by-one-convention-in-all-three-databases.md)

SQLite has no boolean, time or JSON type, so a column's name is the only sign of what it holds.

## Tables

- **A table is named for its rows, in the plural, in snake_case** (`tool_calls`, `owner_refs`,
  `chunks`). A table that holds one thing takes that thing's name: a single row (`shell_path`,
  `cluster_seq`), or a log or list its rows are entries of (`phase_history`, `kind_catalog`).
- **A table of rows that belong to another table's leads with that table's name**, in the
  singular: `incident_occurrences`, `selector_terms`.

## Columns

- **A column is named in snake_case, every word spelled out.** In the cache it takes its
  Kubernetes field's name (`restart_count`, `involved_namespace`, `operator`), and departs from it
  only to disambiguate (`running_image` beside the spec's `image`) or to flatten a nested field
  (`last_reason` from `lastState.terminated.reason`, `cpu_request`). A field's name wins over the
  suffixes below only where it is the field's whole name in Kubernetes (*Exceptions*).
- **A column that points at another row or object is named for what it points at**: `<what>_id`
  for a row (`chat_id`, `parent_run_id`), `<what>_uid` for a Kubernetes object (`pod_uid`,
  `owner_uid`). A bare `id` or `uid` is the row's own. A token or an id another system issued
  also ends in `_id`, though it points at no row: `triage_request_id`, `client_id`,
  `session_id`, `tool_use_id`.
- **A Kubernetes object's name, in a row that is not that object, ends in `_name`**: `node_name`,
  `pod_name`, `container_name`, `to_name`. A row's own name is `name`.
- **A reference to an object by kind carries the kind's group in `<role>_api_group` beside
  `<role>_kind`** (`to_api_group`, `owner_api_group`, `involved_api_group`), empty for the core
  group: a kind's name is unique only within its group. `involved_api_group` is NULL where an
  event's reference names no `apiVersion`, so an unknown group is never read as core.
- **A time ends in `_at` and carries no unit.** Each file's times share one unit, which its
  schema's header states: unix milliseconds in `app.db` and the cluster cache, nanoseconds in the
  log cache.
- **A count ends in `_count`**: how many of something (`restart_count`, `occurrence_count`,
  `input_token_count`, `byte_count`). A counter that versions a row (`revision`, `generation`,
  `writer_version`) is not a count.
- **A flag starts with `is_`, or `has_` when it says something is present, and carries
  `CHECK (<column> IN (0, 1))`.** A flag that says where its row sits starts with `at_`
  (`at_beginning`, `at_end`): `is_at_` adds nothing. Each store's `TestEveryFlagIsZeroOrOne`
  fails on a flag without the `CHECK`.
- **A column that stores JSON ends in `_json`** (`raw_json`, `content_json`, `labels_json`),
  whatever the shape: object, array or document.

## Order

- **`position` is an item's place in a list the row was read from**: a container in a pod's spec,
  a term in a selector, a call among the `tool_use` blocks of a model's reply.
- **`seq` is the order a row was made in, and is never given again**: across the file, from a
  counter (the cache's `cluster_seq`, `os_notification_deliveries`), or within its parent (a
  chat's `messages`, a run's `llm_calls`, an incident's occurrences). On a row written once (a
  cache history, `deleted_objects`, `deletes`) it is the write that made it.
- **`write_seq` is the last write to a row rewritten in place** (`objects`, `events`), from the
  same counter as the cache's `seq`.

## Views, indexes and triggers

- **A view exposes each column under its table's name.** A column a view computes follows the
  rules above (`is_to_kind_listed`).
- **An index is `<table>_<columns>`**: the table, then the columns it leads with, each word
  spelled out (`events_involved_namespace`, `settings_cluster_key`), with no `_idx`. A column may
  go by the word that tells it apart (`kind` for `api_version, kind`, `seq` for `write_seq`,
  `chat` for `chat_id`), and columns by the value they make up (`position` for `ts_ns, ord`). A
  partial index may name the rows it holds, before its columns or in their place
  (`deleted_events_warning_seq`, `agent_runs_unfinished`, `incident_occurrences_open`).
- **A trigger is `<table>_<what it does>`**: the table it fires on, then what it keeps in step
  or the change it answers (`objects_kind_count_insert`, `clusters_permissions_delete`,
  `objects_identity_change`).

## Exceptions

- **An event's `count`** in the cache is the field's whole name in Kubernetes, and the first rule
  wins over the suffix.
- **A cache history's time is `at`**: the moment of the write the row records, in tables whose
  every row is one.
- **The event columns follow their API's naming**: `involved_*` from core/v1,
  `reporting_controller` from events.k8s.io.
- **The cache's views build `body`, `last_body` and `labels` as JSON**; they are not stored and
  take no suffix.
- **`llm_calls.cost_usd_micros`** is an amount of money, reserved and always NULL: its unit is
  part of its meaning.
- **`settings.value`** holds an integer, text or JSON, by its setting's type, so it names no type.
- **The log cache's `from_ns`, `to_ns`, `prev_ns` and `ts_ns`, and `from_ord`, `to_ord`,
  `prev_ord` and `ord`**, are a line's position: a moment in nanoseconds and the backend's number
  for the line within it, compared and never read as a clock.
- **The log cache's `os` and `arch`** take the names of the node labels they are read from,
  `kubernetes.io/os` and `kubernetes.io/arch`.
- **`llm_calls.request` and `response`** are reserved and always NULL; they take their suffix
  with the format a write first gives them.
