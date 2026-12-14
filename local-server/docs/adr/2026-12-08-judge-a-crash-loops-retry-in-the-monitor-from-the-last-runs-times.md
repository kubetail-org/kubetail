---
title: Judge a crash loop's retry in the monitor, from the last run's times the cache stores
date: 2026-12-08
scope: local-server
status: Accepted
amends: [A Pod recovering from a crash loop is the crash loop's](2026-12-07-a-pod-recovering-from-a-crash-loop-is-the-crash-loops.md)
---

# Judge a crash loop's retry in the monitor, from the last run's times the cache stores

## Context

The monitor avoids alerting twice about one problem: while a Pod is in a crash loop, only
`crash_loop` reports it, and the workload signals, `pod_pending` and `failing` leave it out.

A crash loop has gaps. The container crashes, waits, restarts, runs for a while and crashes again.
While it runs, nothing waits in `CrashLoopBackOff`. So [A Pod recovering from a crash loop is the
crash loop's](2026-12-07-a-pod-recovering-from-a-crash-loop-is-the-crash-loops.md) also holds a
Pod whose container restarted and reads as recovering.

Holding every such Pod treats every restart as a crash loop. A Deployment's one Pod is killed for
memory, restarts once and comes back failing its readiness probe for six minutes: the Pod is held,
`replicas_unavailable` never starts its window, `crash_loop` sees no container crashing, and no
incident opens. [Hold a recovering Pod for the crash loop only after a
back-off](2026-12-07-hold-a-recovering-pod-for-the-crash-loop-only-after-a-back-off.md) fixed that
with a rule the cache applied, storing the answer as a flag on the container's row,
`is_crash_loop_retry`, that only the monitor read. "Crash loop" is the monitor's word, and the
cache stored a judgment the monitor makes, not a fact about the Pod.

## Decision

**A recovering Pod is held for the crash loop only when one of its containers is on a crash
loop's retry. A container is when all three are true:**

- **It runs and reads as recovering**: its state is running and its own status is
  `Recovering · Starting` or `Recovering · Running`. A container's status carries no `Init:`;
  that prefix is the Pod's. A waiting or terminated container's status is its reason, which a
  runtime may word the same, so the state is checked too.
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

The Pod's status alone answers the question. Nothing is read from what the cache saw earlier, so
the answer is the same whenever the monitor looks: after a relist, after a late update, or when the
cache first sees the Pod in the middle of a loop.

**The cache stores the facts and the monitor applies the rule.** Each `containers` row carries
`last_started_at` and `last_finished_at`, the previous run's times in millis by the kubelet's
clock, beside `last_reason` and `last_exit_code`. A time the kubelet did not report, could not be
read or reported as the epoch, as it does for a container that never started, is `NULL`.
`retryPods` (`monitor/kubesignals/statements.go`) applies the three conditions to the container's
row, with `crashLoopRun` beside it; a `NULL` time makes the run's length unknown, and the
container is not held.

[Keep a crash-loop incident open while its Pod reads as
recovering](2026-12-08-keep-a-crash-loop-incident-open-while-its-pod-reads-as-recovering.md) says
the Pods of `retryPods` have a container whose row carries `is_crash_loop_retry`. That now reads
as a container that meets the three conditions above.

`TestARetryIsTheCrashLoopsOnlyAfterAShortRestartedRun` and
`TestAShortRestartedRunOnASettledContainerIsNoCrashLoops` hold the rule, with
`TestARecoveringPodIsTheCrashLoops`, `TestAPodThatRestartedOnceIsNoCrashLoops` and
`TestACrashLoopIsOneIncidentAcrossItsRetries`, in `kubesignals`;
`TestAContainersRowCarriesItsLastRunsTimes` holds the columns in `kubestore`.

## Alternatives considered

- **Keep the flag in the cache.** It answers only the monitor's question, says nothing of how long
  the run lasted, and keeps a monitor rule in the cache's writer, where a change to the rule is a
  change to the cache.
- **Hold a retry past `restart_count >= 2` alone.** A restart count is a lifetime count: a Pod that
  crashed twice last week, ran three hours and restarted would be held. The length of the run
  before the retry says whether the container is crash-looping now.
- **Keep a crash count in the cache.** It depends on what the cache happened to see: a relist
  skips a restart, and a cache that first sees a Pod mid-loop starts at none.
- **Remember whether the cache saw the container wait in `CrashLoopBackOff`, and hold the retry
  that follows.** It depends on the cache catching the right moment, and it often does not: a
  relist skips the wait, an update lands a second past a deadline, or the cache first sees the Pod
  in the middle of a loop. Each reads the same crash loop differently.
- **Hold a Pod while `crash_loop` has seen its subject within its resolve-after window.** A reading
  is computed from the cache alone (`Integration.Read`, `monitor/integration.go`) and cannot see
  incidents. A crash loop's subject is also the Pod's top controller, so one crash-looping Pod
  would hold a sibling that restarted once.
- **Judge only the container the Pod's status reads.** It releases a Pod kept unready by a
  container that restarted once while a sibling in a crash loop recovers. The workload has a
  crash loop either way, and choosing the container ties the rule to how the Pod's label is read.

## Consequences

A Pod whose container restarted once, or crashed after a run of ten minutes or more, reads as
recovering but is not held. It is reported as any Pod that is not ready, after the signal's usual
window.

A status with no `startedAt` or `finishedAt` on its last run is not held, and neither is a
container looping on start errors, which has no previous run to measure.

A Pod is held for any of its containers in a crash loop, whichever container keeps it unready.

The cache's `containers` rows say how long each container's previous run lasted, which any reader
can use.

## Revisit when

A held Pod hides a shortage that is not the crash loop's, or the kubelet reports a container's
back-off in its status.
