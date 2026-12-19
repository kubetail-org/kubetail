# Send every collection watch frame with its item whole

Answers [#2582](https://github.com/kubetail-org/kubetail/issues/2582).

## Goal

An `Added` or `Modified` frame of a collection watch always carries its item. Local-Server
never sends one with an `id` and a null item, so the webview's fold has no *unresolved* state
and no view handles one.

## The read

| | |
| --- | --- |
| Family | Collection |
| Kind | Items |
| Contract | Collection watch, a subscription |

The contract keeps its name and gains one promise. The spec changes it on three surfaces:

- **GraphQL**: all twelve `<noun>CollectionWatch` fields of `local-server/graph/schema.graphqls`.
- **Go**: `monitor.MonitorTarget` and `monitor.Incident`, the records
  `WatchTargetCollection` and `WatchIncidentCollection` deliver. No method is renamed.
- **The webview**: `collectionWatchReducer` and every hook over it.

## How an item goes null today

A frame's item is nullable so that the `Bookmark` can leave it out. When a non-null field under
the item fails, GraphQL nulls the nearest nullable parent, which is the item. A field fails in
two ways.

**A non-null `Time!` holds the zero time.** gqlgen marshals a zero `time.Time` as null and
records a field error (`marshalNTime2timeᚐTime`). No resolver is involved. Eight item types reach one:

| Item | Non-null `Time!` fields |
| --- | --- |
| `Cluster` | `createdAt`, `updatedAt`, a condition's `transitionedAt` and `updatedAt` |
| `ClusterCache`, `ClusterCachedKind` | `createdAt`, a condition's `transitionedAt` and `updatedAt` |
| `Chat` | `createdAt`, `updatedAt` |
| `ChatMessage` | `createdAt`, and the log actions' `resolvedAt`, `until`, `timestamp`, `after` and `before` |
| `Incident` | `firstSeenAt`, `lastStartedAt` |
| `Memory` | `updatedAt` |
| `Notification` | `occurredAt`, `createdAt` |

An `Event` under a nested list has `firstAt` and `lastAt`.

**A resolver returns an error** (`resolver: true` in `local-server/gqlgen.yml`). No bound model
method returns one, and every non-null field bound to a Go pointer has a resolver.

| Field | Type | Fails when | Nulls the item |
| --- | --- | --- | --- |
| `MonitorTarget.integration` | `MonitorIntegration!` | The stored name has no entry in `monitorIntegrations` | Yes |
| `Incident.subjectAttributes` | `[MonitorAttribute!]!` | The stored JSON does not parse | Yes |
| `Cluster.caches`, `Cluster.events` | non-null lists | The beehive read fails | Yes |
| `ClusterCache.kinds`, `.cachedKinds`, `.events` | non-null lists | The SQLite or beehive read fails | Yes |
| `ClusterCachedKind.events` | `[Event!]!` | The beehive read fails | Yes |
| `ClusterPrincipal.permissions` | `ClusterPermissions!` | Always: it is not implemented | Yes, through `status.principal` |
| `Notification.destination` | `NotificationDestination` | The stored type has no union member | No: the field alone |

`MonitorTarget.unknownSignals` has an error path that nothing reaches. `servedTarget` decodes the
stored map, fails the read on one that does not decode, and marshals what it kept for the
resolver to parse back. `TestATargetThatDoesNotDecodeEndsTheWatch` pins the failed read.

Every other resolver under an item returns a nil error.

`ClusterCachedDataKind`, `ClusterCachedDataEvent` and `ClusterCachedDataObject` have neither a
non-null `Time!` nor a failing resolver: nothing nulls those three items. With
`MonitorTarget.integration`, nine of the twelve watches have a known way to null their item.

The webview selects `integration`, `unknownSignals`, `subjectAttributes`, `destination` and the
timestamps. No webview operation selects a nested list or `permissions`; the resolver tests
select `caches` and `cachedKinds`.

## Design

Three layers. The first removes the failures the data can cause, the second ends the stream on
any that remain, and the third keeps the inventory above true.

### 1. No resolver under an item fails by its data

- **`MonitorTarget` carries its unknown signals parsed**, sorted by name, in place of
  `UnknownJSON`, and the resolver converts them with no error path. A stored map that does not
  decode still fails the targets read and ends the watch with its error. A target is never
  served with signals it could not read: `servedTarget` derives `ReadStateOk` from an empty
  set, and the webview draws no status for `Ok`.
- **`Incident` carries its subject's attributes parsed**, where the store reads the row. A
  stored value that does not parse is served as empty and logged. The attributes are display
  detail beside `subjectLabel`, and no state is derived from them.
- **The monitor's collection watches compare records by value.** `pumpCollection` requires a
  comparable record and diffs with `==` (`deltafold.Equal`), which a record holding a slice
  cannot use. It takes an equality function instead. Two reads of the same values still emit
  nothing.
- **The nested lists become nullable**: `Cluster.caches`, `Cluster.events`,
  `ClusterCache.kinds`, `ClusterCache.cachedKinds`, `ClusterCache.events`,
  `ClusterCachedKind.events` and `ClusterPrincipal.permissions`. A failed read nulls that field
  alone. Their element types stay non-null. **A read that finds nothing still answers `[]`.**
  gqlgen marshals a nil slice in a nullable list as `null`, and `ListByCluster` returns one for
  a cluster with no caches, so each of these resolvers returns an empty, non-nil slice.
- **`MonitorTarget.integration` stays non-null and keeps its error.** `monitorIntegrations` is
  kept by hand. `TestEveryMonitorIntegrationHasAValue` checks it against the GraphQL enum and
  looks up Kubernetes; it does not read what `internal/app` registers, so a second registered
  integration with no entry would pass it. Layer 2 turns that build fault into a failed stream.
- **`Notification.destination` is unchanged.** It is nullable, and a notification without its
  link is whole.
- **A zero timestamp is not prevented.** No store is known to write one, and no schema check can
  prove it. Layer 2 answers it.

`IncidentOccurrence.detail` parses stored JSON as `subjectAttributes` does but rides an event
feed, so it is out of scope.

### 2. A frame whose item went null ends the stream

`SubscriptionFailureExtension.InterceptResponse` turns a source that closed with an error into
one errors-only frame marked `subscriptionFailed: "stream"`. It gains a second case: a
collection watch frame that carries an error which nulled its item is not sent. The extension
sends the errors-only `stream` frame in its place and ends the subscription. The webview
reports it, keeps its last list and reconnects, as it does for any drop.

- **The source is still open when this fires.** The first case runs after the source's channel
  closed; this one runs while the producer is live. The extension ends the stream itself: it
  cancels the operation, so the producer tears down and the transport completes, and its next
  poll returns nil without waiting on a frame.
- **The item went null when an error's path runs under the frame's item and no field from the
  item's child down to the failing field is nullable.** Follow the whole path, list indices
  included. A zero `cluster.conditions[0].transitionedAt` nulls the cluster. A zero
  `cluster.caches[0].createdAt` nulls `caches`, the nearest nullable ancestor, and leaves the
  frame as it is, as an error on `destination` does.
- **Read the path against the operation's selection**, since a path holds response keys and an
  operation may alias `kind` or `cluster`.
- **The frame's `type` is not consulted.** A `Deleted` whose item went null ends the stream
  too; the replay then lacks the row. The `Bookmark` has no item to fail.
- **Only a field of a `*CollectionWatchFrame` type is guarded.** A state watch, a keyed state
  watch, a feed and a tail keep their frames as they are.

A row that fails on every read ends every replay, and its list stays `failed`. That is the
honest state: the list cannot be read whole. Layer 1 keeps the known rows from being such a
row.

### 3. A test keeps the inventory true

`TestCollectionWatchItemsStayWhole` (`graph/schema_test.go`) walks the schema from each type
whose name ends in `CollectionWatchFrame`, through every type its item reaches, unions
included. It guards resolver changes and the wire tests' coverage:

- **It fails on a non-null field with a resolver that is not in its reviewed list.** Each entry
  names the field and says why it cannot fail, or that layer 2 answers it. The list starts as
  `ChatMessage.thinking`, `ChatMessage.toolCalls`, `ChatMessage.citations`,
  `ClusterCachedKindSpec.syncEnabled`, `MonitorTarget.unknownSignals` and
  `Incident.subjectAttributes`, whose resolvers return a nil error, and
  `MonitorTarget.integration`, which layer 2 answers.
- **It fails on an entry that names no field**, so the list cannot go stale.
- **It fails on a frame type with no case in the wire test**, so a new watch needs one.

It proves nothing about a directly bound field, whose failure only the wire test shows.

### The webview

`collectionWatchReducer` folds `items` alone.

- `Listing` is its `items` map, and `CollectionState` loses `unresolved`.
- A change with an `id` and no item, on any type but `Deleted`, is ignored, as one with no `id`
  is.
- `isUnresolved` and `isSettled` are removed. A caller of `isSettled` tests `phase === 'live'`.
- `isAuthoritative` is `phase === 'live'` with a state; `isAbsent` drops its `unresolved` test.
- `useClusters()` loses `unresolved` and `settled`; `useChats()` loses `unresolved`;
  `useMemories()` loses `allResolved`.

Each consumer loses its branch and the tests of it:

| File | What goes |
| --- | --- |
| `src/lib/active-cluster.tsx` | The `unreadable` standing |
| `src/lib/kube-config.tsx` | The `switchable` filter on `unresolved`, and `settled` |
| `src/lib/dashboard-chat-tabs.tsx` | `ActiveAbsence`'s `unresolved`, and `named`'s second test |
| `src/lib/log-window-state.ts`, `components/logs/log-window/window.tsx` | `ChatStatus`'s and the join's `unresolved` kind, and its screen |
| `components/chat/chat-pane.tsx`, `chat-tabs.tsx`, `chat-nav.tsx`, `context-panel.tsx` | The unresolved screen, tab state and `scopeResolved` |
| `components/cluster/cluster-picker/popover.tsx`, `components/cluster/memory-list.tsx` | The not-settled and not-all-resolved branches |
| `components/settings/settings-dialog/memory.tsx` | The count's `allResolved` gate |
| `components/shell/notifications/dialog.tsx`, `components/monitoring/incidents-dialog/dialog.tsx` | The `clusterUnresolved` test and the unresolved press |

A string a removed branch drew is removed with it.

## Tasks

Built in this order. Tasks 1 to 3 are Local-Server's and can share a pull request; task 5
needs them landed on `wip/collection-watch-whole-items`.

| # | Task | Status |
| --- | --- | --- |
| 1 | Carry `unknownSignals` and `subjectAttributes` parsed on the monitor's records and compare them by value; make the nested lists and `permissions` nullable; `make generate-desktop` | Planned |
| 2 | End the stream on a frame whose item went null (`subscription_failure.go`), with a wire case per watch whose item can | Planned |
| 3 | Add `TestCollectionWatchItemsStayWhole` with its reviewed list | Planned |
| 4 | State the rule: the read contracts, the schema's frame descriptions, the guides | Planned |
| 5 | Remove `unresolved` from the fold, its hooks and each consumer | Planned |

Task 1's nullable lists change generated types in `apps/desktop/src/gql/`, so it also runs
`make vet-desktop test-desktop`.

## Acceptance cases

The monitor (`internal/agent/monitor`):

- A target whose stored unknown signals do not decode ends `WatchTargetCollection` with the
  read's error, as it does now.
- An incident whose stored attributes do not parse is delivered with none.
- A notice that re-reads the same targets, or the same incidents, emits no frame.
- A target whose unknown signal changes emits one `Modified`. So does an incident whose
  attribute changes.

Each of the twelve collection watches, on the wire (`graph/`), one table-driven test:

| Watch | The item fails by |
| --- | --- |
| `clusterCollectionWatch` | A cluster with a zero `createdAt` |
| `clusterCacheCollectionWatch`, `clusterCachedKindCollectionWatch` | A zero `createdAt` |
| `chatCollectionWatch`, `chatMessageCollectionWatch` | A zero `createdAt` |
| `incidentCollectionWatch` | A zero `firstSeenAt` |
| `memoryCollectionWatch` | A zero `updatedAt` |
| `notificationCollectionWatch` | A zero `occurredAt` |
| `monitorTargetCollectionWatch` | An integration with no entry in `monitorIntegrations` |
| `clusterCachedDataKindCollectionWatch` | An error injected on `kind.resource` |
| `clusterCachedDataEventCollectionWatch` | An error injected on `event.uid` |
| `clusterCachedDataObjectCollectionWatch` | An error injected on `object.uid` |

For each, no frame carries an `id` and a null item: the stream's last frame is errors-only and
marked `subscriptionFailed: "stream"`. A fixture holds the zero timestamp where its store can,
and a fake source sends it where not. Nothing in the data fails a cached-data item, so its case
injects the error with a gqlgen field middleware the test adds to the server. The middleware is
the test's alone: an unexported seam, and no production path installs one.

The stream's ending (`graph/subscription_failure_test.go`):

- A source sends one item that goes null and then stays idle, and the client stays connected.
  The client receives one frame marked `subscriptionFailed: "stream"` and then the SSE
  `complete`, and the source's context is cancelled.
- The same holds when the operation aliases the item.
- A cluster with a zero `conditions[0].transitionedAt` ends the stream.
- A cluster whose cache has a zero `createdAt`, selected as `caches { createdAt }`, arrives
  with its cluster, `caches` null and the error, and the next frame is delivered.
- A cluster frame that selects `caches` while the cache read fails carries its cluster, with
  `caches` null and the error on the frame, and the stream goes on.
- A cluster with no caches answers `caches: []` with no error. The same for each other nested
  list's empty read.
- A notification whose destination has no union member arrives with its notification, a null
  `destination` and the error, and the stream goes on.
- A state watch frame with a field error is sent as it is.

The schema test: `TestCollectionWatchItemsStayWhole` fails on a non-null resolver field added
under any frame's item, on a list entry that names no field, and on a frame type with no wire
case.

The webview:

- `collectionWatchReducer` ignores an `Added` with an `id` and no item: `items` is unchanged
  and the state has no `unresolved`.
- `isAuthoritative` and `isAbsent` answer from `phase` and `items` alone.
- No file under `apps/desktop/src/` names `unresolved`, `isUnresolved`, `isSettled` or
  `allResolved`.

## Not in scope

- The `Bookmark` frame, which keeps a null item.
- What a `Deleted` frame's item holds.
- Removing the nested lists. No webview operation selects them, and *A collection never embeds
  another* argues against them; that is an issue of its own.
- `IncidentOccurrence.detail` and the other feeds.

## When it lands

- **[`apps/desktop/docs/read-contracts/README.md`](../../apps/desktop/docs/read-contracts/README.md)**,
  *Collection watch*: replace the bullet on a null item with the rule. An `Added` or `Modified`
  always carries its item; a publisher that cannot build one ends the stream with an error.
- **[`graphql.md`](../../apps/desktop/docs/read-contracts/graphql.md)**, *Failures*: a
  collection watch frame whose item went null is the `stream` failure. Add that a field under a
  frame's item that has a resolver is nullable or cannot fail, and name the test.
- **[`webview.md`](../../apps/desktop/docs/read-contracts/webview.md)**, *Reading a frame* and
  *Holding through a reconnect*: drop `unresolved`, and restate `isAuthoritative` and
  `isAbsent`.
- **`local-server/graph/schema.graphqls`**: each frame's `id` loses "whether or not `<item>`
  resolved", and each item's description says it is set on `Added` and `Modified`.
- **`local-server/CLAUDE.md`**, *GraphQL*: one line for the rule and its test.
- **`apps/desktop/src/CLAUDE.md`** and the `chat` and `cluster` guides under it: restate any
  line that rests on a settled list as a live one.
- **A new ADR in `apps/desktop/docs/adr/`**: a collection watch frame carries its item whole,
  and a publisher that cannot build one ends the stream. It records why the three layers were
  chosen over handling a null item in each view.
  [`2026-12-19-a-window-names-its-cluster-by-id-in-the-url.md`](../../apps/desktop/docs/adr/2026-12-19-a-window-names-its-cluster-by-id-in-the-url.md)
  chooses a default "only from a settled list": the new ADR says that is now a live list, and
  links it.
- Delete this spec and close #2582.
