# Serve the Dashboard Overview from one sidecar read

Answers [#1674](https://github.com/kubetail-org/kubetail/issues/1674).

Paths are relative to `apps/desktop/` unless they start with `docs/specs/`.

## The problem

The Overview page shows about twenty numbers and a few rows. To compute them, `useOverview`
(`src/lib/overview.ts`) downloads every pod, node, workload and event in the cluster, through
eight watches. The bigger the cluster, the slower the page.

The sidecar already stores this data in SQLite. It can count much faster than the webview
can download.

## What this builds

1. **One new read.** The sidecar computes the Overview's numbers and rows in SQL and sends
   them as one small value. The page uses it in place of the eight watches. The page looks
   the same as before.
2. **One definition of a pod's status.** Today the webview works out a pod's status
   (`Running`, `CrashLoopBackOff`, `Terminating`…) from its body, and the sidecar has no
   reading of its own. The sidecar reads the status when it stores the pod, and the webview's
   copy is deleted. The tiles, the *Needs attention* rows and the Pods table then read one
   status for every pod that has one.

## Answers to the issue's questions

1. **Who works out a pod's status?** The sidecar, when it stores the pod, from the body. The
   Pods table shows what the sidecar sends.
2. **Is this the per-object health verdict from the TODO?** It is the first part: pods only.
   Nodes are left out because the Overview only needs to know how many are Ready, which the
   store already holds. Other kinds, the per-kind problem count and the sidebar badges stay
   in the TODO.
3. **What kind of read is it?** A state watch. Every frame is the whole value. The sidecar
   computes it again each time, with no counters kept by triggers.
4. **How do two windows avoid doing the work twice?** Subscribers to the same cache and
   namespace share one computation.
5. **What does it cost?** One new index, three new columns on `objects` and one on
   `owner_refs`. Task 1 benchmarks the read; the target is 50 ms on a store of 10,000 pods.

## A pod's status is stored, and the earlier ADR stands

[The status-summary ADR](../../apps/desktop/docs/adr/2026-11-30-record-phase-condition-and-container-history-in-place-of-a-status-summary.md)
removed `status_summary`: one column that meant something different per kind, which KubeQuery
and the monitor both queried. This spec adds a pod's status back as something narrower:

- **It is what the dashboard draws, and nothing else reads it.** The KubeQuery views do not
  gain the columns, and the monitor keeps its own signals. A query still reads what Kubernetes
  defines: `phase`, `conditions`, `containers`.
- **It has one meaning.** The columns are filled for core Pods alone, by one function.
- **It has no history.** The phase, condition and container histories already record what
  changed.

The landing PR records this in an ADR of its own.

## The read

Its contract is a **state watch**: family State, kind value. There is no Get beside it,
because the watch sends the whole value first and nothing needs to read it only once.

Its name on each surface:

| Surface | Name |
| --- | --- |
| GraphQL | `clusterCachedDataOverviewStateWatch(id: ClusterID!, cacheID: ObjectID!, namespace: String! = ""): ClusterCachedDataOverview!` |
| Go, the service | `CachedData().WatchOverviewStateByNamespace(ctx, clusterID, cacheID, namespace) (*Stream[ClusterCachedDataOverview], error)` |
| Go, the store | `Store.GetOverviewByNamespace(ctx, namespace, now) (Overview, error)` |
| Webview | operation `ClusterCachedDataOverviewStateWatch`, hook `useClusterCachedDataOverviewStateWatch`, in `src/lib/cluster-cached-data-overview.tsx` |

- An empty `namespace` means every namespace, as in `clusterCachedDataKindCollectionWatch`.
- The field's description opens *A state watch of one cache's overview*.
- The webview folds the subscription with `stateWatchReducer`.
- The Overview page is the hook's only consumer, so the subscription is shared. If a second
  consumer that can mount late is ever added, the subscription moves into a provider.

### What the value holds

```graphql
type ClusterCachedDataOverview {
  "False when the pair names no live cache. The counts are then zero and the lists empty; `cacheID` and `namespace` are still the ones asked for."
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
  "How many namespaces are in scope."
  namespaceCount: Int!
  "How many workloads those namespaces hold."
  workloadCount: Int!
  "The first few namespaces."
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
  "When the pod's Ready condition last changed, else when it started, else when it was created. The status itself can be newer. Null when the pod carries no time."
  since: Time
  "The static Pod a mirror Pod stands for, which its kubelet events name. Null for any other pod."
  staticPodUID: String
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
reads it. It is null for every kind but pods, and for a pod with no status yet.

The objects watch diffs `kubestore.ObjectRow`, which gains the label and the tone as two
strings, so its rows still compare with `==`. `objectColumns` selects them, so the read that
loads each row's identity brings them with no body. `ClusterCachedDataObject` copies them
from the row.

`problemPods`, `namespaces` and `warnings` hold at most 3 rows each, the number the cards show
today (`ROW_LIMIT` in `src/components/dashboard/overview/card.tsx`). The limit becomes a
sidecar constant, `overviewRowLimit`. The value's size is then fixed, whatever the cluster
holds.

The cards' counts and links stay as they are today, so they read the totals, never the
length of a capped list:

| Shown | Reads |
| --- | --- |
| *Needs attention* header count | `pods.failing + pods.pending` |
| *Open Pods* link | shown when `pods.failing + pods.pending` is more than the rows given |
| Warnings tile, and *Recent warnings* header (`Last hour · n`) | `warningCount` |
| *Open Events* link | always shown |
| Namespaces tile, and *Namespaces* header count | `namespaceCount` |
| Namespaces tile's workloads line | `workloadCount` |
| *Show all n* link | `n` is `namespaceCount`; shown when it is more than the rows given |

### How each number is defined

These are the rules `src/lib/overview.ts` applies today. Nothing changes for the user.

- **Nodes.** All nodes, whatever the namespace, because nodes belong to no namespace.
  `ready` is how many have `Ready=True`.
- **Pods.** Pods in the namespace scope, leaving out finished ones (phase `Succeeded`) and
  pods with no status yet. `running` counts the healthy ones. A problem pod is one that is
  failing or pending.
- **`since`.** When the pod last changed its Ready condition. If it has none, when the pod
  started. If it has none, when it was created. It is not when the status began: a pod can
  enter `CrashLoopBackOff` long after Ready last changed. The store's column is named for
  what it holds, `ready_since`.
- **`namespaceCount`.** The Namespace objects in scope that the cache holds, so a namespace
  with nothing in it counts and has a row. Under a namespace scope it is 1, or 0 when the
  cache does not hold that namespace.
- **`workloadCount`.** The sum of every namespace in scope's `workloads`, not of the rows
  given.
- **A namespace's `pods`.** Every pod in it, finished ones included.
- **A namespace's `workloads`.** Its Deployments, StatefulSets, DaemonSets and CronJobs, plus
  the Jobs that no CronJob owns.
- **Warnings.** Warning events about objects in scope, last seen within the hour before
  `asOf`. Each event counts once, whatever its `count` field says. An event dated in the
  future counts, to allow for clock skew. An event with no `lastSeen` does not.
- **A problem pod's owner.** The kind and name of the pod's controller. A pod of a Deployment
  is owned by a ReplicaSet named `<deployment>-<hash>`; it shows the Deployment. This is the
  rule `ownerOf` (`src/lib/object-owner.ts`) applies for the Pods table.
- **A problem pod's `staticPodUID`.** Its `kubernetes.io/config.mirror` annotation, as
  `staticPodUIDOf` reads it.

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

Under `sidecar/internal/services/cluster/`.

### Reading the store

`GetOverviewByNamespace` (`internal/kubestore/overview.go`) runs every query in one read
transaction (`inReadTx`), so all the numbers describe the same moment. Its statements are
prepared ones in `statements.go`, as `KindsIn`'s are.

It reads no body, with one exception: the stored bodies of the problem pods it keeps, at most
three, for their owner and their mirror annotation.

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

`sharedStateWatch` (`sharedstatewatch.go`) already lets many subscribers share one loop: the
first subscriber starts it and the last one stops it. Today it only reads on a timer. This
spec lets a loop also hold a store binding, so that it reads when the store changes. The
health watch keeps its timer-only loop.

A run ends today only when a read fails, and every subscriber gets the error. A bound loop
needs a second ending: its source returns `errStateWatchSourceClosed` when the store's change
channel closes, which a clear does, or when binding fails with an error `cacheGone` accepts,
which a clear that lands while the loop waits for the file does. The run then retires as a
failed one does, but each subscriber's stream closes with a nil `Err`.

The service keeps one loop per `(cacheID, namespace)`, in a map under one mutex,
`overviewMu`. A join and a leave both hold it for their whole step, and take the loop's own
lock inside it, never the other way round:

- **A join** looks the entry up, makes it if it is missing, and subscribes.
- **A leave** closes its seat and deletes the entry if the loop has no subscriber left.

So a subscriber cannot find an entry that a leave is about to delete. An entry whose run has
ended stays usable: its next subscriber starts a fresh run, as it does for the health watch.

- Two windows on the same cache and namespace share one loop.
- A subscriber that joins a running loop triggers a fresh read at once. The spacing between
  recounts does not delay it.
- While the loop waits for a file to open, a new subscriber gets the empty value at once.
- When the cache is cleared, the loop ends for all its subscribers.

## Changes to the store

Under `sidecar/internal/services/cluster/internal/kubestore/`.

**`desktop/v0.1.0` has not shipped.** Until it does, a schema change edits
`migrations/0001_init.sql` and its checksum in `shippedMigrations`
(`docs/persisted-data.md`), so this spec plans no migration and no backfill. A cache an older
build wrote does not gain the columns. `make clean-desktop-data` removes it, with the rest of
the dev profile: the database, chats, settings and logs.

`writerVersion` (`objects.go`) goes from 2 to 3: what a write derives from a body changes, so
a relist rewrites each row an older build wrote.

### New columns on `objects`

All three are nullable and filled only for core Pods, by `projectObject`.

| Column | Holds |
| --- | --- |
| `status_label` | The pod's status as `kubectl get pods` prints it |
| `status_tone` | `ok`, `pending` or `failing` |
| `ready_since` | When the pod's Ready condition last changed, else when the pod started, else when it was created, in milliseconds |

A new file, `podstatus.go`, is a Go port of the webview's `podStatus`
(`src/lib/pod-status.ts`). It reads the sanitized body, because the columns do not hold
everything the reading needs: `status.reason`, `metadata.deletionTimestamp`, a container's
`started` and a terminated container's `signal`.

A pod with no status yet has no label and no tone, and its `status` is null. It reads as it
does today, which differs by place on purpose:

- the Overview leaves it out of every pod count and out of *Needs attention*;
- the Pods table draws a dash in its status cell and counts it in its *Pending* tab
  (`statusColumn` in `objects-table/columns/common.tsx`).

The existing `phase` column leaves finished pods out of the counts. The label alone cannot
tell: a running pod can read `Completed`.

### A new column on `owner_refs`

`owner_refs` gains `owner_kind`, `TEXT NOT NULL`, copied from the object's `ownerReferences`
when it is stored.

Today the table holds only the owner's uid. To learn the owner's kind, a query must find the
owner's own row, which fails when the cache does not hold that kind: one the user may not
list, or one not yet synced. With the column, a standalone Job is a Job with no owner of kind
`CronJob`, whether or not the CronJob is in the cache.

The KubeQuery `owners` view names its columns and does not gain this one.

### A problem pod's owner

No column serves it. `GetOverviewByNamespace` already loads the bodies of the problem pods
it keeps, and applies `ownerOf`'s rule to each in Go: the controller in
`metadata.ownerReferences`, and the `pod-template-hash` label. That is the source the Pods
table reads, so the two cannot disagree.

### New index

```sql
CREATE INDEX objects_kind_tone
    ON objects(api_version, kind, status_tone, namespace, ready_since, phase)
    WHERE status_tone IS NOT NULL;
```

It serves the pod counts and the problem pods.

### Cost

An earlier build of this design, on the schema before the status histories, read a store of
10,000 pods in 50 namespaces, 9,000 workloads and 50,000 events in about 8 ms, and one of
100,000 pods in about 150 ms. Under one namespace it stayed under 20 ms at every size. The
queries are the same here, so the numbers should hold. Task 1 measures them again in the
sidecar.

The cost grows in a straight line with the number of objects. On a very large cluster the
first frame can take longer than 200 ms, and the spacing above slows the updates rather than
letting the recounts fill a core. Counts kept up to date by triggers would remove most of
that cost. They are left for later, because they add work to every object write.

| Query | Index it uses |
| --- | --- |
| Node counts | `objects_kind_ready`, without reading rows |
| Pod counts by tone | `objects_kind_tone`, without reading rows. Under a namespace: `objects_ns_kind`, over that namespace's pods |
| Problem pods | `objects_kind_tone`, then a sort of that tone's pods in scope. The body, for the three rows kept |
| Namespace count | `objects_kind_ns_name` over Namespaces, without reading rows |
| Pods per namespace | `objects_kind_ns_name`, without reading rows |
| Workloads per namespace | `objects_kind_ns_name`, without reading rows |
| Standalone Jobs | `objects_kind_ns_name` over Jobs, then `owner_refs` by primary key |
| Warnings, every namespace | `events_last_seen`, over the last hour |
| Warnings, one namespace | `events_involved_ns`, over that namespace's events |

The warning queries read each event's row to check its `type`. No index on `type` is added
unless task 1's measurement asks for one.

## Tasks

In build order. Each starts Planned.

1. **Store.**
   - Port `podStatus` to Go. Test it with a table of pod bodies: every case in
     `pod-status.test.ts`, plus init containers, a restartable init container, a stale
     `Completed`, `Terminating` and `NodeLost`.
   - Add the `objects` and `owner_refs` columns and the index, and raise `writerVersion`
     to 3.
   - Add `GetOverviewByNamespace` and its statements.
   - Add a query-plan test per statement, like
     `TestTheNamespacedKindCountsAreServedByIndexes`.
   - Add the seeded fixture of *Speed* and a benchmark on it, at 10,000 pods and at 100,000.
   - Pin that the KubeQuery views, `objects` and `owners` among them, show none of the new
     columns.
2. **Service.**
   - Make `bind` and `awaitOpen` plain functions.
   - Let a `sharedStateWatch` loop hold a store binding and read on a change.
   - Add the map of loops and `WatchOverviewStateByNamespace`. It checks that the cache
     belongs to the cluster (`cacheBelongsTo`) before the subscriber joins a loop, since a
     loop's key has no cluster in it.
   - Add the status to `kubestore.ObjectRow` and `objectColumns`, and copy it onto
     `ClusterCachedDataObject`.
3. **GraphQL.** Add the schema, run `make generate-desktop`, write the resolvers.
4. **Overview page.**
   - Add the hook. It drops a value whose `cacheID` or `namespace` is not the one it
     subscribed to.
   - The hook is paused while the cluster has no active cache, as the other cached-data
     hooks are. On a value with `exists` false it reports no cache, and the page shows its
     *No synced cache* message. It subscribes again when the active cache or the namespace
     changes.
   - `useOverview` reads the hook and mounts no object or event watch. Its `useNow` and its
     use of `useClusterNamespaces` are removed.
   - `ProblemPod` holds the row's fields in place of the whole object. `podOwnerLine` draws
     the kind and name it is given, and the row's actions pass its `staticPodUID` on.
   - `OverviewCard` takes the total beside its rows, and shows its link when the total is
     more than the rows or the link is `always`. Its own `ROW_LIMIT` is removed.
   - The Namespaces tile and card read `namespaceCount` and `workloadCount`, never the
     length or the sum of the rows given.
5. **Pods table.** Its status column reads `object.status`, and a null one stays a dash in
   the *Pending* tab. Delete `podReason`, `podStatus` and `podStatusTone`. `PodBody` and the
   container types stay, for `pod-detail.ts` and the pod cards.

## Acceptance

**The numbers**

- On a seeded store, `GetOverviewByNamespace` returns each number as defined above, for
  every namespace and for one.
- On an empty store it returns zero counts and empty lists.
- A finished pod is counted in its namespace's `pods` and in no pod count.
- A Job owned by a CronJob is not a workload, whether or not the CronJob is in the store.
- A pod of a Deployment names the Deployment, whether or not the ReplicaSet is in the store.
- A mirror Pod's row carries its static Pod's uid. Any other pod's carries none.
- With five namespaces, `namespaces` holds the three with the most pods, `namespaceCount` is
  5, and `workloadCount` sums all five.
- A namespace with no pod and no workload is counted, and has a row when it is among the
  three.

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
- With a watch running on a cache and namespace, a second subscriber that names the same
  cache and namespace under another cluster's id gets one value with `exists` false and
  nothing after it. The first subscriber's frames are not disturbed.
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
- A pod with no status draws a dash in the Pods table and is counted in its *Pending* tab. It
  is in no Overview pod count and has no *Needs attention* row.
- With five problem pods and five recent warnings, each card draws three rows. *Needs
  attention* counts 5 and shows *Open Pods*. The Warnings tile and the *Recent warnings*
  header count 5.
- With two problem pods, *Open Pods* is not shown. With no warnings, *Open Events* still is.
- With five namespaces, the Namespaces card draws three rows and shows *Show all 5*. The
  tile reads 5, and its workloads line sums all five.
- A mirror Pod's row opens the object panel with its static Pod's uid.
- With no active cache, the hook mounts no subscription. On a value with `exists` false, the
  page shows *No synced cache*.

**Speed**

No test asserts a time: the sidecar's tests run under the race detector, on three operating
systems and at several `-cpu` values, where a wall-clock limit fails for reasons that are not
the read's.

- **The fixture** is a store file seeded with 50 namespaces, 10,000 pods, 9,000 workloads and
  50,000 events. Of the pods, 500 are failing and 500 pending. Of the workloads, 3,000 are
  Jobs, 2,000 of them owned by a CronJob. Of the events, 5,000 are Warnings last seen within
  the hour, so every statement has rows to read. Only the benchmarks build it.
- **The target:** `BenchmarkGetOverviewByNamespace`, on the fixture with every namespace in
  scope, reads in under 50 ms per operation on the developer's machine, without `-race`. The
  PR records the figure, and the machine it was measured on.
- **Two more targets:** on that file, the page's first frame within 200 ms of mounting, and
  a pod's status change on the page within 1 second. Check both once by hand and record the
  result in the PR.
- The benchmark at 100,000 pods records its time. It has no target.

**Checks**

- `make lint-desktop vet-desktop test-desktop cover-desktop` pass.

## When it lands

- **A new ADR** in `docs/adr/`. It records two decisions: the sidecar stores a pod's status
  for the dashboard alone, beside the status-summary ADR, which stands; and the overview is
  computed on each read with no kept counters.
- **`sidecar/internal/services/cluster/CLAUDE.md`.** *Streams and watches* describes the
  overview state watch: one loop per cache and namespace, bound like a cached-data watch,
  reading on a change and on a cadence. *The store* says the dashboard draws a pod's
  `status_label` and `status_tone`, and that no KubeQuery view shows them.
- **`kubestore/status.go` and `0001_init.sql`.** Their comments say the dashboard draws none
  of the materialized columns. Rewrite them. `0001_init.sql` also says an `owner_refs` row
  "is its key plus a flag", which `owner_kind` makes untrue.
- **`src/components/dashboard/CLAUDE.md`.** *Pages* says where the Overview's numbers come
  from. *Columns* says a pod's status and tone come from the sidecar.
- **`docs/persisted-data.md`.** The cache file's row, for the new columns.
- **`docs/TODO.md`.** *A health verdict* keeps what is left: the other kinds, the per-kind
  count and the badges. *One measurement per cache for the stats state watch* notes that
  `sharedStateWatch` can now read on a change. A new item: keep per-namespace counts up to
  date with triggers, if the 100,000-pod benchmark or a user's cluster shows the need.
- **This spec** is deleted.
