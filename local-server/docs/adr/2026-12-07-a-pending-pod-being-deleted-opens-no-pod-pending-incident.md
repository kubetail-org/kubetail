---
title: A Pending Pod being deleted opens no pod_pending incident
date: 2026-12-07
scope: local-server
status: Accepted
---

# A Pending Pod being deleted opens no pod_pending incident

## Context

[A monitor signal reports an object only under an agreeing status verdict](2026-12-07-a-monitor-signal-reports-an-object-only-under-an-agreeing-status-verdict.md)
gated `pod_pending` on a Pod judged `pending` or `failing`. The status reader
(`kubestore/podstatus.go`) labels a Pod being deleted `Terminating` and judges it `pending`, so
the gate let a Pending Pod being deleted through, and `pod_pending` opened an incident for it.
The same ADR gave the reason for its gate: an object being deleted is ending and raises no alert.
`crash_loop` and `image_pull`, which require `failing`, already dropped a Pod being deleted
([#2119](https://github.com/kubetail-org/kubetail/issues/2119)).

## Decision

This replaces the `pod_pending` row of that ADR's table.

**`pod_pending` takes a Pending Pod judged `pending` or `failing` and not labelled
`Terminating`.** `pendingCandidates` (`monitor/kubesignals/statements.go`) tests
`status_label IS NOT 'Terminating'`. The cache keeps no column for a deletion, and a deleted Pod
has left `objects`, so the label is the one sign that a Pod is ending.

| Signal | The object it checks | Required |
| --- | --- | --- |
| `pod_pending` | the Pod | `pending` or `failing`, not `Terminating` |

`TestAPendingPodBeingDeletedIsNotPending` holds it.

## Alternatives considered

- **State the exception in the earlier ADR's Consequences and keep reporting the Pod.** A
  `pod_pending` incident for a Pod the user is deleting is the alert on an ending object that
  the gate exists to stop.

## Consequences

No Pod signal reports a Pod being deleted. A workload short of replicas because of one reports
`replicas_unavailable` or `rollout_stalled` after its window, as it does for a crash loop being
deleted.

`pod_pending` names the status reader's `Terminating` label. A reader that marks deletion
otherwise must move the test with it.
