# Read contracts in the webview

How the webview names and consumes a read, for its [read contract](README.md). The contract
is the field's: take it from the field's name, and take the name from [GraphQL](graphql.md).

## Names

- **An operation is named for its field, Pascal-cased.**
- **Its document constant adds `Document`.**
- **A hook that serves the operation alone is `use` plus the operation name**:
  `useClusterDataRateSampleFeed`.
- **A provider's hook that joins, sorts or shapes what it holds is named for what it returns**:
  `useClusters`, `useChats`.
- **A hook that serves a read with the mutations that change it is named for the value they
  share**, not for the read's contract: `useEnvVars` over `envVarsGet`, `useToolSettings` over a
  state watch. Its header comment names what makes it read again.

The names each field gives. The table shows the pattern, not what exists.

| Subject | Field | Operation | Document |
| --- | --- | --- | --- |
| Models | `modelsStateWatch` | `ModelsStateWatch` | `ModelsStateWatchDocument` |
| Environment variables | `envVarsGet` | `EnvVarsGet` | `EnvVarsGetDocument` |
| Cache health | `clusterCacheHealthKeyedStateWatch` | `ClusterCacheHealthKeyedStateWatch` | `ClusterCacheHealthKeyedStateWatchDocument` |
| Clusters | `clusterCollectionWatch` | `ClusterCollectionWatch` | `ClusterCollectionWatchDocument` |
| Cluster data rate | `clusterDataRateSampleFeed` | `ClusterDataRateSampleFeed` | `ClusterDataRateSampleFeedDocument` |
| Logs | `logsFetch`, `logsTail` | `LogsFetch`, `LogsTail` | `LogsFetchDocument`, `LogsTailDocument` |

## Asking a Get again

