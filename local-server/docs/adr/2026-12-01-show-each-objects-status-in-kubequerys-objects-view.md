---
title: Show each object's status in KubeQuery's objects view
date: 2026-12-01
scope: local-server
status: Accepted
---

# Show each object's status in KubeQuery's objects view

## Context

The [overview ADR](../../../apps/desktop/docs/adr/2026-11-30-serve-the-dashboard-overview-from-one-local-server-read.md) kept
the status columns out of every KubeQuery view: a query was to read what Kubernetes defines.
The [object status ADR](../../../apps/desktop/docs/adr/2026-12-01-judge-each-objects-status-in-the-local-server.md) then filled
them for every kind the dashboard draws a status for. A model that wanted a crash-looping pod had to work kubectl's
reading out of `body` or the container history, and could reach a different answer than the
dashboard the user was looking at ([#1831](https://github.com/kubetail-org/kubetail/issues/1831)).

## Decision

**The `objects` view shows `status_reason`, `status_verdict`, `status_first_seen_at` and
`status_cluster_at`, under the table's names.** The `status_` prefix tells the model they are
Kubetail's reading of the object's `status`, not fields of its own. The prompt says what each holds and that a kind
without a reading has nulls. This replaces the overview ADR's clause that no KubeQuery view
shows them; `owner_refs.owner_kind` stays out.

## Alternatives considered

- **Shorter names (`status`, `verdict`).** `status` would read as the object's own field.
- **A view of its own.** Every status question starts from `objects`; a join would be one more
  thing to get wrong.

## Consequences

A question about what is failing is one `WHERE status_verdict = 'failing'`, and its answer
matches the dashboard. A change to a kind's rule changes what a query returns, so the rule's
ADR and the prompt move together.
