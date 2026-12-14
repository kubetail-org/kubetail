---
title: Read a crash loop's retry as recovering until it proves itself
date: 2026-12-07
scope: local-server
status: Accepted
amended_by:
  - [Read a status per container, and a pod's from its worst](../../../apps/desktop/docs/adr/2026-12-07-read-a-status-per-container-and-the-pods-from-its-worst.md)
  - [A Pod recovering from a crash loop is the crash loop's](2026-12-07-a-pod-recovering-from-a-crash-loop-is-the-crash-loops.md)
  - [Keep a crash-loop incident open while its Pod reads as recovering](2026-12-08-keep-a-crash-loop-incident-open-while-its-pod-reads-as-recovering.md)
---

# Read a crash loop's retry as recovering until it proves itself

## Context

A crash-looping pod's status flipped on every retry
([#1855](https://github.com/kubetail-org/kubetail/issues/1855)). Pod `web-7d9f`, whose `api`
container crashes five seconds after it starts, read `CrashLoopBackOff` (failing), then `Running`
(ok) or `NotReady` (pending) while the retry ran, then `Error` (failing). The Overview's failing
count dropped the pod for those five seconds, and `status_first_seen_at`, which follows the
verdict, started again with each retry: a pod failing for two days read "failing for 10 seconds".
The [first object status ADR](../../../apps/desktop/docs/adr/2026-12-01-judge-each-objects-status-in-the-local-server.md) recorded
this as a known limit. One body cannot tell such a retry from a healthy run.

## Decision

**A retry has a status of its own** (`kubestore/podrecovery.go`). A retry is a running container
that has run before: it has a `lastState.terminated` or a `restartCount` above zero, whether the
kubelet made it wait out a back-off or restarted it at once.

| What the container is doing | Row reads | Verdict | `status_expires_at` |
| --- | --- | --- | --- |
| Kubernetes is waiting to retry | `CrashLoopBackOff` | failing | empty |
| Retry running, not yet proven | `Recovering · Starting` | failing | one minute after it started, ten with a readiness probe |
| Retry running, proven | `Recovering · Running` | pending | ten minutes after the row first read it |
| Ten minutes after that | its ordinary status, `Running` | ok | empty |

A retry is proven when its readiness probe passes, or, with no readiness probe, once it has run
for one minute. The ten minutes count from the cache's first sight of `Recovering · Running`,
since the pod does not record when a container became ready; a later write that still reads it
keeps the time it has. Readiness lost sends the row back to `Recovering · Starting`, and the ten
minutes start again when the container is next ready.

- **A restart long ago is not a retry.** A proven container that started more than ten minutes
  ago takes its ordinary status, however the cache comes to see it: first sight, a relist, a
  rebuilt cache. A container that crashed once in March and has run since reads `Running`.
- **A probed retry that never becomes ready** takes its ordinary status (`NotReady`, pending)
  ten minutes after it started.
- **The worst container wins.** A container failing for its own reason (`ImagePullBackOff`)
  outranks a retry; among retries, `Starting` outranks `Running`; a retry outranks a container
  on its way up (`ContainerCreating`).
- **An init container follows the rule of a container with no probe**, behind `Init:`:
  `Init:Recovering · Starting`, then `Init:Recovering · Running`, then its ordinary `Init:0/1`.
- **A pod being deleted, and a finished pod, are never recovering.**

**The status is not the body's alone.** `objects.status_expires_at` is when the stored status
stops being true if nothing else happens. A write of a pod running a retry reads the row it
replaces (`stmtSelectStoredStatus`): its label, expiry and `restart_count`. The row speaks for
the run the pod is on only at the same `restart_count`, so a container that restarts again is a
new retry whatever the row read. At the same count, a row that reads the pod's ordinary status
keeps it, since its recovery has ended; a row that reads `Recovering · Running` has proven a
retry with no probe; and a write that reads `Recovering · Running` again never moves its expiry
later. A start the kubelet's clock puts after the write counts from the write, and no later than
the expiry the row holds, so a kubelet clock running ahead holds no pod for longer than the
cache's clock allows.

**The janitor rereads a pod when its status expires** (`rereadExpiredStatuses`, armed on
`expiryTimer`), since a recovered pod with no probe sends nothing more. It rereads the stored
body, writes the status it now gives at a write position of its own and writes no history row.
It runs first when a file opens, so the times that passed while the cache was closed are picked
up, and re-arms on every wake. A reread and an ordinary write of the same body at the same time
give the same status.

**One crash loop opens one incident.** The monitor's `kubernetes.crash_loop` matches a container
waiting in `CrashLoopBackOff`, and its windows carry the incident across a retry. A pod reading
`Recovering · Starting` joins the Pods a Pod signal holds (`recoveringPods` in
`monitor/kubesignals/statements.go`), so neither `kubernetes.failing` nor its workload's
`replicas_unavailable` reports it.

## Alternatives considered

- **Count crashes**, pending for the first few and failing from the third. It needs a stored
  episode per container, and the count says less than whether the current run has held.
- **A retry only after a back-off**, a start ten seconds or more after the last run ended. The
  first retry after a first crash, which the kubelet starts at once, read healthy.
- **A detail sentence beside the label.** An object's status is one label and one verdict
  ([Keep an object's status in one label](../../../apps/desktop/docs/adr/2026-12-06-keep-an-objects-status-in-one-label.md)).
- **Judge the retry at read time.** Every reader, SQL counts and KubeQuery included, would need
  the rule, and the Overview's counts read the stored verdict.

## Consequences

The verdict of a crash loop whose retries die within a minute stays failing, and its
`status_first_seen_at` with it. A pod's status depends on when the cache saw it: a cache rebuilt
mid-retry counts the ten minutes from its own first sight, which keeps a pod pending longer,
never shorter. Known limits:

- **A single restart reads as recovering.** One kill for memory, or a node reboot, shows every
  pod it restarted as `Recovering` for up to ten minutes.
- **A container that runs longer than a minute before each crash**, say 90 seconds, goes
  failing → pending → failing. It never reads ok, but `status_first_seen_at` starts again each
  cycle. Its crash loop incident stays open and marks the row. A probed container that passes
  its probe and then crashes within seconds does the same.
- **A workload can disagree with its recovering pod.** A Deployment, ReplicaSet, StatefulSet,
  DaemonSet or Job is judged from its own body, and Kubernetes counts a pod as ready without
  knowing this rule. While a pod reads `Recovering · Starting`, its owner can read ok: Deployment
  `web` with one pod whose container has no readiness probe reads every replica available during
  each retry and short of replicas between them, so the workload's verdict and
  `status_first_seen_at` still move with every retry. The crash loop incident's subject is the
  top owner, so the workload's row carries the incident marker throughout. A workload is not
  judged from its pods' verdicts: an object's status is read from that object alone.
- **A run the cache never saw start** is judged by its restart count: a row that reads `Running`
  and a body with more restarts starts a recovery, though the restart may be minutes old.
- **A native sidecar is not read as a retry.** An init container that keeps running
  (`restartPolicy: Always`) is past the init containers that decide an `Init:` status and is not
  among the regular ones, so its restart reads as the pod's ordinary status.
- **The monitor matches the label.** `recoveringPods` names `Recovering · Starting` and its
  `Init:` form, the one place a signal reads a label and not a verdict alone: a change to the
  label changes that statement.

## Revisit when

Kubernetes records when a container became ready, or a workload's status is judged from its
pods.
