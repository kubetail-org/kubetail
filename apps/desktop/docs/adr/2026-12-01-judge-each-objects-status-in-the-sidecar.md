---
title: Judge each object's status in the sidecar, with one set of verdicts for every kind
date: 2026-12-01
scope: cross-cutting
status: Accepted
---

# Judge each object's status in the sidecar, with one set of verdicts for every kind

## Context

The [overview ADR](2026-11-30-serve-the-dashboard-overview-from-one-sidecar-read.md) had the
sidecar store a pod's status in `status_reason`, `status_verdict` and `status_changed_at`.
Every other kind's status column still read the body in the webview, through a function per
kind ([#1826](https://github.com/kubetail-org/kubetail/issues/1826)). So a pod and a node were
judged in two languages, SQL could not read a node's verdict, and a problem count for any kind
but pods would have meant streaming its every object to the webview.

`status_changed_at` copied a pod's own times: when its Ready condition last changed, else when it
started. Nothing kept it still when a write left the status as it was, and it mixed the
cluster's clock with the cache's.

## Decision

**The sidecar reads every status the dashboard draws, as it writes the object**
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

**A pod recovering from a container's crashes reads through its recovery episode**
([#1855](https://github.com/kubetail-org/kubetail/issues/1855), `kubestore/podrecovery.go`).
One body cannot tell a retry from an ordinary start: between crashes a crash-looping pod reads
`NotReady` or `Running`, so its verdict would leave `failing` on each retry and its first sight
would start again with each crash. So the cache keeps, per container whose restart policy
retries it, a row of `pod_recovery_episodes`: the crashes it counted, how many of the
container's instances had ended at the last write, the running instance and when the cache
first saw it running and ready. The row stays until the pod goes, so the next crash is counted
from it.

**A body has no history, so the cache misses some of what happens between two of them. Where
the evidence is short, a rule holds the pod pending or failing too long, never too briefly.**

- Crashes are counted from the kubelet's `restartCount`, the number it gives each new instance.
  An instance that is terminated or backing off has ended too, so a body proves `restartCount`
  instances ended, plus one in those states. Each instance that ended since the last write is a
  crash, seen or not: a crash missed in a gap is counted, and a body seen twice adds none.
- A `restartCount` that falls below the one the cache holds, as it does when a node's runtime
  loses its state, keeps the count and is counted from again; a body that shows a crash under
  the lower number adds one.
- The kubelet reports an instance its runtime lost as terminated with `ContainerStatusUnknown`
  and exit code 137, and its count already includes it. The policy judges that exit as any
  other, since a pod-level decision can skip the restart.
- An episode opens on a crash the policy retries, on a back-off, or on a `restartCount` above
  the one the cache holds for the container, which is how a first restart shows when no body
  carried the crash. A matching `restartPolicyRules` entry, of either action, decides an exit
  first. Otherwise, under the pod's `Always`, any exit is a crash; under `OnFailure` a nonzero
  one; a container's own `restartPolicy` wins, and a restartable init container always retries.
  A plain init container has none. An exit nothing retries opens no episode, and releases one
  that is open: it keeps its count, since a restart of the whole pod, which a sibling's rule
  can ask for, starts the container again.
- A container the cache has not seen opens at one crash, whatever its `restartCount`. A list
  that first sees one in back-off with three or more restarts and a last run under ten minutes
  starts it at three.
- A crash after a run of ten minutes starts the count again. Only the kubelet's `startedAt` and
  `finishedAt` for an instance that ended decide it, so the count does not depend on when the
  cache hears of a crash, and a crash with no times lowers nothing. A terminated state is the
  newest instance to end, and its long run leaves one crash. A last termination can be carried
  over from an older instance, so its long run counts only when its container id is the
  instance the episode last saw running. Then every crash counted in that write is that one or
  later, and those are the count.
- Below three crashes the pod reads `pending` until the retry has been ready (running, with no
  readiness probe) for a minute on the cache's clock. From three it reads `failing` until an
  instance has run ten minutes on that clock, ready or not. The pod is then released: it reads
  as usual, and the episode keeps its count until the next crash.
- The pod's reason stays the ordinary reader's, so SQL still finds `CrashLoopBackOff`.
  `status_label` (`Recovering · Waiting`, `Starting` or `Running`) and `status_detail`, a sentence
  naming the container, are what the dashboard draws in its place. A container's failure other
  than the crash or back-off its episode reads, such as `ImagePullBackOff`, wins the label. A recovering reading has no `status_cluster_at`.
- Time alone releases a pod, so the store rereads each pod whose deadline has passed, a batch
  per transaction. Such a reread keeps the row's `updated_at`, the time a relist prunes by. A
  release changes the reading and never the count; a due pod whose stored body no longer reads
  loses its episodes and the reading they gave it. The cache has no signal that it has caught
  up with a watch that sends no bookmarks, so no rule waits for one, and a release made while
  the cache is behind the cluster shows a stale reading until the next body.
- An episode remembers when it became failing, and a pod that reads `failing` through it is
  first seen no later than then. So a release that the next crash takes back does not make the
  failure look new, whatever the pod read in between.
- A list restarts each readiness window, since a gap proves nothing about readiness, so a pod
  not yet released is never only touched.

What the cache accepts, each in the direction of the rule above or corrected by the next crash:

- A crash with no times after a real ten-minute run adds to the count, and the pod is dated
  from the earlier failure.
- A run of ten minutes lowers nothing unless a body shows it ending, as a terminated state or
  as the last termination of the instance the cache last saw running. A container whose long
  runs the cache never sees keeps adding to its count, and reads `failing` after each crash
  until its retry has run ten minutes on the cache's clock.
- An instance its runtime lost under `Never` reads by its ordinary reason even when the kubelet
  restarts it. The restart, once a body shows it, opens an episode.
- An instance that ended behind a waiting reason other than a back-off, such as `ErrImagePull`,
  is counted when the next one starts. The pod reads `failing` by that reason meanwhile.
- A stable minute released while the cache was behind stays released until the next crash, so
  a pod whose readiness flapped in the gap reads as usual meanwhile.

`ClusterCachedDataObjectStatus` serves them as nullable `label` and `detail`. The dashboard draws
`label ?? reason`, and shows the detail on hover and keyboard focus.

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
`writerVersion` (5), which reaches a row only when its object is written again or its kind is
listed: a kind that resumes from its cookie lists nothing, so an unchanged object keeps the
status an older build stored, or none. A SQL migration cannot run the readers, but it can delete
the affected kinds' cookies, and each then lists again at its next open. Until `desktop/v0.1.0`
there is no migration past `0001`, and a dev cache is cleared instead. `paused` is a fourth tab
on a kind's table and a grey dot on its pill. A kind the table draws a status for and the
sidecar has no reader for draws a dash, so a new built-in status column needs its reader first.
Custom resources have no status: their columns are what their authors declared.

## Revisit when

A kind's problem count lands on the kinds watch: it reads `status_verdict`, and a verdict that
differs by kind would show up there first.
