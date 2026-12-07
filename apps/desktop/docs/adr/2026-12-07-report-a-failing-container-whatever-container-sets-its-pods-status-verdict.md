---
title: Report a failing container whatever container sets its Pod's status verdict
date: 2026-12-07
scope: sidecar
status: Accepted
---

# Report a failing container whatever container sets its Pod's status verdict

## Context

[A monitor signal reports an object only under an agreeing status verdict](2026-12-07-a-monitor-signal-reports-an-object-only-under-an-agreeing-status-verdict.md)
made `crash_loop` and `image_pull` require a Pod judged `failing`. A Pod's label and verdict
come from one container, as kubectl's `printPod` picks it (`kubestore/podstatus.go`), and that
container is not always the failing one
([#2119](https://github.com/kubetail-org/kubetail/issues/2119)):

- A running Pod with `restartPolicy: OnFailure` and containers `[setup: Completed, app:
  CrashLoopBackOff]` reads `Completed`, `ok`; with a ready container between them it reads
  `NotReady`, `pending`. No crash loop was reported.
- A Pending Pod with containers `[a: ContainerCreating, b: ImagePullBackOff]` reads
  `ContainerCreating`, `pending`. `image_pull` refused it for its verdict and `pod_pending`
  skipped it for `b`, so it opened no incident at all.

That ADR also kept `pod_pending` reporting a Pending Pod being deleted, which reads
`Terminating`, `pending`, while the crash loop and image pull of a Pod being deleted were dropped
as ending.

## Decision

This replaces the `crash_loop` and `image_pull` rows of that ADR's table, and adds a condition to
its `pod_pending` row.

**A container signal reports any Pod not being deleted, whatever its verdict.** `containerHits`
(`monitor/kubesignals/statements.go`) requires `status_label IS NOT 'Terminating'` in place of
`status_verdict = 'failing'`. A deleted Pod has left `objects`, so the label is the one test
that a Pod is ending.

**`pod_pending` skips a Pod being deleted too.** `pendingCandidates` keeps its `pending` or
`failing` gate and adds the same label test. Every Pod it skips for a held container is then
one a container signal reports.

| Signal | The object it checks | Required |
| --- | --- | --- |
| `crash_loop` | the Pod | not `Terminating` |
| `image_pull` | the Pod | not `Terminating` |
| `pod_pending` | the Pod | `pending` or `failing`, not `Terminating` |

`TestAContainerSignalReportsAPodWhateverContainerItsLabelComesFrom` and
`TestAPendingPodBeingDeletedIsNotPending` hold each case.

## Alternatives considered

- **Judge `failing` any Pod with a container in a held reason.** The verdict would disagree with
  the label the dashboard draws beside it (`Completed`, failing), which the status ADR rules
  out, and every stored Pod status would need reading again.
- **Keep the verdict gate and widen it to `ok` and `pending`.** It is the same set as no verdict
  gate for a Pod, less plainly, and still lets a `Terminating` Pod through.

## Consequences

A Pod with a container in `CrashLoopBackOff`, `ImagePullBackOff` or `ErrImagePull` that is not
being deleted opens an incident, even one the dashboard shows as `ok` or `pending`. The
dashboard and the monitor can disagree on such a Pod; the incident marks its row.

The container signals name the status reader's `Terminating` label. A reader that marks
deletion otherwise must move `notDeleting` with it.

## Revisit when

The status reader judges a Pod from all its containers, rather than from the one its label
comes from.
