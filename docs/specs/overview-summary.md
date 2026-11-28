# Serve the Dashboard Overview from one sidecar read

Answers [#1674](https://github.com/kubetail-org/kubetail/issues/1674).

## The problem

The Overview page shows about twenty numbers and nine rows. To compute them, the webview
downloads every pod, node, workload and event in the cluster, through eight watches. The
bigger the cluster, the slower the page.

The sidecar already stores this data in SQLite. It can count much faster than the webview
can download.

## What this builds

1. **One new read.** The sidecar computes the Overview's numbers and rows in SQL and sends
   them as one small value. The page uses it in place of the eight watches. The page looks
   the same as before.
2. **One definition of a pod's status.** Today the webview works out a pod's status
   (`Running`, `CrashLoopBackOff`, `Terminating`…) and the sidecar has a rougher version of
   its own. The sidecar's version becomes the full one, and the webview's copy is deleted.
   The tiles, the *Needs attention* rows and the Pods table then always agree.

## Answers to the issue's questions

1. **Who works out a pod's status?** The sidecar, when it stores the pod. The Pods table
   shows what the sidecar sends.
2. **Is this the per-object health verdict from the TODO?** It is the first part: pods only.
   Nodes are left out because the Overview only needs to know how many are Ready, which the
   store already holds. Other kinds, the per-kind problem count and the sidebar badges stay
   in the TODO.
3. **What kind of read is it?** A state watch. Every frame is the whole value. The sidecar
   computes it again each time, with no counters kept by triggers.
4. **How do two windows avoid doing the work twice?** Subscribers to the same cache and
   namespace share one computation.
5. **What does it cost?** About 8 ms on a store of 10,000 pods. It needs one new index and
   two new columns on `owner_refs`.

## The read

Its contract is a **state watch**: family State, kind value. There is no Get beside it,
because the watch sends the whole value first and nothing needs to read it only once.

Its name on each surface:

| Surface | Name |
| --- | --- |
| GraphQL | `clusterCachedDataOverviewStateWatch(id: ClusterID!, cacheID: ObjectID!, namespace: String! = ""): ClusterCachedDataOverview!` |
| Go, the service | `CachedData().WatchOverviewStateByNamespace(ctx, clusterID, cacheID, namespace) (*Stream[ClusterCachedDataOverview], error)` |
| Go, the store | `Store.GetOverviewByNamespace(ctx, namespace, now) (Overview, error)` |
| Webview | operation `ClusterCachedDataOverviewStateWatch`, hook `useClusterCachedDataOverviewStateWatch`, in `src/lib/cluster-cached-data-overview.ts` |

- An empty `namespace` means every namespace, as in `clusterCachedDataKindCollectionWatch`.
- The field's description opens *A state watch of one cache's overview*.
- The webview folds the subscription with `stateWatchReducer`.
- The Overview page is the hook's only consumer, so the subscription is shared. If a second
  consumer that can mount late is ever added, the subscription moves into a provider.

### What the value holds

```graphql
type ClusterCachedDataOverview {
  "False when the pair names no live cache. Every other field is then empty."
  exists: Boolean!
  "The cache and namespace this value was read for."
  cacheID: ObjectID!
  namespace: String!
  "The sidecar's clock when the value was read."
  asOf: Time!

  nodes: ClusterCachedDataOverviewNodes!       # total, ready
  pods: ClusterCachedDataOverviewPods!         # total, running, failing, pending
  "The first few problem pods."
  problemPods: [ClusterCachedDataOverviewPod!]!
  "Every namespace in scope."
  namespaces: [ClusterCachedDataOverviewNamespace!]!   # name, workloads, pods
  "How many Warning events were seen in the last hour."
  warningCount: Int!
  "The newest few of them."
  warnings: [ClusterCachedDataOverviewWarning!]!
}

type ClusterCachedDataOverviewPod {
  uid: String!
  name: String!
  namespace: String!
  "The workload that owns the pod. Empty when it has none."
  ownerKind: String!
  ownerName: String!
  status: ClusterCachedDataObjectStatus!
  "When the problem began. Null when the pod carries no time."
  since: Time
}

type ClusterCachedDataOverviewWarning {
  uid: String!
  reason: String!
  involvedKind: String!
  involvedNamespace: String!
  involvedName: String!
  lastSeen: Time
}

"An object's status as its kind's table draws it."
type ClusterCachedDataObjectStatus {
  label: String!
  tone: ClusterCachedDataObjectStatusTone!
}

enum ClusterCachedDataObjectStatusTone { Ok Pending Failing }
```

`ClusterCachedDataObject` also gains `status: ClusterCachedDataObjectStatus`. The Pods table
reads it. It is null for every kind but pods.

`problemPods` and `warnings` hold at most 3 rows each, the number the cards show today. The
limit is a sidecar constant, `overviewRowLimit`.

The cards' counts and links stay as they are today, so they read the totals, never the
length of a capped list:

| Shown | Reads |
| --- | --- |
| *Needs attention* header count | `pods.failing + pods.pending` |
| *Open Pods* link | shown when `pods.failing + pods.pending` is more than the rows given |
| Warnings tile, and *Recent warnings* header (`Last hour · n`) | `warningCount` |
| *Open Events* link | always shown |

### How each number is defined

These are the rules `src/lib/overview.ts` applies today. Nothing changes for the user.

- **Nodes.** All nodes, whatever the namespace, because nodes belong to no namespace.
  `ready` is how many are Ready.
- **Pods.** Pods in the namespace scope, leaving out finished ones (phase `Succeeded`).
  `running` counts the healthy ones. A problem pod is one that is failing or pending.
- **`since`.** When the pod last changed its Ready condition. If it has none, when the pod
  started. If it has none, when it was created.
- **A namespace's `pods`.** Every pod in it, finished ones included.
- **A namespace's `workloads`.** Its Deployments, StatefulSets, DaemonSets and CronJobs, plus
  the Jobs that no CronJob created.
- **Warnings.** Warning events about objects in scope, last seen within the hour before
  `asOf`. Each event counts once, whatever its `count` field says. An event dated in the
  future counts, to allow for clock skew. An event with no `lastSeen` does not.
- **A problem pod's owner.** The kind and name of the pod's controller. A pod of a Deployment
  is owned by a ReplicaSet named `<deployment>-<hash>`; it shows the Deployment. This is the
  rule `ownerOf` (`src/lib/object-owner.ts`) applies for the Pods table.

### How each list is ordered

Every order has a final tie-breaker, so the three rows kept are the same on every read.

- **Problem pods:** failing before pending. Then the longest-standing first, with pods that
  have no `since` last. Then by namespace, then by name.
- **Warnings:** newest first. Then by uid, descending.
- **Namespaces:** most pods first. Then by name, in byte order.

### When frames are sent

- **The first frame is sent at once.**
- **A new frame is sent when the cache changes.** The store tells the watch at once. It says
  only that something changed, so the sidecar counts everything again.
- **Recounts are spaced out.** After a quiet spell, a change is counted at once. A change that
  follows closely waits: the next change-triggered recount begins no sooner than 500 ms
  (`overviewMinInterval`) after the last recount began, or five times that recount's
  duration, whichever is longer. A write that arrives during the wait is in that next
  recount. A burst of writes then costs one recount, and recounting for changes takes at
  most a fifth of one core per loop, on a cluster of any size. There is one loop per cache and
  namespace in use, and a subscriber joining a loop adds one read of its own.
- **How fresh the page is.** A change reaches the page within one spacing plus one recount.
  That is under 1 second while a recount takes under about 165 ms, and longer on a larger
  cluster.
- **A new frame is sent every 30 seconds** (`overviewCadence`) even if nothing changed. This
  is what moves the "last hour" of warnings forward.
- **If the pair names no live cache**, the watch sends one value with `exists` false and
  then stays open and silent until the subscriber leaves (`sendAbsent`), as
  `clusterCacheStatsStateWatch` does. The stream does not end, so the webview does not
  reconnect in a loop. The value carries the `cacheID` and `namespace` that were asked for.
- **If the cache has no file yet**, it is empty: the first value has zero counts. The sidecar
  waits for the file to open and reads it as soon as it does.
- **If the cache is cleared**, the stream ends without an error. The webview reconnects and
  gets the new file's value. This is what the other cached-data watches do.
- **The value describes the cache, not the cluster.** While the cache is still syncing, the
  page keeps its *Still syncing* note, read from `cacheCatchingUp` as today.

Both intervals are fields of `deps`, so tests can shorten them.

## How the sidecar builds it

### Reading the store

`GetOverviewByNamespace` runs every query in one read transaction, so all the numbers
describe the same moment. Its statements are prepared ones in `statements.go`, as `KindsIn`'s
are. This path has no row or byte limit, so a long list of namespaces is never cut short.

### Listening for changes

The watch must not miss a write. It does what the cached-data watches already do (`bind` and
`awaitOpen` in `cacheddatawatch.go`):

1. Claim the store's file.
2. Start listening for its changes.
3. Then read.

A write that lands between steps 2 and 3 causes one extra read, never a missed one. If there
is no file yet, the watch waits for `ListenForCacheOpenChanges` and then runs the same three
steps.

`bind` and `awaitOpen` are methods of `cachedDataWatchSpec` today. They become plain
functions so the overview can call them too.

### Sharing one computation

`sharedStateWatch` already lets many subscribers share one loop: the first subscriber starts
it and the last one stops it. Today it only reads on a timer. This spec lets a loop also
hold a store binding, so that it reads when the store changes.

The service keeps one loop per `(cacheID, namespace)`, in a map under a mutex. An entry is
removed when its last subscriber leaves.

- Two windows on the same cache and namespace share one loop.
- A subscriber that joins a running loop triggers a fresh read at once. The spacing between
  recounts does not delay it.
- While the loop waits for a file to open, a new subscriber gets the empty value at once.
- When the cache is cleared, the loop ends for all its subscribers.

## Changes to the store

`desktop/v0.1.0` has not shipped, so these changes edit `0001_init.sql` and its checksum in
`shippedMigrations`. If it ships first, they become migration `0002`, and this spec must then
say how pods already stored get their new columns.

### New columns on `objects`

All three are nullable and filled only for `v1` Pods, by `projectObject`.

| Column | Holds |
| --- | --- |
| `status_tone` | `ok`, `pending` or `failing` |
| `status_since` | When the status began, in milliseconds |
| `phase` | The pod's `status.phase` |

`phase` is needed to leave finished pods out of the counts. The status label alone cannot
tell: a running pod can read `Completed`.

A pod with no status yet has no tone and is left out of the counts, as it is today.

### A pod's `status_summary` changes

`statusPod` becomes a Go port of the webview's `podStatus` (`src/lib/pod-status.ts`), which
reads a pod as `kubectl get pods` does. `status_summary` then holds that label.

Two other readers of the column see the change. `status_history` and KubeQuery's
`objects.status` will show `Terminating`, `Init:1/2` and `NotReady` where they showed the
phase.

### New columns on `owner_refs`

`owner_refs` gains `owner_kind` and `owner_name`, both `TEXT NOT NULL`. They are copied from
the object's `ownerReferences` when it is stored.

Today the table holds only the owner's uid. To learn the owner's kind, a query must find the
owner's own row, which fails when the cache does not hold that kind. With the new columns:

- **A standalone Job** is a Job with no owner of kind `CronJob`. It does not matter whether
  the CronJob is in the cache.
- **A problem pod's owner** is read from its controller's row, with the pod's
  `pod-template-hash` label from `labels`. `GetOverviewByNamespace` applies `ownerOf`'s rule
  to them in Go.

### New index

```sql
CREATE INDEX objects_kind_tone
    ON objects(api_version, kind, status_tone, namespace, status_since, phase)
    WHERE status_tone IS NOT NULL;
```

It serves the pod counts and the problem pods.

### Cost

The queries were prototyped against the schema with the new `objects` columns and index. The
store held 10,000 pods in 50 namespaces, 9,000 workloads and 50,000 events. All the queries
together took about 8 ms.

Two limits of that measurement:

- It ran in SQLite's C build, in memory. The sidecar uses `modernc.org/sqlite` on a file.
- The Job query still joined `objects` to find the owner's kind. `owner_kind` removes that
  join.

Task 1 repeats the measurement in the sidecar.

The cost grows in a straight line with the number of objects. The same prototype took about
150 ms at 100,000 pods and about 400 ms at 500,000, with every namespace in scope. Under one
namespace it stayed under 20 ms at every size. So on a very large cluster the first frame
can take longer than 200 ms, and the spacing above slows the updates rather than letting
the recounts fill a core. Counts kept up to date by triggers would remove most of that
cost. They are left for later, because they add work to every object write.

| Query | Index it uses |
| --- | --- |
| Node counts | `objects_kind_ready`, without reading rows |
| Pod counts by tone | `objects_kind_tone`, without reading rows. Under a namespace: `objects_ns_kind`, over that namespace's pods |
| Problem pods | `objects_kind_tone`, then a sort of that tone's pods in scope. `owner_refs` and `labels` by primary key for the three rows kept |
| Pods per namespace | `objects_kind_ns_name`, without reading rows |
| Workloads per namespace | `objects_kind_ns_name`, without reading rows |
| Standalone Jobs | `objects_kind_ns_name` over Jobs, then `owner_refs` by primary key |
| Warnings, every namespace | `events_last_seen`, over the last hour |
| Warnings, one namespace | `events_involved_ns`, over that namespace's events |

The warning queries read each event's row to check its `type`. That took under 1.2 ms on
50,000 events, so no index on `type` is added.

## Tasks

In build order. Each starts Planned.

1. **Store.**
   - Port `podStatus` to Go. Test it with a table of pod bodies: every case in
     `pod-status.test.ts`, plus init containers, a restartable init container, a stale
     `Completed`, `Terminating` and `NodeLost`.
   - Add the `objects` and `owner_refs` columns and the index.
   - Add `GetOverviewByNamespace` and its statements.
   - Add a query-plan test per statement, like
     `TestTheNamespacedKindCountsAreServedByIndexes`.
   - Add a benchmark on a seeded file, at 10,000 pods and at 100,000.
2. **Service.**
   - Make `bind` and `awaitOpen` plain functions.
   - Let a `sharedStateWatch` loop hold a store binding and read on a change.
   - Add the map of loops and `WatchOverviewStateByNamespace`.
   - Add `status` to `ClusterCachedDataObject`.
3. **GraphQL.** Add the schema, run `make generate-desktop`, write the resolvers.
4. **Overview page.**
   - Add the hook. It drops a value whose `cacheID` or `namespace` is not the one it
     subscribed to.
   - The hook is paused while the cluster has no active cache, as the other cached-data
     hooks are. On a value with `exists` false it reports no cache, and the page shows its
     *No synced cache* message. It subscribes again when the active cache or the namespace
     changes.
   - `useOverview` reads the hook and mounts no object or event watch. Its `useNow` is
     removed.
   - `ProblemPod` holds the row's fields in place of the whole object. `podOwnerLine` draws
     the kind and name it is given.
   - `OverviewCard` takes the total beside its rows, and shows its link when the total is
     more than the rows or the link is `always`. Its own `ROW_LIMIT` is removed.
5. **Pods table.** Its status column reads `object.status`. Delete `podReason`, `podStatus`
   and `podStatusTone`. `PodBody` stays, for `pod-detail.ts`.

## Acceptance

**The numbers**

- On a seeded store, `GetOverviewByNamespace` returns each number as defined above, for
  every namespace and for one.
- On an empty store it returns zero counts and empty lists.
- A finished pod is counted in its namespace's `pods` and in no pod count.
- A Job created by a CronJob is not a workload, whether or not the CronJob is in the store.
- A pod of a Deployment names the Deployment, whether or not the ReplicaSet is in the store.
- A store with more namespaces than any own-query row limit returns all of them.

**Order and time**

- A problem pod with no `since` sorts after every dated pod of its tone.
- Given four failing pods with the same `since`, the three kept are the first by namespace
  and name, on every read.
- A warning last seen 61 minutes before `now` is not counted. One last seen after `now` is.
- With no write at all, a warning leaves the value once it is more than an hour old.

**The watch**

- The first frame, a later frame after a write, and the ending are each tested on their own.
- Two subscribers to the same cache and namespace cause one read per change.
- After a quiet spell, one write causes a read at once.
- A burst of writes causes at most one read per `overviewMinInterval`.
- After a read that took longer than a fifth of `overviewMinInterval`, the next
  change-triggered read begins five times that read's duration after it began. A subscriber
  that joins during the wait still gets a read at once.
- A write that arrives during the wait is in the next recount's value.
- A pair naming no live cache gets one value with `exists` false, carrying the pair's
  `cacheID` and the namespace. The stream then stays open and sends nothing.
- With the 30-second cadence set far longer than the test: a subscriber to a cache with no
  file gets the empty value, and then the first write after the file opens.
- With the same setting: after a clear the stream ends with a nil `Err`, and a new subscriber
  gets the first write to the new file.

**The page**

- Overview mounts `ClusterCachedDataOverviewStateWatch` and the window's shared providers,
  and nothing else. Its payload has no `rawJSON`.
- For each pod body in the status table, the Pods table shows the expected label and tone.
- For each of those that is a problem pod, its *Needs attention* row shows the same label and
  tone as the Pods table. A healthy or finished pod has no row.
- With five problem pods and five recent warnings, each card draws three rows. *Needs
  attention* counts 5 and shows *Open Pods*. The Warnings tile and the *Recent warnings*
  header count 5.
- With two problem pods, *Open Pods* is not shown. With no warnings, *Open Events* still is.
- With no active cache, the hook mounts no subscription. On a value with `exists` false, the
  page shows *No synced cache*.

**Speed**

- On a file of 10,000 pods in 50 namespaces, `GetOverviewByNamespace` returns within 50 ms.
  That keeps the page's first frame within 200 ms of mounting.
- On the same file, a pod's status change reaches the page within 1 second.
- The benchmark at 100,000 pods records its time. It has no target.

**Checks**

- `make lint-desktop vet-desktop-changed test-desktop-changed cover-desktop-changed` pass.

## When it lands

- **A new ADR** in `apps/desktop/docs/adr/`. It records two decisions: the sidecar works out
  an object's status when it stores it, and the overview is computed on each read with no
  kept counters.
- **`sidecar/internal/services/cluster/CLAUDE.md`.** *Streams and watches* describes the
  overview state watch: one loop per cache and namespace, bound like a cached-data watch,
  reading on a change and on a cadence. *The store* says the dashboard draws a pod's
  `status_summary` and `status_tone`.
- **`kubestore/status.go`.** Its opening comment says the dashboard draws none of these
  columns. Rewrite it.
- **`src/components/dashboard/CLAUDE.md`.** *Pages* says where the Overview's numbers come
  from. *Columns* says a pod's status and tone come from the sidecar.
- **`docs/persisted-data.md`.** The `kube/*.db` row, for the new columns.
- **`docs/TODO.md`.** *A health verdict* keeps what is left: the other kinds, the per-kind
  count and the badges. *One measurement per cache for the stats state watch* notes that
  `sharedStateWatch` can now read on a change. A new item: keep per-namespace counts up to date
  with triggers, if the 100,000-pod benchmark or a user's cluster shows the need.
- **KubeQuery's tool prompt**, if it describes what `objects.status` holds for a pod.
