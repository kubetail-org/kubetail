---
title: Open a monitor incident for an object that stays pending too long
date: 2026-12-07
scope: local-server
status: Accepted
---

# Open a monitor incident for an object that stays pending too long

## Context

The status reader (`kubestore/objectstatus.go`) judges `pending` an object on its way to a settled
state, and the dashboard draws it amber. Most objects leave `pending` in seconds. Some never do: a
claim naming a storage class the cluster lacks, a Namespace held by a finalizer, a Pod being deleted
on a Node that has gone, an APIService whose `Available` condition stays `Unknown`. The monitor's one
"pending too long" signal was `pod_pending`, for Pods in phase `Pending`, so these stayed amber and
opened nothing ([#2098](https://github.com/kubetail-org/kubetail/issues/2098)).

[Open a monitor incident for a failing object no signal covers](2026-12-07-open-a-monitor-incident-for-a-failing-object-no-signal-covers.md)
added the catch-all for `failing`. This ADR is the same idea for `pending`, and adds `pending` to
the table of [A monitor signal reports an object only under an agreeing status verdict](2026-12-07-a-monitor-signal-reports-an-object-only-under-an-agreeing-status-verdict.md).

## Decision

**A second catch-all, built as the first.** `kubernetes.pending` ("Pending") reports each covered
object whose `status_verdict` is `pending`, its status label as the detail's `reason`, so an
incident reads "Pending: `Terminating`". `stmtPending` and `stmtFailing` (`statements.go`) are one
statement shape, `catchAll`, each over its own verdict and filter; `bindCatchAll` (`reading.go`)
binds both. The subject climbs to the top owner through `ownerWalk`; a standalone object is its own.

**Each object waits out fifteen minutes on its own** (`pendingFor`): it counts once the cache has
seen it pending that long, by `status_first_seen_at`, the cache's clock, as the failing signal's
hour is. A claim that binds in seconds, a rollout of minutes and a delete with a 30-second grace
period all finish well inside it. It stays above `kubestore`'s `recoveringFor` (ten minutes). The
wait is per object, not per subject: the core's window keeps counting while a subject is absent
from a reading, until its resolve-after window (five minutes) ends it, so Pods under one
Deployment that each take three minutes to delete, one after another, would add up to any window
the core keeps. Measured per object, none of them is ever reported.

**Then the core opens after two minutes** (`OpenAfter`), as `failing` does: the object has already
proved itself stuck, and the window only confirms it across readings.

**An object's wait counts from the cache's first sight of its delete** (`deletion_first_seen_at`, a
`kubestore` column on the cache's clock), whatever its kind and label: one being deleted counts only
once the cache has seen it deleting for `pendingFor`, an APIService included, whose label never
reads its deletion. `status_first_seen_at` restarts when the
verdict changes, never when the label does, so a Pod `Pending` for twenty minutes and then deleted,
or a claim unused for days and then deleted, reads `Terminating` with the older first sight. The
`deletionTimestamp` (`status_cluster_at`) is the cluster's clock, which skews from the cache's.

**The covered kinds are a named list** (`pendingKinds`): PersistentVolumeClaim, PersistentVolume,
Namespace, Pod, Job and APIService. A Pod counts only while it reads `Terminating`; the Pod signals
own its other `pending` states, and the crash loop its retry. Workloads are left out: a
Deployment, StatefulSet or DaemonSet that is `Progressing` is the workload signals'.
CertificateSigningRequest is left out: a cluster that bootstraps kubelet serving certificates with
no approver (kubeadm's `serverTLSBootstrap`) keeps such requests pending for good, so it would
alert where nothing is wrong.

**A `Pending` claim is left out.** A claim whose storage class binds on first use
(`WaitForFirstConsumer`) stays `Pending` until a Pod uses it, which may be never, and is no
failure. A claim that cannot bind matters once a Pod waits for it, and that Pod stays in phase
`Pending`, which `pod_pending` reports on the Pod's top owner after five minutes, adding up its
time across the Pods a controller replaces. So the claim row of #2098's table opens a `pod_pending`
incident on the consumer, not an incident on the claim. A claim being deleted is still covered.

**Nothing is reported twice.** The statement skips every object whose owner chain reaches what
another signal of the reading reports, as the failing signal does, and only for the signals judged
in that reading. It also skips a Pod on a Node that `node_not_ready` reports: a Node that stops
answering leaves its Pods `Terminating` once they are evicted, and the failure is the Node's. An
unscheduled Pod is on no Node, so it is never skipped so.

Every row of #2098's table opens an incident after the window, but the CertificateSigningRequest,
left out above; the claim's is `pod_pending`'s. The tests in `statements_test.go` pin a fixture of
each, that each object reported holds `pending`, that no subject is reported by two signals, the
wait, an object's wait from its delete on the cache's clock for a Pod, a claim, a volume, a Job and
an APIService, an object deleting with no first sight of it, Pods deleted in turn under one
Deployment, the kinds left out, a Pending claim a Pod waits for, an unscheduled Pod beside a Node
not ready, a recovering Pod, and a Pending Pod that is deleted.

## Alternatives considered

- **A fifteen-minute core window over a short per-object floor.** The core's window is per
  subject, so objects that each pass the floor, one after another, add up to it.
- **Track each object in the integration's memory.** It is state no integration keeps, lost on a
  restart, where the cache already keeps a first sight per object.
- **Measure a Pod's wait from its `deletionTimestamp`.** It is the cluster's clock: one behind the
  cache's lets a Pod long `Pending` count the moment it is deleted.
- **Report a Pending claim whatever names it.** Every unused claim of a `WaitForFirstConsumer`
  class would open an incident.
- **Report a Pending claim a running Pod names.** It is a second incident for what `pod_pending`
  reports sooner, and it needs when the claim first gained a consumer, which the cache does not
  keep: a consumer's own first sight restarts with each Pod a controller replaces, and a finished
  Pod or a paused Pod kind each need a rule.
- **A first sight per label, beside the verdict's.** The one move between pending labels that
  matters is into `Terminating`, which the deletion's first sight records, and a label that carries
  a reason, as an APIService's does, would restart the wait each time the reason changed.
- **Every kind with a status reader.** A new reader would start alerting unasked, and
  CertificateSigningRequest would alert on clusters that bootstrap serving certificates with no
  approver.

## Consequences

The dashboard's amber and the monitor agree for the covered kinds, a quarter of an hour late.

- A stuck object opens an incident some seventeen minutes after the cache first saw it stuck,
  though it may have been stuck for days. A cache kept across a restart keeps its first sights, so
  an object it has watched that long opens two minutes into monitoring.
- A claim deleted while a Pod uses it reads `Terminating` until the Pod goes, and opens an incident
  if the Pod outlives the window.
- A claim that cannot bind opens no incident of its own. With a Pod waiting, the incident is
  `pod_pending`'s on the Pod's owner, and names the claim only if the scheduler's message does.
  With no Pod, as a claim of an `Immediate` class the cluster lacks, nothing opens.
- An object reported as pending and then deleted leaves the readings for the window, so its
  incident resolves after five minutes and reopens, reading `Terminating`, if the delete is stuck.
- A Pod whose grace period is longer than the window reads `Terminating` that long and opens an
  incident.
- A Job's `SuccessCriteriaMet` lasts as long as its Pods' grace period. One past fifteen minutes
  opens an incident.
- A Pod stuck `Terminating` under a Job the failing signal reports opens a second incident on the
  same subject. The pending signal does not defer to the failing one.
- A pending object under a subject another signal reports raises no incident of its own while
  that signal holds.

## Revisit when

A kind left out proves worth an alert (CertificateSigningRequest on clusters with an approver), or
a pending state needs a wait of its own, or a claim that cannot bind needs an incident of its own.
Telling a class that binds on first use from one that does not needs the StorageClass.
