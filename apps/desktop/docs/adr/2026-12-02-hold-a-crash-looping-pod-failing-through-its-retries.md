---
title: Hold a crash-looping pod failing through its retries
date: 2026-12-02
scope: sidecar
status: Accepted
---

# Hold a crash-looping pod failing through its retries

## Context

The [object status ADR](2026-12-01-judge-each-objects-status-in-the-sidecar.md) judges a Pod by
its body alone, and left one case open
([#1855](https://github.com/kubetail-org/kubetail/issues/1855)): a crash-looping pod reads
`NotReady` (pending) while a retry runs, or `Running` (ok) with no readiness probe, so its
verdict leaves `failing` on each retry and its first sight starts again with each crash. A
retry can also read `Init:N/M` for an init container, or whatever another container labels the
pod with.

The kubelet (v1.35) decides what a body can show:

- It restarts a container at once after its first crash, and after a crash that ends a run of
  more than ten minutes. Any other crash waits out a back-off, measured from the crashed run's
  `finishedAt`, of at least ten seconds. So a backed-off restart starts at least ten seconds
  after the last run finished, by the kubelet's clock, and an immediate one a second or two
  after.
- It forgets a container's back-off ten minutes after its last restart, whatever the back-off
  cap (`crashLoopBackOff.HasExpiredFunc`).
- It reports `CrashLoopBackOff` only while a back-off refuses a start.
- A `ContainerStatusUnknown` last state carries no times.

## Decision

**This replaces that ADR's open crash-loop case, and the Pod row of its verdict table gains one
rule: a pod in a crash loop is failing.** The rest of that ADR stands.

**A loop is read from the body alone, on the kubelet's clock alone** (`kubestore/crashloop.go`).
A container, init or regular, is in a crash loop when it waits with reason `CrashLoopBackOff`,
or when it runs a retry: its `state.running.startedAt` is at least ten seconds after its
`lastState.terminated.finishedAt`, and that last run lasted under ten minutes. A time missing,
zero or unparseable, or a last run that ends before it starts, makes no retry.

**A pod with such a container is held failing, whatever its reason**, keeping the reason as
kubectl prints it. A container backing off holds with no deadline: its next write always comes.
Otherwise the hold ends ten minutes past the latest retry's start, capped at ten minutes past
the write by the cache's clock, for a kubelet clock running ahead; a deadline already passed is
no hold. The pod row carries it as `status_held_until`. A pod in phase `Succeeded` or `Failed`,
and one being deleted, show no loop: their containers' states are what they last were. Every
write reads the hold afresh from its body: no history, container ID or restart count is read.

**The janitor ends a hold by time alone.** On every wake, and on a timer set to the earliest
deadline, it releases the holds that have ended, so a recovered pod with no probe, which writes
nothing more, is released on time. It does so before its trims, which can take long, so a
deadline waits on them only when it passes during them. Released, the pod takes the status its
body gives with no hold, first seen then. A release that changes the verdict or the cluster's
time takes a write position of its own, so the Overview and every watch read it. The janitor releases a batch to a transaction, so a cache reopened with
many holds ended does not keep the writer. Nothing in `kubesync` takes part.

**A write that finds its pod's hold ended releases it first**, so it reads the same whether or
not the janitor got there before it. A write whose body holds the pod is a full write, an
unchanged body included: a release may have ended a hold the body still warrants, as one a
capped deadline cut short does.

**A release is a guess, so the row remembers the loop.** `status_loop_first_seen_at` is the first
sight of the loop the pod is in, or last left; `status_loop_left_at` is when it left that loop,
NULL while it is in it: the write that showed none, or the hold's end, however late the release.
A write that shows a loop within ten minutes of leaving one takes that loop's first sight back.
One that shows a loop later, or with none remembered, starts a new loop at the first sight the
verdict gives, so a pod already failing keeps its own.

A reading the hold made `failing` carries no `status_cluster_at`. The time on a `NotReady` is
when the pod stopped being ready, which can be hours before its first crash, and the dashboard
would date the failure there. The release reads the stored body again, so it leaves the status
a write of that body would.

## Alternatives considered

- **Find a retry in the container history, and end a hold on a proof that the pod sync is
  current.** Each proof failed a case: a frame still decoding behind the one applied, a stream
  that bookmarks once. A relist that saw a retry and not the back-off before it found none.
  Telling a run by its container ID failed both ways: a run that reported its ID late read as
  two, and two runs with no ID read as one.
- **Judge the hold at read time.** The Overview counts pods off the verdict index, and a watch
  needs a write position to be sent the change.
- **Judge by the last run's length alone.** It holds a pod that crashed once at start-up.

## Consequences

These limits are accepted:

- A kubelet time meets the cache's clock in this one place. A skew of S ends a hold S early, a
  moment of `ok` whose first sight a return to the loop restores, or up to S late, never more
  than ten minutes past the pod's last write.
- An outage, a sleep or a closed app that outlasts a retry's deadline by more than ten minutes
  loses that pod's first sight.
- In the instant between a crash and its back-off, a pod can leave `failing` when its reading
  then is another container's or `Completed`; the first sight survives it.
- A node whose back-off cap is under ten seconds, or with `ReduceDefaultCrashLoopBackOffDecay`
  on, gets no hold on its short back-offs.
- A young pod on a rebooted node, or one whose restart waited on a slow image pull, can be held
  up to ten minutes.
- The span is timed on the wall clock.

## Revisit when

- The kubelet's ten-minute back-off reset or its initial ten-second back-off changes.
- `ReduceDefaultCrashLoopBackOffDecay` becomes the default.
- The Pod status reports a restart's back-off itself.
