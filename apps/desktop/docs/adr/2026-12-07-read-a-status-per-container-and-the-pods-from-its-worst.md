---
title: Read a status per container, and a pod's from its worst
date: 2026-12-07
scope: cross-cutting
status: Accepted
---

# Read a status per container, and a pod's from its worst

## Context

The Local Server read one status per pod, and the webview read each container's again with rules of
its own ([#2111](https://github.com/kubetail-org/kubetail/issues/2111)). The two disagreed on
one screen: pod `web-7d9f`, whose `api` container was ten seconds into a retry, read
`Recovering · Starting` (failing) on its row and `Running` (ok) on `api`'s pill in the pod panel.

The pod's own status could also hide its worst container. `podReason` copied kubectl's
`printPod`, which lets the first container in the list with a waiting or terminated reason
decide. A pod whose `proxy`, listed first, was still pulling its image (`ContainerCreating`)
and whose `api` was in `CrashLoopBackOff` read `ContainerCreating`, pending. The Overview did not
count it as failing, and `kubernetes.crash_loop`, which reports a pod only under a `failing`
verdict, stayed quiet.

The [retry ADR](../../../../local-server/docs/adr/2026-12-07-read-a-crash-loops-retry-as-recovering.md) kept one label and one
expiry on the pod's row and resolved every container's retry against them, so two containers
restarting together could not each have their own answer.

## Decision

**The Local Server reads a status for each container** (`kubestore/containerstatus.go`), in the
words a pod's status uses, with no `Init:` prefix:

| Container | Label | Verdict |
| --- | --- | --- |
| Running and ready | `Running` | ok |
| Running, not ready | `NotReady` | pending |
| Running a retry, not proven | `Recovering · Starting` | failing |
| Running a retry, proven | `Recovering · Running` | pending |
| Waiting, on its way up | `ContainerCreating`, `PodInitializing` | pending |
| Waiting, stuck | `CrashLoopBackOff`, `ImagePullBackOff` | failing |
| Ended cleanly | `Completed` | ok |
| Ended badly | `Error`, `OOMKilled`, `ExitCode:3`, `Signal:9` | failing |
| No state yet, or waiting with no reason | none | none |

An init container that is not a native sidecar has no readiness: it reads `Running` while it
runs, and `Completed` once it exits with code 0, a word kubectl never prints for it. A native
sidecar reads as a regular container does.

**Each container remembers its own recovery.** The `containers` row carries `status_label`,
`status_verdict`, `status_expires_at` and `retry_first_seen_at`, when the cache first saw the
run's retry, by its own clock. The retry counts from the kubelet's `startedAt`, or from
`retry_first_seen_at` when the kubelet's clock puts the start later: each value keeps to one
clock, as `status_first_seen_at` and `status_cluster_at` do. A write of a pod with a container whose retry started less than twenty
minutes ago (`settledAfter`, past the longest a retry can read as recovering) reads that pod's
`containers` rows before it replaces them (`stmtSelectStoredContainerStatuses`), and resolves
each container against its own row: its label, its expiry, its first sight of the retry, its own `restarts`
and its `container_id`, since an instance can be replaced at the same count
(`podContainer.resolve` in `podrecovery.go`). Any other write stores the rows its projection
read. The retry rules and times are the retry ADR's, each counted as above, so neither the cache's clock catching up with a kubelet's, nor a start reported late, nor a write
landing before the janitor's reread moves a deadline: a retry with no probe whose
`Recovering · Starting` ran out before a write was proven when it ran out, as the reread would
have read it. A run is told by the `containerID` and `startedAt` the kubelet reports for every
running container; a status missing either is read as it is reported, which can misread that
one update, and the next whole status is read against the row it left. The pod row's
`status_expires_at` is the earliest of its containers', so the
janitor's timer and its index stay as they were. The janitor's reread resolves the stored body
against the same rows, as an ordinary write would, and rewrites the container rows
(`stmtRewriteContainerStatuses`) and the pod row; a container whose label or verdict moved moves
the pod's write position, since a reader of the pod reads its containers.

**A pod's status is read from its pod-level facts and its containers' statuses, and from
nothing else in a container** (`podReading.status` in `podstatus.go`). Its containers are those
its spec lists, in the spec's order, each with the status its `containers` row is written from:
a status the spec does not list reads nowhere, and the last of two under one name is the one
read. The first of these that
speaks decides:

1. **A pod-level fact**: a pod being deleted (`Terminating`), a pod-level reason (`Evicted`,
   `NodeLost`), or the phase `Unknown`.
2. **The init container the pod waits on**, while the pod is not `Initialized`, behind `Init:`.
   One that runs or waits its turn reads its place in the order, `Init:0/1`; a native sidecar
   that has started holds the pod no longer.
3. **The regular containers, and each native sidecar that has not started.** A pod still
   running reads its worst container's status. One that failed reads its failing container's,
   else `Failed`. One that succeeded reads `Completed`.
4. **A scheduling gate, else the phase**, for a pod with no container status yet.

The containers are ranked, worst first, the first in the list winning among equals, regular
containers before native sidecars:

1. Failing for its own reason (`ImagePullBackOff`, `CrashLoopBackOff`, `Error`)
2. `Recovering · Starting`
3. `Recovering · Running`
4. Pending for its own reason (`ContainerCreating`)
5. `NotReady`
6. `Running`
7. `Completed`

So a pod with a container still running never reads `Completed`. A pod whose containers all
read `Running` and which is not `Ready` (a readiness gate) still reads `NotReady`.
`status_cluster_at` comes from the container the label came from, or from the `Ready` condition
for `Running` and `NotReady`.

The labels are the words kubectl prints, and the choice among them is not kubectl's: its
`printPod` lets a container's reason replace a pod-level one, reads a native sidecar that
restarts in an initialized pod as `Init:0/1`, and reads a failed pod by its first container.

The pod above reads `CrashLoopBackOff`, failing, in either order of its containers. Two
containers that restart together at 10:05, `api` with no probe and `worker` whose probe passes at
10:08, read:

| Time | `api` | `worker` | Pod row |
| --- | --- | --- | --- |
| 10:05 | `Recovering · Starting` | `Recovering · Starting` | `Recovering · Starting` |
| 10:06 | `Recovering · Running` | `Recovering · Starting` | `Recovering · Starting` |
| 10:08 | `Recovering · Running` | `Recovering · Running` | `Recovering · Running` |
| 10:16 | `Running` | `Recovering · Running` | `Recovering · Running` |
| 10:18 | `Running` | `Running` | `Running` |

**The webview draws both and judges nothing.** A pod's `status` in GraphQL carries
`containers`: each container with a status, its name, `init`, label and verdict; null for every
other kind. It is read in the statement that already loads the body for a frame
(`stmtSelectObjectBodyWithStatus`), never in a query or a watch of its own, so a pod's pills and
its row describe one write. The pod panel's Containers card draws its pills from it
(`podContainers` in `src/lib/pod-detail.ts`) and reads no container state off the body.

This amends the [labels and verdicts ADR](2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md),
whose pod label was kubectl's `printPod`, and the retry ADR, whose memory was the pod row's and
whose pod read the worst of its retries alone.

## Alternatives considered

- **Keep kubectl's pick.** The row would match `kubectl get pods`, and hide a failing container
  behind any container listed before it.
- **Keep kubectl's scan of the containers' states, and let a container replace its pick only
  when it ranks strictly worse.** A pod whose containers agree would read as kubectl prints it,
  from two sets of rules over the same facts: the pod's label and its pills could then disagree
  for a reason neither shows.
- **Keep the memory on the pod row.** Two containers restarting together share one label and one
  expiry, so one container proven makes the other read proven, or the pod reads neither.
- **Judge the containers in the webview.** A second set of rules, which disagreed with the first;
  this is the bug.
- **Serve the container list in a query of its own, or fetch it when the panel opens.** Two reads
  can disagree for a moment, which is the bug again; a frame already carries the pod's whole
  body, so the list adds little to it.

## Consequences

The pod panel's pills and the pod's row read the same words from one rule. A pod whose
containers disagree no longer matches `kubectl get pods`: the KubeQuery prompt says so.

- **A native sidecar does not decide its pod's status once it has started**, as before: kubectl
  skips it, and the pod's `Ready` condition already counts its readiness. One that has not
  started in an initialized pod is restarting, and ranks with the regular containers, so a
  Local Server in `CrashLoopBackOff` makes its pod read `CrashLoopBackOff`, failing. Its own row reads its retry, so its pill
  can read `Recovering · Starting` on a pod that reads `Running` for up to ten minutes.
- **A pod-level fact can read better than a container**: a pod being deleted reads `Terminating`,
  pending, over a container in `CrashLoopBackOff`.
- **A write of a pod with a retry reads its containers rows**, one statement more than the pod
  row it read before; a pod with none reads nothing.
- A change to the ranking or to a container's label changes the pod's: the per-container table and
  the ranking are tested together (`containerstatus_test.go`, `TestTheWorstContainerDecidesAPod`,
  `TestAPodsVerdictIsNeverBetterThanItsWorstContainers`).

## Revisit when

A native sidecar's status is wanted on its pod, or Kubernetes reports a pod status of its own.
