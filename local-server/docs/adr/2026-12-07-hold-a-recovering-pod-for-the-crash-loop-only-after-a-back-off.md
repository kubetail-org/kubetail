---
title: Hold a recovering Pod for the crash loop only after a back-off
date: 2026-12-07
scope: local-server
status: Superseded by [2026-12-08-judge-a-crash-loops-retry-in-the-monitor-from-the-last-runs-times](2026-12-08-judge-a-crash-loops-retry-in-the-monitor-from-the-last-runs-times.md)
amends: [A Pod recovering from a crash loop is the crash loop's](2026-12-07-a-pod-recovering-from-a-crash-loop-is-the-crash-loops.md)
---

# Hold a recovering Pod for the crash loop only after a back-off

## Context

The monitor avoids alerting twice about one problem: while a Pod is in a crash loop, only
`crash_loop` reports it, and the workload signals, `pod_pending` and `failing` leave it out.

A crash loop has gaps. The container crashes, waits, restarts, runs for a while and crashes again.
While it runs, nothing waits in `CrashLoopBackOff`. So [A Pod recovering from a crash loop is the
crash loop's](2026-12-07-a-pod-recovering-from-a-crash-loop-is-the-crash-loops.md) also held every
Pod whose container had restarted and read as recovering (`Recovering · Starting`,
`Init:Recovering · Starting` or `Init:Recovering · Running`).

That treated every restart as a crash loop, a container that restarted once included:

1. A Deployment has one Pod. It runs out of memory and is killed.
2. The kubelet restarts it once.
3. The app comes back broken, and fails its readiness probe for six minutes.
4. The monitor held the Pod for the crash loop, so `replicas_unavailable` never started its window.
5. `crash_loop` reported nothing: no container was crashing.

The app was down for six minutes and no incident opened.

## Decision

**A recovering Pod is held for the crash loop only when one of its containers is in one. A
container is in a crash loop when both are true:**

- **It has restarted at least twice** (`restartCount` of 2 or more). One restart is not a loop.
- **Its previous run lasted less than ten minutes**, by the `startedAt` and `finishedAt` of its
  `lastState.terminated`. A container that ran three hours and then crashed is not looping.

| What happened | Crash loop? | Result |
|---|---|---|
| Crashed once, restarted, now not ready | No | `replicas_unavailable` reports it after its usual window |
| Crashing every minute or so | Yes | Only `crash_loop` reports it |
| Ran three hours, crashed, restarted | No | Reported as any Pod that is not ready |

Ten minutes is how long the kubelet remembers that a container has been crashing. It restarts a
first crash at once and backs off the restarts that follow, and it forgets a container's back-off
ten minutes after a restart (`HasExpiredFunc`, `pkg/kubelet/kubelet.go`, v1.35), so it treats a
crash after a longer run as a first crash again. The rule follows that back-off and does not
promise to match it: no status reports the back-off itself.

The Pod's status alone answers the question (`retryOf`, `kubestore/podrecovery.go`). Nothing is
read from what the cache saw earlier, so the answer is the same whenever the monitor looks: after
a relist, after a late update, or when the cache first sees the Pod in the middle of a loop.

The `containers` row of a container that reads as recovering in a crash loop carries the flag
`is_crash_loop_retry`. `recoveringPods` (`monitor/kubesignals/statements.go`) holds only a Pod
with such a container.

`TestARecoveringPodIsTheCrashLoops`, `TestAPodThatRestartedOnceIsNoCrashLoops` and
`TestACrashLoopIsOneIncidentAcrossItsRetries` hold it in `kubesignals`;
`TestARetryAfterAShortRestartedRunIsACrashLoops` in `kubestore`.

## Alternatives considered

- **Remember whether the cache saw the container wait in `CrashLoopBackOff`, and hold the retry
  that follows.** It depends on the cache catching the right moment, and it often does not: a
  relist skips the wait, an update lands a second past a deadline, or the cache first sees the Pod
  in the middle of a loop. Each reads the same crash loop differently.
- **Hold a Pod while `crash_loop` has seen its subject within its resolve-after window.** A reading
  is computed from the cache alone (`Integration.Read`, `monitor/integration.go`) and cannot see
  incidents. A crash loop's subject is also the Pod's top controller, so one crash-looping Pod
  would hold a sibling that restarted once.
- **Hold a retry past a minimum restart count alone.** A restart count says how often a container
  has restarted in its Pod's life, not whether it is crash-looping now. The length of the run
  before the retry says that.
- **Flag only the container the Pod's status reads.** It releases a Pod kept unready by a
  container that restarted once while a sibling in a crash loop recovers. The workload has a
  crash loop either way, and choosing the container ties the flag to how the Pod's label is
  read.

## Consequences

A Pod whose container restarted once, or crashed after a run of ten minutes or more, reads as
recovering but is not held. It is reported as any Pod that is not ready, after the signal's usual
window.

A status with no `startedAt` or `finishedAt` on its last run is not held.

A Pod is held for any of its containers in a crash loop, whichever container keeps it unready.

## Revisit when

A held Pod hides a shortage that is not the crash loop's, or the kubelet reports a container's
back-off in its status.
