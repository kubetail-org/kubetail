---
title: Open a monitor incident for a failing object no signal covers
date: 2026-12-07
scope: local-server
status: Accepted
amended_by: [Read a crash loop's retry as recovering until it proves itself](2026-12-07-read-a-crash-loops-retry-as-recovering.md)
---

# Open a monitor incident for a failing object no signal covers

## Context

The dashboard could show an object as `failing` while the monitor opened no incident for it
([#2097](https://github.com/kubetail-org/kubetail/issues/2097)). The monitor
(`monitor/kubesignals`) knew six signals: crash loop, image pull failing, Pod pending, Node not
ready, replicas unavailable and rollout stalled. The status reader (`kubestore/objectstatus.go`,
`podstatus.go`) judges many more states `failing`: a Pod that exited with `Error` and is not
restarted, one `OOMKilled` under `restartPolicy: Never`, one `Evicted`, a Job that used up its
retries, a claim whose volume is `Lost`, a ReplicaSet held by a quota, an APIService
`Unavailable (MissingEndpoints)`. None raised an alert.

[A monitor signal reports an object only under an agreeing status verdict](2026-12-07-a-monitor-signal-reports-an-object-only-under-an-agreeing-status-verdict.md)
made sure the monitor never alerts on what the dashboard shows as fine, and rejected opening an
incident from the verdict alone because it decides how many alerts a user gets. This ADR is that
decision, and adds `failing` to that ADR's table of signals and verdicts.

## Decision

**One catch-all signal, beside the six.** `kubernetes.failing` ("Failing") reports each covered
object whose `status_verdict` is `failing`, its status label as the detail's `reason`, so an
incident reads "Failing: `OOMKilled`" or "Failing: `Lost`". It reads the verdict the dashboard
draws, so the two cannot disagree. The detail also names the object (`kind`, `namespace`,
`name`) nearest the subject, and `objects` counts the failing objects under it.

**Nothing is reported twice.** `stmtFailing` (`statements.go`) skips every object whose owner
chain, the object itself included, reaches what another signal reports. That set is built from
the other statements' own predicates, which they share: `heldPods` (the Pods the crash loop,
image pull and Pod pending statements report, which `stmtWorkloads` also reads) and their top
owners, `shortWorkloads` (the workloads the two workload signals judge) and `notReadyNodes`
(`stmtNodeNotReady`'s). A Pod in `CrashLoopBackOff` stays one "Crash loop" incident; a
ReplicaSet held by a quota under a Deployment short of replicas stays "Replicas unavailable" on
the Deployment; a static Pod that failed on a Node not ready stays "Node not ready".

**A finished failure is reported for one hour.** A Pod in phase `Failed`, or a Job whose
`Failed` condition holds (its label `Failed`), is reported only while the cache first saw it
failing (`status_first_seen_at`) within `finishedFor` (one hour) of the reading. The reading
binds the cut-off, measured on the integration's wall clock, which is the cache's. A CronJob
`nightly-backup` that fails at 02:00 keeps its failed Job by default after the 03:00 run
succeeds; its incident closes after the hour instead of staying open for days. Every other
failure is reported for as long as it fails: an APIService down for two days holds an open
incident for two days.

**A Failed Pod a Job controls is never reported.** It is one try of the Job's. A Job whose first
Pod failed and whose retry succeeded reads `Complete`, and its Failed Pod raises nothing; a Job
that used up its retries is reported itself.

**Subjects climb to the top owner,** through the same `ownerWalk` as the Pod signals. A failed
Job under `nightly-backup` is one incident on the CronJob, whatever the number of its `Error` Pods. A standalone
object is its own subject: a `Lost` claim `data-db-0` gets an incident on that claim.

**A named list of kinds** (`failingKinds` in `reading.go`): Pod, Job, ReplicaSet, Deployment,
PersistentVolumeClaim, PersistentVolume and APIService. These failures break a workload or the
cluster's API. CertificateSigningRequest, ComponentStatus, VolumeAttachment, ResourceClaim and
ServiceCIDR are left out: a denied certificate request is someone's choice, and ComponentStatus is
deprecated and reads `Unhealthy` on managed clusters such as GKE and EKS when nothing is wrong; the
other three wait until one proves worth an alert. A new status reader does not start alerting by
accident.

**A covered kind that is out for good is left out of the reading,** so it never silences the
others: one the user paused, the cluster refuses (`Forbidden`, `Unauthorized`) or no discovery
lists. A covered kind still catching up (syncing, stale, failed for another reason, unanswered)
leaves the signal unknown with its code. The signal needs no other kind to be judged, and the six
are judged as before.

**It opens after two minutes,** as crash loop and image pull do, and takes their resolve-after
window and severity. A `failing` verdict is already settled, unlike `pending`; two minutes skips a Pod that
reads `Error` for a few seconds between restarts before `CrashLoopBackOff`.

Every row of #2097's table opens an incident, a ReplicaSet held by a quota under a Deployment
short of replicas as "Replicas unavailable" on the Deployment. The tests in `statements_test.go`
pin a fixture of each, that each object reported holds `failing`, that no subject is reported by
two signals, the hour, the roll-up of a failed Job, and a retried Job's Failed Pod.

## Alternatives considered

- **A signal per failure** (`kubernetes.oom_killed`, `kubernetes.job_failed`), each with its own
  details and window. Each is new SQL, and the list would always trail the status reader.
- **Every kind with a status reader.** A new reader would start alerting unasked, and the kinds
  left out above alert for states no one needs to be woken for.
- **Skip only the object another signal reports, not its owner chain.** A ReplicaSet held by a
  quota would open "Failing" on the Deployment beside the Deployment's "Replicas unavailable" for
  the same failure. The chain also folds a second failure under a reported subject into that
  subject's incident; the workload signals already skip a workload whose Pods hold a Pod signal.
- **Leave finished failures out, or report only those that turned `failing` recently, whatever
  their kind.** Leaving them out misses a failed backup. A recency cut on every failure would
  close the incident of an APIService that is still down.
- **Require every covered kind to watch.** On a cluster that refuses APIServices, the signal would
  never be judged.

## Consequences

The dashboard and the monitor agree in both directions for the covered kinds. The baseline still
keeps old failures quiet: forty old `Error` Pods present when monitoring starts raise no alert.

- A finished failure's incident ends `resolved` when its hour is up, although nothing was fixed.
- The hour counts from the cache's first write showing the failure, so a finished failure written
  anew, as when its kind is cleared and listed again, is reported for another hour.
- A covered kind paused or refused mid-run drops out of the reading, and its open incidents
  resolve.
- A second failure under a subject another signal reports, such as an evicted Pod of a
  StatefulSet whose other Pod crash-loops, raises no incident of its own while that signal holds.
- A crash loop hidden behind another container's `ContainerCreating` reads `pending`, and neither
  `crash_loop` nor `failing` reports it.

## Revisit when

A failure needs details of its own (the memory limit for `OOMKilled`), and is split out of the
catch-all; or a kind left out proves worth an alert.