A hook over a Get and its mutations asks the Get again after each write, and, where another window
can change the value, [on window focus](README.md#kubetails-policies): `useEnvVars`,
`useSandboxPath`, `useCustomInstructions`.

- **Ask past the cache**: `requestPolicy: 'network-only'` for each re-ask, and
  `'cache-and-network'` for the first ask, since each window caches its own answer.
- **Answer for the scope asked.** urql keeps the last variables' answer while it asks for the next,
  so a hook that takes a scope checks the answered operation's variables, and is undefined until
  they match.
- **Keep what is on show while asking.** A re-ask is no loading state, and never replaces text the
  user is typing.

→ [ADR: ask a Get only the user changes again on window focus](../adr/2026-12-30-ask-a-get-only-the-user-changes-again-on-window-focus.md)

## Folding a subscription

**Each subscription contract has one reducer, named for it**, in `src/lib/graphql/`. Fold a
subscription with its contract's reducer and no other. The reducer does the subscriber's job
its contract states.

| Contract | Reducer |
| --- | --- |
| [State watch](README.md#state-watch) | `stateWatchReducer` |
| [Keyed state watch](README.md#keyed-state-watch) | `keyedStateWatchReducer` |
| [Collection watch](README.md#collection-watch) | `collectionWatchReducer` |
| [Event feed](README.md#event-feed) | `eventFeedReducer` |
| [Sample feed](README.md#sample-feed) | `sampleFeedReducer` |

A [cursor tail](README.md#cursor-tail) holds no state its publisher gave it, so it has no
reducer: its client appends each entry and keeps the cursor.

A scoped collection watch folds through `useCacheCollectionWatch`, which rejects a frame whose
scope is not the one now subscribed to.

## Reading a frame

**Detect a frame by its `type`, never by which field is missing**: a `Bookmark` is
`type === 'Bookmark'`. A collection watch's change is keyed by the frame's `id`. An `Added` or
`Modified` always carries its item, so the fold ignores one without, as it ignores a change
with no `id`; `items` is the whole list.

**Draw what a frame read together from that frame.** A pod's container pills come from its
`status.containers`, which Local-Server read with the pod's own status in one statement, never
from its body.

`collectionWatchReducer` keeps the last `Bookmark`'s revision, null until one carries one. It
folds a stream's snapshot beside the list it shows and swaps it in at the `Bookmark`, so rows
show at the `Bookmark`, not one by one.

## Holding through a reconnect

**A reducer's `restart` is what a reconnect's stream folds onto, and what stays on show until
its replay is whole.** `stateWatchReducer` and `keyedStateWatchReducer` restart onto their last
value, and `collectionWatchReducer` onto its last whole list, which the replay's `Bookmark`
swaps out. A replay's `Deleted` leaves the list on show at once. The hold belongs to the
request: a change of variables or a pause holds nothing, and `reopen()` keeps it.

- **Hold at the fold, never in a view.** A view draws what its hook returns.
- **A read that must be current passes `stateWatchReducer(select, { hold: false })`** and is
  undefined through a replay: `useSandboxCloudAccess`, `useFolderBoundariesStateWatch`,
  `AuthProvider`.
- **A read drawn while out of date, but not acted on, answers `live` beside its value**:
  `usePermissionModes`, `useSandboxDefaults`. The composer draws it disabled, and Send waits.
- **A replay Local-Server refuses holds nothing**: the phase is `failed`. A stream that was
  whole and then died keeps its result as last-known. `keepRefused` keeps a refused one too,
  for a view that draws `error` over what it holds (`usePermissionSettings`).
- **A held list lacks what was added since.** A caller that acts on a miss waits for a list
  that can say so: `isAuthoritative(state, phase)`, a live list, for a lookup by anything but
  the id, `isAbsent(state, phase, id)`, an id a live list does not hold, for one by id.
  `useClusters()` answers `authoritative` and `absent(id)`, `useIncidents()` answers
  `absent(id)`, and `useActiveCluster()` answers `known`. A caller reads an answer when it renders: an
  absence that comes and goes between two renders was never read, and cancels nothing.

→ [ADR: hold a watch's last result at the fold](../adr/2026-12-18-hold-a-watchs-last-result-at-the-fold.md)

## Shared and unshared streams

**One stream is shared among the consumers of an operation**, so a consumer that mounts late
joins a stream already past its first delivery. Such a consumer subscribes unshared
(`useFoldedSubscription`'s `unshared`) or reads from a provider that holds the one
subscription. A sample feed is always subscribed unshared, and so is a tail: its resume point
and its `onOpenFailed` are its own.

## Drops and endings

- **The subscribe exchange treats a `subscriptionFailed` frame, and any completion, as a
  drop**: it reports, marks the subscription disconnected and reconnects.
- **`useFoldedSubscription`'s `error` is a `CombinedError`.** Its `graphQLErrors` are the
  `subscriptionFailed` frame's, codes kept, held through the reconnect's `open` and cleared by
  its first healthy frame. Its `networkError` is a transport that dropped or could not dial,
  cleared by the reconnect's `open`. A retry that cannot dial carries both. A graceful
  completion sets none.
- **A screen reads one `SubscriptionPhase`**, `useFoldedSubscription`'s `phase`. Before the
  first delivery is whole ([Endings and failures](README.md#endings-and-failures)) it is
  `connecting`, or `failed` once there is an `error`. After it, `live`, or `reconnecting` while
  the result on show is the last connection's. `hasSnapshot(phase)` says whether an empty list
  means empty; only `live` says a row the list lacks is gone. A hook that joins several
  subscriptions answers `combinePhases` of theirs (`useIncidents()`'s `{ incidents, phase }`).
- **A `subscriptionFailed` frame says how the subscription failed**: `open` when the Local
  Server refused it, `stream` when one that opened died. An operation whose context carries
  `onOpenFailed` gets a refused open there, as a `CombinedError`, and the exchange ends the
  stream instead of reconnecting. A tail sets it: retrying its cursor would fail the same way,
  so its window shows the reason and stops following until the user pins it to the end again.
  → [ADR: say how a subscription failed](../adr/2026-12-17-say-how-a-subscription-failed-and-give-its-readers-one-phase.md)
- **A tail's subscriber unsubscribes on `Ended`.** The exchange would reconnect on the
  completion that follows it.
