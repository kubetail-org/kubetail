---
title: Judge each object's status in the Local Server, with one set of verdicts for every kind
date: 2026-12-01
scope: cross-cutting
status: Superseded by [2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds](2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md)
---

# Judge each object's status in the Local Server, with one set of verdicts for every kind

## Context

The [overview ADR](2026-11-30-serve-the-dashboard-overview-from-one-local-server-read.md) had the
Local Server store a pod's status in `status_reason`, `status_verdict` and `status_changed_at`.
Every other kind's status column still read the body in the webview, through a function per
kind ([#1826](https://github.com/kubetail-org/kubetail/issues/1826)). So a pod and a node were
judged in two languages, SQL could not read a node's verdict, and a problem count for any kind
but pods would have meant streaming its every object to the webview.

`status_changed_at` copied a pod's own times: when its Ready condition last changed, else when it
started. Nothing kept it still when a write left the status as it was, and it mixed the
cluster's clock with the cache's.

## Decision

**The Local Server reads every status the dashboard draws, as it writes the object**
(`kubestore/objectstatus.go`, a pod's in `podstatus.go`). The webview draws `object.status` in
every status column and reads no status off a body.

**Every kind shares four verdicts**: `ok` (healthy, or finished), `pending` (on its way
somewhere), `failing` (broken), and `paused`, an object stopped on purpose. A reading that is
failing stays failing when the object is also stopped: a cordoned node that is not ready is
failing.

| Kind | Reason | Verdict |
| --- | --- | --- |
| Pod | kubectl's `printPod`; `NotReady` for a running pod that is not ready | `Running`, `Completed`, `Succeeded` ok; a crash, a pull failure, an exit code or a signal failing; phase `Failed` failing; the rest pending |
| Node | `Ready`, `NotReady` or `Unknown`, then `,SchedulingDisabled` when cordoned | ready ok, cordoned and ready paused, else failing |
| Namespace, PersistentVolume, PersistentVolumeClaim | the phase, or `Terminating` while being deleted | `Active`, `Bound`, `Available` ok; `Failed`, `Lost` failing; the rest pending |
| Job | kubectl's: `Complete`, `Failed`, `Terminating`, `FailureTarget`, `SuccessCriteriaMet`, `Suspended`, else `Running` | `Suspended` paused; `Running` and `Terminating` pending |
| CronJob | `Suspended`, else `Scheduled`; `Terminating` while being deleted | suspended paused, else ok |
| Deployment | `kubectl rollout status`'s: `Progressing` until the spec is observed, `Failed`, `Paused`, `Scaled to zero`, `Available` | paused paused; `Failed` failing |
| StatefulSet, DaemonSet, ReplicaSet, ReplicationController | `Ready`, `Not ready`, `Scaled to zero` (a DaemonSet's `No nodes`), and a ReplicaSet's or ReplicationController's `Failed` on `ReplicaFailure` | not ready pending |
| CertificateSigningRequest | kubectl's: `Pending`, `Approved` or `Denied`, then `,Failed` and `,Issued` | issued ok; denied or failed failing |
| CustomResourceDefinition | `Established`, `Names not accepted`, `Pending`, `Terminating` | |
| APIService | the `Available` condition, with its reason when not `True` | `False` failing |
| ServiceCIDR | `Ready`, `Not ready`, `Pending`, `Terminating` | |
| VolumeAttachment | `Attached`, `Attaching`, `Attach failed`, `Detach failed` | |
| ResourceClaim | kubectl's state: `allocated`, `reserved`, `deleted`, else `pending`; dated by `allocationTimestamp` | allocated and not deleted ok |
| ComponentStatus | `Healthy` or `Unhealthy` | |

**A status carries two times, each on one clock, and nothing combines them.**
`status_changed_at` becomes two columns:

- **`status_first_seen_at`** is the cache's clock at the first write that showed the current
  verdict. It follows the verdict, never the reason: a failing pod's reason can flip between
  `Error` and `CrashLoopBackOff` every few minutes, and a time keyed on the reason would call a
  pod failing for two days "failing for 30 seconds". A write that keeps the verdict
  keeps it. The verdict has held at least this long; one the object already had when the cache
  first saw it may have begun earlier.
- **`status_cluster_at`** is a time the cluster recorded on the fact the reading came from,
  copied from the body on every write: a condition's `lastTransitionTime`, a deletion's request
  (its `deletionTimestamp`, a graceful delete's deadline, less `deletionGracePeriodSeconds`), a
  container's `finishedAt`, an `allocationTimestamp`, an attach error's `time`. It is null when
  that fact carries none: a cordon, a pause, a suspend, a waiting container, a replica count, a
  certificate's issue. It is a hint, not when the verdict began: a reader copies one time and
  derives none. A Deployment's `Available` condition is minimum availability, which can come
  before its rollout is done, so it gives none. A pod's start and creation date no reading; its
  Ready condition dates only a reading readiness decides (`Running`, `NotReady`), so a pod not
  ready through several retries keeps the time it stopped being ready.

Both are served on `ClusterCachedDataObjectStatus`, as `firstSeenAt` and `clusterAt`. The
dashboard dates a problem by the cluster's time when it is the earlier, else by the first sight,
and says when it is the first sight.

A crash-looping pod reads `NotReady` (pending) while a retry runs, or `Running` (ok) with no
readiness probe, so its verdict leaves `failing` on each retry and its first sight starts again
with each crash. One body cannot tell such a retry from an ordinary start
([#1855](https://github.com/kubetail-org/kubetail/issues/1855)). Settled by
[Read a crash loop's retry as recovering until it proves itself](../../../../local-server/docs/adr/2026-12-07-read-a-crash-loops-retry-as-recovering.md).

## Alternatives considered

- **Keep each kind's rule in the webview.** SQL could not count a kind's problems, and the
  sidebar's problem badges would need every object of every kind.
- **A per-kind set of verdicts.** A count across kinds, and the table's tabs, need one set.
- **Read `paused` as pending.** A cordoned node or a suspended CronJob is not on its way
  anywhere; counting it with the starting pods hides the objects that are.
- **One time that takes the cluster's when it marks the change, else the cache's.** Deciding
  whether an object's time marks this change meant comparing the cluster's clock with the
  cache's arrival time, and each rule for it failed a case: a replay that arrives late, a
  cluster clock ahead of the cache's, a condition time the cache had already seen past. Three
  rounds of review found such cases; two times on two clocks have none.
- **A cluster time that is exactly when the reading began.** It needed rules that combine an
  object's times: the later of a pod's Ready transition and its newest container's start, the
  earlier of a Job's final condition and the one before it. Only the Overview's problem pods
  read the time, most of them waiting containers that carry none, and each such rule was one
  more to get wrong.
- **The cache's clock alone.** On a cluster's first sync every object would read as having
  its status since then, though the cluster records when a node went NotReady or a Job failed.

## Consequences

Each kind's rule has one home and one test table, beside its reader. A change to a rule bumps
`writerVersion` (4), which reaches a row only when its object is written again or its kind is
listed: a kind that resumes from its cookie lists nothing, so an unchanged object keeps the
status an older build stored, or none. A SQL migration cannot run the readers, but it can delete
the affected kinds' cookies, and each then lists again at its next open. Until `desktop/v0.1.0`
there is no migration past `0001`, and a dev cache is cleared instead. `paused` is a fourth tab
on a kind's table and a grey dot on its pill. A kind the table draws a status for and the
Local Server has no reader for draws a dash, so a new built-in status column needs its reader first.
Custom resources have no status: their columns are what their authors declared.

## Revisit when

A kind's problem count lands on the kinds watch: it reads `status_verdict`, and a verdict that
differs by kind would show up there first.
