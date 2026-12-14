---
title: Judge each object's status in the Local Server, with labels and verdicts that agree across kinds
date: 2026-12-06
scope: cross-cutting
status: Accepted
amended_by:
  - [Keep an object's status in one label, with no detail column](2026-12-06-keep-an-objects-status-in-one-label.md)
  - [Read a crash loop's retry as recovering until it proves itself](../../../../local-server/docs/adr/2026-12-07-read-a-crash-loops-retry-as-recovering.md)
  - [Read a status per container, and a pod's from its worst](2026-12-07-read-a-status-per-container-and-the-pods-from-its-worst.md)
---

# Judge each object's status in the Local Server, with labels and verdicts that agree across kinds

## Context

The [first object status ADR](2026-12-01-judge-each-objects-status-in-the-local-server.md) had the
Local Server read every status the dashboard draws, into a label and one of four verdicts. Each
kind's reading made sense alone. Read across kinds they did not
([#2091](https://github.com/kubetail-org/kubetail/issues/2091)):

- The same word carried different verdicts. `Running` was ok on a Pod and pending on a Job;
  `Unknown` was failing on a Node and pending on a Pod; `Scaled to zero` was ok, though
  `paused` is defined as an object stopped on purpose.
- The same situation carried different words. A converging Deployment read `Progressing` and a
  converging StatefulSet `Not ready`; "not ready" was spelled `NotReady` and `Not ready`; an
  APIService read the raw `True` or `False (MissingEndpoints)`; a ResourceClaim's labels were
  the only lowercase ones.
- A pod was failing only when its label was on an allowlist, so a failure the list missed,
  such as `ContainerCannotRun` or `StartError`, read as pending.
- A Job's `SuccessCriteriaMet` was ok while its pods still wound down, a gated pod read
  `Pending` where kubectl prints `SchedulingGated`, and a volume `Released` under `Retain` read
  pending though nothing moves it until a person acts.

A user scans a status column, the tabs and the Overview's counts by verdict. A word that means
two things there misleads them.

## Decision

**The Local Server reads every status the dashboard draws, as it writes the object**
(`kubestore/objectstatus.go`, a pod's in `podstatus.go`). The webview draws `object.status` in
every status column and reads no status off a body.

**Every kind shares four verdicts**: `ok` (healthy, running or finished), `pending` (on its way
somewhere), `failing` (broken, or not coming back on its own), and `paused`, an object stopped
on purpose that waits for a person. A reading that is failing stays failing when the object is
also stopped: a cordoned node that is not ready is failing.

**A label is Kubetail's reading, not kubectl's output.** It uses kubectl's word where users
know the status by that word (`CrashLoopBackOff`, `SchedulingDisabled`), and departs from it
where another word is clearer or is the one another kind already uses for the same situation.
What matches or counts statuses reads the verdict, never the label's text.

**A label means one verdict on every kind**, apart from the exceptions below.

| Kind | Label | Verdict |
| --- | --- | --- |
| Pod | kubectl's `printPod`, `SchedulingGated` included; `NotReady` for a running pod that is not ready | see below |
| Node | `Ready`, `NotReady` or `Unknown`, then `,SchedulingDisabled` when cordoned | ready ok, cordoned and ready paused, else failing |
| Namespace, PersistentVolumeClaim | the phase, or `Terminating` while being deleted | `Active`, `Bound` ok; `Lost` failing; the rest pending |
| PersistentVolume | the phase, or `Terminating` | `Bound`, `Available` ok; `Failed` failing; `Released` paused under `Retain`, else pending; the rest pending |
| Job | kubectl's: `Complete`, `Failed`, `Terminating`, `FailureTarget`, `SuccessCriteriaMet`, `Suspended`, else `Running` | `Complete`, `Running` ok; `Failed`, `FailureTarget` failing; `Suspended` paused; `SuccessCriteriaMet`, `Terminating` pending |
| CronJob | `Suspended`, else `Scheduled`; `Terminating` while being deleted | suspended paused, else ok |
| Deployment | `kubectl rollout status`'s: `Progressing` until the spec is observed, `Failed`, `Paused`, `Scaled to zero`, `Available`, else `Progressing` | `Available` ok; `Failed` failing; `Paused`, `Scaled to zero` paused; `Progressing` pending |
| StatefulSet, ReplicaSet, ReplicationController | `Ready`, `Progressing`, `Scaled to zero`, and a ReplicaSet's or ReplicationController's `Failed` on `ReplicaFailure` | `Ready` ok; `Progressing` pending; `Scaled to zero` paused; `Failed` failing |
| DaemonSet | `Ready`, `Progressing`, `No nodes` | `Ready`, `No nodes` ok; `Progressing` pending |
| CertificateSigningRequest | kubectl's: `Pending`, `Approved` or `Denied`, then `,Failed` and `,Issued` | issued ok; denied or failed failing; else pending |
| CustomResourceDefinition | `Established`, `Names not accepted`, `Pending`, `Terminating` | `Established` ok; `Names not accepted` failing; else pending |
| APIService | `Available`, else `Unavailable` with the `Available` condition's reason, `Unavailable (MissingEndpoints)` | `Available` ok; `Unavailable` failing when the condition is `False`, pending when `Unknown` |
| ServiceCIDR | `Ready`, `NotReady`, `Pending`, `Terminating` | `Ready` ok; `NotReady` failing; else pending |
| VolumeAttachment | `Attached`, `Attaching`, `Attach failed`, `Detach failed` | `Attached` ok; the failures failing; `Attaching` pending |
| ResourceClaim | kubectl's state, capitalised: `Allocated`, `Reserved`, `Deleted`, comma-joined, else `Pending`; dated by `allocationTimestamp` | allocated and not deleted ok, else pending |
| ComponentStatus | `Healthy` or `Unhealthy` | `Healthy` ok; `Unhealthy` failing |

**A pod is failing unless its label names a pod on its way up.** `Running`, `Completed` and
`Succeeded` are ok. Pending is a short list: the phase `Pending`, `SchedulingGated`, the
kubelet's waiting reasons for a container it is still starting (`ContainerCreating`,
`PodInitializing`, `Unallocated`, `RestartingAllContainers`), `NotReady`, `Terminating`, an init
container's place in the order (`Init:1/2`), and the same reasons behind `Init:`. Every other
label is failing: a terminated container's reason other than `Completed` (`Error`, `OOMKilled`,
`StartError`, `ContainerCannotRun`), the kubelet's reasons for a container it cannot pull, create,
start or keep running (`ErrImagePull`, `ImagePullBackOff`, `ErrImageNeverPull`,
`CreateContainerConfigError`, the hook errors, `CrashLoopBackOff`), `Signal:` and `ExitCode:`, a
pod-level reason (`Evicted`, `DeadlineExceeded`, `NodeLost`), and the phases `Failed` and
`Unknown`, as is a pod on a lost node that kubectl prints `Unknown`. A pod in phase `Failed` is
failing whatever its label. A gate is applied before the containers, as kubectl does, so a
container's state overrides it.

**These labels carry two verdicts, each for a reason:**

- **`NotReady`** is pending on a Pod and failing on a Node or ServiceCIDR. A running pod is not
  ready while its readiness probe has yet to pass, on every start; a node or a service range
  that is not ready has stopped working. kubectl spells both the same, and so do we.
- **`Released`** on a PersistentVolume is paused under `Retain` and pending under any other
  policy: the label is the phase, and the policy decides whether anything moves it on.
- **`Unavailable`** on an APIService is failing when the condition is `False` and pending when
  it is `Unknown`: the aggregator has not judged it yet.

**A status carries two times, each on one clock, and nothing combines them.**
`status_first_seen_at` is the cache's clock at the first write that showed the current verdict;
a write that keeps the verdict keeps it, whatever the label does. `status_cluster_at` is a time
the cluster recorded on the fact the reading came from, copied on every write: a condition's
`lastTransitionTime`, a deletion's request, a container's `finishedAt`, a scheduling gate's
condition, a phase transition, an `allocationTimestamp`, an attach error's `time`; null when
that fact carries none. Both are served on `ClusterCachedDataObjectStatus`, as `firstSeenAt` and
`clusterAt`.

## Alternatives considered

- **Print kubectl's STATUS verbatim.** kubectl prints no status for most kinds, a raw condition
  status for some, and several facts in one column for a pod. Holding to it rules out
  `NotReady` for a running pod, `Available` for an APIService and one spelling across kinds, and
  the dashboard was never exact about it.
- **Keep each kind's own word.** kubectl's raw `True` for an APIService, or a lowercase
  ResourceClaim state, says nothing in a column beside other kinds, and two spellings of one
  state split a search or a count.
- **Keep the pod allowlist of failing reasons.** Every reason it missed read as pending, and
  the kubelet and the runtimes add reasons over time. Listing the few reasons a pod holds on
  its way up turns a miss into a false alarm, which a user sees, instead of a hidden failure.
- **Tell a waiting reason from a terminated one in `podReason`.** It would judge a reason by
  where it came from, but a terminated `Completed` is the only terminated reason that is not a
  failure, and none of the waiting reasons on the way up is ever a terminated reason, so the
  label alone decides as well.
- **Read a DaemonSet with no nodes as paused.** No one stopped it; the cluster has no node its
  selector matches, and it runs as soon as one joins.
- **Read a pod's `NotReady` as failing, or a node's as pending.** The first would turn every
  starting pod red; the second would hide a broken node among the starting ones.
- **Bump `writerVersion`.** No installed cache holds the old readings: the app has not shipped.

## Consequences

Each kind's rule has one home and one test table, beside its reader. A new pod reason the
kubelet or a runtime adds reads as failing until it joins the pending list, if it belongs
there. A change to a rule bumps `writerVersion` once the app has shipped; until `desktop/v0.1.0`
a dev cache is cleared instead. `paused` is a fourth tab on a kind's table and a grey dot on its
pill. A kind the table draws a status for
and the Local Server has no reader for draws a dash, so a new built-in status column needs its
reader first. Custom resources have no status: their columns are what their authors declared.

## Revisit when

A detail column exists: the reason in `Unavailable (MissingEndpoints)` moves there, and so
could a pending pod's `Unschedulable`.
