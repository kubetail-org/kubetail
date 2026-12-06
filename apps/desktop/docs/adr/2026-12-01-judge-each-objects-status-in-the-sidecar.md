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

**A status is a label, a verdict and an optional detail**, stored as `status_label`,
`status_verdict` and `status_detail`. The label is the status in kubectl's words where kubectl
prints one, or the cache's own for a pod recovering from a container's crashes. The detail is a
sentence explaining the label, and only a recovering pod has one today.

| Kind | Label | Verdict |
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
  verdict. It follows the verdict, never the label: a failing pod's label can flip between
  `Error` and `CrashLoopBackOff` every few minutes, and a time keyed on the label would call a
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

**A pod recovering from a container's crashes reads through its containers' recovery
episodes** ([#1855](https://github.com/kubetail-org/kubetail/issues/1855),
`kubestore/podrecovery.go`). One body cannot tell a retry from an ordinary start: between
crashes a crash-looping pod reads `NotReady` or `Running`, so its verdict would leave `failing`
on each retry and its first sight would start again with each crash. An episode is the crashes
counted for one container whose restart policy retries it, how many of its instances had
terminated, the running instance and when the cache first saw it running and ready. Each write
of a pod replays its episodes from `container_status_history`, which holds every status change
the cache saw, with the kubelet's run times for each terminated instance, and is written first
in the same transaction. Each change is judged at its own time before it is recorded, then the
last at the write's clock, so a window that ended between two bodies counts as ended. Nothing
stores an episode. A pod that reads recovering has a row of `pod_incidents`: when the cache
first read it so, and when time alone will recover it. The row goes when the pod recovers, and
with the pod.

**The history holds only the bodies the cache saw, so it misses some of what happens between
two of them. Where the evidence is short, a rule holds the pod pending or failing too long,
never too briefly.**

- Crashes are counted from the kubelet's `restartCount`, the number it gives each new instance.
  A body proves `restartCount` terminations, plus one when the newest instance is terminated
  or backing off. Each termination since the last write is a crash, seen or not: a crash
  missed in a gap is counted, and a body seen twice adds none. A retry that waits on another
  reason, such as `ErrImagePull`, shows one fewer termination under the same `restartCount`,
  so what the count starts from never falls unless `restartCount` does. A crash ends the instance being timed, so the next is timed afresh
  even when it carries no container id. A body that leaves a container out of its statuses
  proves nothing of its instances: the episode keeps what the next count starts from, and its
  history row's `restarts` is NULL, so a container with no episode reads as one not seen.
- A `restartCount` that falls below the one the history last showed, as it does when a node's runtime
  loses its state, keeps the count and is counted from again; a body that shows a crash under
  the lower number adds one.
- The kubelet reports an instance its runtime lost as terminated with `ContainerStatusUnknown`
  and exit code 137, and its count already includes it. The policy judges that exit as any
  other, since a pod-level decision can skip the restart.
- An episode opens on a crash the policy retries, on a back-off, or on a `restartCount` above
  the one the history last showed for the container, which is how a first restart shows when no body
  carried the crash. A matching `restartPolicyRules` entry, of either action, decides an exit
  first. Otherwise, under the pod's `Always`, any exit is a crash; under `OnFailure` a nonzero
  one; a container's own `restartPolicy` wins, and a restartable init container always retries.
  A plain init container has none. An exit nothing retries opens no episode, and recovers one
  that is open: it keeps its count, since a restart of the whole pod, which a sibling's rule
  can ask for, starts the container again.
- A container the cache has not seen opens at one crash, whatever its `restartCount`. A first
  sight of one in back-off with three or more restarts and a last run under ten minutes starts
  it at three.
- A crash after a run of ten minutes starts the count again. Only the kubelet's `startedAt` and
  `finishedAt` for an instance that ended decide it, so the count does not depend on when the
  cache hears of a crash, and a crash with no times lowers nothing. A terminated state is the
  newest instance to end, and its long run leaves one crash. A last termination can be carried
  over from an older instance, so its long run counts only when its container id is the
  instance the episode last saw running. Then every crash counted in that write is that one or
  later, and those are the count. A count started again that still reads `failing` is a new
  failure, dated from that write; a recovery with no such proof keeps the old date.
- Below three crashes the pod reads `pending` until the retry has been ready (running, with no
  readiness probe) for a minute on the cache's clock. From three it reads `failing` until an
  instance has run ten minutes on that clock, ready or not. The pod is then recovered: it reads
  as usual, and the episode keeps its count until the next crash.
- The episode's reading replaces the pod's label: `Recovering · Waiting`, `Starting` or
  `Running`, with a detail naming the container. kubectl's word for the pod is then only in the
  container's own row of `containers`, whose `reason` still reads `CrashLoopBackOff`. A
  container's failure other than the crash or back-off its episode reads, such as
  `ImagePullBackOff`, wins the label, with the `finishedAt` of its termination as
  `status_cluster_at`, as the ordinary pod reader dates it. A recovering reading has none.
- Time alone recovers a pod, so the store rereads each pod whose `pod_incidents` deadline has
  passed, a batch per transaction, as a write of its stored body. Such a reread keeps the row's
  `updated_at`, the time a relist prunes by, and writes no history, so the next crash is
  counted as if no deadline had been met. A due pod whose stored body no longer reads loses its
  incident and its whole status, which its ordinary reader cannot give without the
  body, until its next write. A pass that fails is tried again after five seconds, since a
  quiet cluster may send no write to wake it. The cache has no signal that it has caught
  up with a watch that sends no bookmarks, so no rule waits for one, and a recovery made while
  the cache is behind the cluster shows a stale reading until the next body.
- An episode remembers when it became failing, and a pod that reads `failing` through it is
  first seen no later than then. So a recovery that the next crash takes back does not make the
  failure look new, whatever the pod read in between.
- A relist rereads a pod with an incident rather than only touching it, since its reading moves
  with time. Its unchanged body adds no history, so its readiness window runs on.
- The janitor trims the history as any other: to about 100 rows and 30 days per container,
  keeping each container's newest row, and sooner when the cache is over its size. A replay
  then starts at the oldest row kept, as a first sight. A loop long enough to fill 100 rows has
  three crashes in what remains, so it still reads `failing`, and the stored first sight keeps
  the older date while the verdict holds. A container whose history is down to its newest row
  replays from that row's time.

What the cache accepts, each in the direction of the rule above or corrected by the next crash:

- A crash with no times after a real ten-minute run adds to the count, and the pod is dated
  from the earlier failure.
- A run of ten minutes lowers nothing unless a body shows it ending, as a terminated state or
  as the last termination of the instance the cache last saw running. A container whose long
  runs the cache never sees keeps adding to its count, and reads `failing` after each crash
  until its retry has run ten minutes on the cache's clock.
- An instance its runtime lost under `Never` reads by its ordinary label even when the kubelet
  restarts it. The restart, once a body shows it, opens an episode.
- An instance that terminated behind a waiting reason other than a back-off, such as `ErrImagePull`,
  is counted when the next one starts. The pod reads `failing` by that reason meanwhile.
- A pod recovered by a stable minute while the cache was behind, or across a relist, stays
  recovered until the next crash, so a pod whose readiness flapped in the gap reads as usual
  meanwhile.
- A trim can drop the last ten-minute run before a loop, and with it what the count started
  from: the count then starts at the oldest row kept, which reads the loop as failing no
  sooner than its own crashes do.

`ClusterCachedDataObjectStatus` serves `label` and a nullable `detail`. The dashboard draws the
label, and shows the detail on hover and keyboard focus.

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
- **Keep kubectl's word in a `status_reason` beside the label.** A recovering pod's row would
  still read `CrashLoopBackOff`, but every other row would hold the same text twice, and every
  reader would have to choose between them. The container's word is in `containers`, which also
  says which container.
- **Store an episode per container**, a row the write steps and rewrites. It is a second copy
  of what the history holds, kept in step by hand: every rule had to reason about both, a
  stored episode outlived a change to the rules that made it, and the table's rows were
  containers while its name said pods. A replay reads at most about 100 rows per container,
  and only for a pod with a restart, a crash or an open incident.
- **Keep a history for as long as its pod exists.** Replays would never start mid-loop, but a
  container at the five-minute back-off cap writes about 900 rows a day, and the cache's size
  limit and the janitor's bounds would no longer hold for the busiest table. A trimmed replay
  errs in the direction the rules already accept.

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
