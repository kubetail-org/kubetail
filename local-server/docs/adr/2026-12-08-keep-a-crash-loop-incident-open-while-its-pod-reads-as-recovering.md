---
title: Keep a crash-loop incident open while its Pod reads as recovering
date: 2026-12-08
scope: local-server
status: Accepted
---

# Keep a crash-loop incident open while its Pod reads as recovering

Amends [Read a crash loop's retry as recovering until it proves itself](2026-12-07-read-a-crash-loops-retry-as-recovering.md),
which lets `crash_loop`'s windows alone carry an incident across a retry.

## Context

When a container keeps crashing, Kubetail opens a crash-loop incident. Once the crashes stop, two clocks start, and they disagree:

- The **incident** resolves 5 minutes after the monitor last saw the container in `CrashLoopBackOff`.
- The **Pod** reads `Recovering` for up to 10 minutes after its restart. That is its trial period: a crash inside it counts as the same crash loop.

So for about five minutes the app says two things at once: the incident is *Resolved*, and the Pod it is about is still *Recovering*.

**Example 1: a fix.** Pod `web-7d9f` crash-loops and is fixed at 10:05.

| Time | The Pod reads | The incident read | The incident reads now |
|---|---|---|---|
| 10:05 | `Recovering · Starting` | Open | Open |
| 10:06 | `Recovering · Running` | Open | Open |
| 10:10 | `Recovering · Running` | **Resolved** | Open |
| 10:16 | `Running` | Resolved | Resolved |

At 10:10 the user opens a resolved incident and finds its Pod still on trial.

**Example 2: a slow crash loop.** A container runs six minutes, crashes, restarts, and does it again all day. The Pod reads `Recovering` the whole time. The incident resolved five minutes into each run, one minute before the next crash, and reopened two minutes after it. One broken container showed up as a long list of resolved and reopened occurrences instead of one open incident.

The two clocks are `resolveAfter` (`kubesignals`) and `recoveringFor` (`kubestore`), and a crash
within `crashLoopRun` of a restart is the same loop. The other signals have no such gap: their
verdicts keep no memory, so the object reads `ok` before its incident resolves.

## Decision

**A crash-loop incident now stays open while a Pod it covers reads as recovering.**

On every reading, the monitor also notes which workloads have a Pod that reads as recovering from a crash loop. While a workload is on that list, its open incident does not resolve. The five-minute clock keeps running underneath, so the incident resolves at the first reading where both are true: the crash loop has not been seen for five minutes, and no Pod is still recovering.

- In example 1 the incident stays open through 10:10 and resolves at 10:16, when `web-7d9f` reads `Running`.
- In example 2 the incident never resolves between crashes, so the slow crash loop is one occurrence.

Three things stay as they were:

- **A recovering Pod is not a crash sighting.** The incident's "last seen" stays at the last real `CrashLoopBackOff`, and the occurrence ends there once it resolves.
- **The wait is bounded.** A Pod reads `Recovering` for ten minutes at most after a restart. A Pod deleted while recovering drops off the list, and its incident resolves after five minutes as before.
- **Other alerts are not hidden.** A Pod reading `Recovering · Running` is ready. If its Deployment is short of replicas because of another Pod, `replicas_unavailable` still reports it.

One gap is accepted. A Pod's status shows its worst container. If a native sidecar is on a retry beside an app container that runs fine, the Pod reads `Running`, not `Recovering`, so that Pod does not hold its incident open.

In the code:

**An incident does not resolve while a reading lists its subject in `Recovering`.**
`Reading.Recovering` lists `Recovery{Signal, SubjectKey}`: a subject the signal is not seen on now
that has yet to show it stopped. A recovery is not a sighting: it moves no `last_seen_at` and
starts nothing. The fold keeps counting the window of absence through it, but ends an open
occurrence as `resolved` only at a judged reading where it has been absent for resolve-after and is
not recovering. A recovery that ends inside resolve-after changes nothing. A pair that has yet to
open an occurrence is not held: it expires at resolve-after as before, so a sighting after a long
recovery starts a fresh open-after rather than opening at once, backdated to the first.

**`stmtCrashLoop` answers every recovering Pod beside its sightings, marked, and `kubesignals`
turns them into recoveries of `crash_loop`**: the Pods of `retryPods`, each reading one of the four
recovering labels (`Recovering · Starting`, `Recovering · Running`, `Init:Recovering · Starting`,
`Init:Recovering · Running`) with a container whose row carries `is_crash_loop_retry`. So the
incident is open exactly while a Pod under its subject reads as recovering.

**Which Pods a Pod signal holds is unchanged**: `recoveringPods`, which is `retryPods` less the Pods
reading `Recovering · Running`. A Pod whose proven retry left it ready is a recovery and is held by
no signal: it is ready, its verdict is `pending`, which no other signal takes for a Running Pod,
and holding it would only hide from `replicas_unavailable`, `rollout_stalled` and `failing` what
its neighbours do.

## Alternatives considered

- **Count a recovering Pod as a sighting.** It moves `last_seen_at`, so the incident would read as
  seen through a retry that never crashed, and its occurrence would end at the Pod's recovery, not
  at its last back-off.
- **Hold the incident while a Pod under its subject reads `pending`.** A Pod pending for another
  cause, such as one no Node can take, would hold a fixed crash loop open with no bound, and
  another signal reports that cause. A retry not yet proven reads `failing`, so it would need a
  second rule anyway.
- **Take every Pod with a container on a retry as a recovery, whatever the Pod reads.** It covers
  the native sidecar below, but it is a second set of Pods, read from `containers` under a partial
  index of its own, beside the one the labels give. The rule "open while the Pod reads as
  recovering" needs neither.
- **Lengthen `crash_loop`'s resolve-after past `recoveringFor`.** It would hold every crash loop
  open fifteen minutes after a real fix too, and still split a loop whose retries run longer.
- **Hold a `Recovering · Running` Pod in `heldPods` too.** See the decision: it would hide other
  failures under the same workload.

## Consequences

The hold is bounded. A Pod reads `Recovering · Running` for `recoveringFor` at most and its ordinary
status by `settledAfter`, and a Pod deleted while recovering leaves the reading, so its incident
resolves by resolve-after as before. A crash loop's subject is the Pod's top controller, so one Pod
still recovering holds the incident open for the whole workload, which has not proven itself.

A Pod's status names its worst container, so a Pod with a container on a retry can read something
else, and is then no recovery. One that reads another container's failure stays visible to
`failing` and the workload signals. A native sidecar's proven retry beside a ready app leaves its
Pod reading `Running`: the crash loop's incident can resolve at resolve-after while that Local-Server is
still on its retry, and a slow crash loop of such a Local-Server reads as one occurrence per back-off.

A change to the recovering labels, or to how long `kubestore` keeps them, changes when a crash loop
resolves. Only `crash_loop` reports recoveries; an integration that reports none gets the plain
rule.
