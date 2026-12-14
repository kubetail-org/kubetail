---
title: A Pod recovering from a crash loop is the crash loop's
date: 2026-12-07
scope: local-server
status: Accepted
amended_by: [Judge a crash loop's retry in the monitor, from the last run's times the cache stores](2026-12-08-judge-a-crash-loops-retry-in-the-monitor-from-the-last-runs-times.md)
---

# A Pod recovering from a crash loop is the crash loop's

## Context

[Read a crash loop's retry as recovering until it proves itself](2026-12-07-read-a-crash-loops-retry-as-recovering.md)
made a Pod reading `Recovering · Starting`, or `Init:Recovering · Starting`, one of the Pods a
Pod signal holds, so that one crash loop opens one incident. An init container's retry keeps its
Pod in phase `Pending`, and its regular containers wait in `PodInitializing`, which no container
signal matches. So `pod_pending` took the Pod as a candidate while it read
`Init:Recovering · Starting` (`failing`) and `Init:Recovering · Running` (`pending`), and the
crash loop opened a second incident.

## Decision

This replaces the earlier ADR's rule for which recovering Pods a Pod signal holds.

**A Pod reading `Recovering · Starting`, `Init:Recovering · Starting` or
`Init:Recovering · Running` is the crash loop's.** `recoveringPods`
(`monitor/kubesignals/statements.go`) names the three. `pendingCandidates` leaves out every Pod
of `recoveringPods`, so `pod_pending` never reports one, and the Pod signals hold them, so
neither `failing` nor the workload signals report their owners.

`TestARecoveringPodIsTheCrashLoops` holds it.

## Alternatives considered

- **Leave `Init:Recovering · Running` out of the held Pods.** Its Pod is not ready, so its
  workload reports `replicas_unavailable` for the ten minutes the retry reads it: a second
  incident for the same crash loop.

## Consequences

An init container that keeps crashing opens one incident, `crash_loop`, whose windows carry it
across each retry. A retry that holds keeps its Pod and workload quiet for up to ten minutes
after it is proven, as long as `Init:Recovering · Running` lasts.

The monitor names the status reader's recovering labels. A change to them changes
`recoveringPods`.
