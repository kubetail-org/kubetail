---
title: A monitor signal reports an object only under an agreeing status verdict
date: 2026-12-07
scope: local-server
status: Accepted
amended_by:
  - [Open a monitor incident for a failing object no signal covers](2026-12-07-open-a-monitor-incident-for-a-failing-object-no-signal-covers.md)
  - [A Pending Pod being deleted opens no pod_pending incident](2026-12-07-a-pending-pod-being-deleted-opens-no-pod-pending-incident.md)
  - [Open a monitor incident for an object that stays pending too long](2026-12-07-open-a-monitor-incident-for-an-object-that-stays-pending-too-long.md)
---

# A monitor signal reports an object only under an agreeing status verdict

## Context

Kubetail Desktop judged an object's health in two places
([#2095](https://github.com/kubetail-org/kubetail/issues/2095)). The status reader
(`kubestore/objectstatus.go`, `podstatus.go`) stores a verdict and a label as it writes an
object, and the dashboard draws them
([Judge each object's status in the Local Server](../../../apps/desktop/docs/adr/2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md)).
The monitor's signals (`monitor/kubesignals/statements.go`) ran their own SQL over
`containers`, `phase` and `ready_count`, and never read the verdict.

The two disagreed. A paused Deployment short of replicas read `Paused` and opened "Replicas
unavailable"; a crash-looping Pod being deleted read `Terminating` and opened "Crash loop". The
dashboard said the state was intended or ending while the monitor raised an alert, and no test
compared the two, so a change to a reader could add a disagreement unseen.

## Decision

**The verdict gates and the signal classifies.** Each signal's statement keeps its own predicate,
which names the failure and gathers its details, and also requires a verdict on the object it
checks:

| Signal | The object it checks | Verdict required |
| --- | --- | --- |
| `crash_loop` | the Pod | `failing` |
| `image_pull` | the Pod | `failing` |
| `pod_pending` | the Pod | `pending` or `failing` |
| `node_not_ready` | the Node | `failing` |
| `replicas_unavailable` | the Deployment, StatefulSet or DaemonSet | `failing` or `pending` |
| `rollout_stalled` | the Deployment, StatefulSet or DaemonSet | `failing` or `pending` |

The check is a plain `status_verdict` column test on the rows each statement's named index
already finds; no index or schema changes. The workload statement's set of Pods that hold a Pod
signal applies the same gate, so a workload stays quiet only for a Pod that is reported.

`pod_pending` takes `failing` too: a Pending Pod held by `CreateContainerConfigError` or an init
container's `Error` is judged `failing`, and no other signal names it.

`TestASignalReportsAnObjectOnlyUnderItsVerdicts` holds each signal's row and fails when a signal
reports an object under any other verdict.

## Alternatives considered

- **Open an incident from the verdict alone**, for any object `failing` for a while. It drops
  what each signal names (restarts, exit code, image) and decides how many alerts a user gets;
  that is a decision of its own.
- **Teach each signal the cases the reader already knows** (`spec.paused`, a deletion
  timestamp). Every rule would live twice, and the two copies would drift again.

## Consequences

No incident is opened for an object the dashboard shows as `ok` or `paused`, and a change to a
status reader moves the monitor with it. A signal can now miss what its predicate matches when
the reader judges otherwise:

- a paused Deployment short of replicas, or rolling (`paused`);
- a crash-looping or image-pulling Pod being deleted (`Terminating`, `pending`);
- a Pod whose waiting container is not the one its label comes from, such as a crash loop
  behind a container still `ContainerCreating` (`pending`).

A workload whose short count comes from a Pod being deleted is no longer held quiet by that
Pod's crash loop, and reports `replicas_unavailable` or `rollout_stalled` after its window.

## Revisit when

A signal must report an object under a verdict its row leaves out, or a catch-all signal for
`failing` objects is added.
