---
title: Keep an object's status in one label, with no detail column
date: 2026-12-06
scope: cross-cutting
status: Accepted
---

# Keep an object's status in one label, with no detail column

## Context

The Local Server stores each object's status as `status_label` and `status_verdict`
([Judge each object's status in the Local Server, with labels and verdicts that agree across kinds](2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md)).
That ADR's *Revisit when* expected a detail column: the reason in an APIService's
`Unavailable (MissingEndpoints)` would move there, and so could a pending pod's `Unschedulable`.

Every detail considered was one more word about the same status: `Failed` with
`ProgressDeadlineExceeded`, `Pending` with `Unschedulable`. None was a different kind of data.

`status_label` is the one source of what the dashboard draws, and the KubeQuery prompt tells the
model so. The cluster's reasons are already in the store's `conditions` rows, reachable by a
join. Counting and health go by the verdict.

## Decision

**An object's status is one label and one verdict. There is no `status_detail` column.**

**A reason worth showing at a glance joins the label, written by the Local Server**, as an
APIService's `Unavailable (MissingEndpoints)` does. Whether a kind's label carries a reason is
decided kind by kind, when there is a need. No label changes with this decision.

This replaces the *Revisit when* of the labels-and-verdicts ADR.

## Alternatives considered

- **Add a `status_detail` column and compose it with the label in the webview.** The user would
  see one string while SQL and the model see another, so the label would stop being what the
  dashboard draws. The detail would also duplicate a condition's reason that the store already
  keeps.
- **Keep every reason out of the label, leaving it to `conditions`.** The reason in
  `Unavailable (MissingEndpoints)` is what tells a user why an APIService is down, and a join to
  `conditions` is too far for a glance at a column.

## Consequences

What a user sees, what SQL reads and what the model reads stay one string. A label that gains a
reason is a change to its kind's reader and test table, and to the verdict only if the reason
changes it. A label with a reason in it is longer in a narrow column. An object's detail view
shows its conditions, which carry every reason the cluster recorded.

## Revisit when

A detail is wanted that is not one more word about the status, such as a count or a time that
the dashboard draws beside the label.
