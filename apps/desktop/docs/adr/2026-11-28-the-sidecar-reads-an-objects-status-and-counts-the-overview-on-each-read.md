---
title: Read an object's status when it is stored, and count the overview on each read
date: 2026-11-28
scope: cross-cutting
status: Accepted
---

# Read an object's status when it is stored, and count the overview on each read

## Context

The dashboard's Overview showed about twenty numbers and nine rows. To compute them, the webview
downloaded every pod, node, workload and event in the cache through eight watches, so the page
slowed as the cluster grew. The sidecar already held all of it in the cache's SQLite file.

A pod's status (`Running`, `CrashLoopBackOff`, `Init:1/2`, `Terminating`) was worked out twice:
fully in the webview (`podStatus`, a port of kubectl's `printPod`) and roughly in the sidecar's
`status_summary`. Counting in SQL needs the full reading in the store.

## Decision

**The sidecar reads a pod's status when it stores the pod.** `kubestore`'s `podStatus` is the port
of `printPod`, and `projectObject` writes its label to `status_summary`, its tone to
`status_tone`, when the status began to `status_since` and the pod's phase to `phase`. The Pods
table draws `ClusterCachedDataObject.status`, and the Overview's tiles and rows read the same
columns, so all three agree. Nodes and the other kinds keep their columns as they were.

**The overview is counted again on each read, with no kept counters.**
`Store.GetOverviewByNamespace` runs the overview's statements in one read transaction.
`clusterCachedDataOverviewStateWatch` serves it as a state watch: one `sharedStateWatch` loop per
cache and namespace, bound to the store as a cached-data watch is, reading at once on a join, on
a change after a quiet spell, and every 30 seconds. A change that follows a recount waits until
500 ms, or five times that recount's duration, after it began.

## Alternatives considered

- **Keep the status in the webview and send the bodies.** The page would still download every
  pod, which is the cost being removed.
- **Keep counts up to date with triggers on `objects` and `events`.** A read would be O(1), but
  every object write would pay for it, and the per-namespace and per-tone counts would need a
  table of their own kept exact through relists and clears. On 10,000 pods the full count takes
  about 8 ms, and the spacing bounds what recounting costs on a larger cluster.
- **A recount per subscriber.** Two windows on one cache would do the work twice.

## Consequences

- `status_summary` for a pod now reads as `kubectl get pods` prints it, which `status_history` and
  KubeQuery's `objects.status` show too.
- The recount's cost grows with the cache: about 85 ms at 100,000 pods across every namespace.
  The spacing keeps recounting to a fifth of a core, so the page updates more slowly rather than
  the sidecar filling a core.
- Changing how a pod's status is read changes stored rows, and takes a relist to reach the
  pods already stored.

## Revisit when

The 100,000-pod benchmark, or a user's cluster, shows the recount delaying the page past what the
spacing allows; counts kept by triggers are then the next step.
