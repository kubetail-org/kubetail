# Hold a watch's last snapshot through a reconnect

Answers [#2533](https://github.com/kubetail-org/kubetail/issues/2533), and closes [#2483](https://github.com/kubetail-org/kubetail/issues/2483) with it. Every path is under `apps/desktop/`.

## Goal

A reconnect replays every watch. A collection watch keeps its last whole list on show through the replay: its reducer's `restart` builds the replay beside the list and swaps it in at the `Bookmark`. A state watch and a keyed state watch do not: they blank until the replay's first frame, and each view that must not go blank remembers a value it derived from them (`useLastSettled`, 19 calls). A remembered value outlives the inputs it was derived from: #2483 showed `prod`'s chats on `staging`'s page.

After this work:

- **The fold holds, and nothing above it does.** Every state, keyed state and collection watch serves its last result until the replay's is whole.
- **What is held belongs to its request.** A change of query or variables drops it.
- **A refused replay holds nothing.** A watch whose access was revoked does not keep its old rows on screen.
- **A view derives on every render** from the URL as it is and the data as it is. No view stores a derived value across renders to survive a reconnect.

No read is added or changed: every query and subscription keeps its family, kind and wire behaviour. Local-Server is not touched.

## Design

### 1. Every watch restarts onto its last result

`useFoldedSubscription` reads `restart` off its reducer: what a reconnect's stream folds onto, given the last stream's result, which stays on show meanwhile. `collectionWatchReducer` has one. Two more reducers get one, and each reducer says how much of a first delivery its result holds:

```ts
// How much of a first delivery a result holds: `partial` before it is whole, `replaying`
// while a whole one stands in for a replay still building, `whole` after.
export type Delivery = 'partial' | 'replaying' | 'whole';

export type SubscriptionReducer<Data, Result> = {
  (prev: Result | undefined, frames: Data[]): Result;
  restart?: (last: Result) => Result;
  // Absent, every result is whole.
  delivery?: (result: Result) => Delivery;
};
```

| Reducer | `restart` | `delivery` |
| --- | --- | --- |
| `collectionWatchReducer` | `restartCollectionWatch`, as today | `partial` before the first `Bookmark`, `replaying` while `replay` builds, else `whole` |
| `stateWatchReducer` | the last value, unchanged | absent |
| `keyedStateWatchReducer` | the last map, unchanged: the replay's values are set over it | absent |
| `eventFeedReducer` | none | `partial` before the `Bookmark`, else `whole` |
| `sampleFeedReducer`, a hand-written reducer | none | absent |

`stateWatchReducer(select, { hold: false })` returns a reducer with no `restart`, for a read that must be current (section 4).

**A `Deleted` in a replay removes its row from the list on show too.** The read contract says a row is gone when a `Deleted` names it. `reduceClusters` folds a tombstoned cluster as one, so a cluster deleted during an outage leaves the list as the replay reaches it, not at the `Bookmark`.

### 2. The hook says the phase, and drops a refused hold

The hook returns `phase` beside `data`:

```
no data                      → error ? 'failed' : 'connecting'
delivery is partial          → error ? 'failed' : 'connecting'
the result is the last connection's, or delivery is replaying, or the transport is down
                             → 'reconnecting'
else                         → 'live'
```

`subscriptionPhase` and `collectionPhase` stop being exported. Every caller reads the hook's `phase`. `hasSnapshot` and `combinePhases` stay.

**The hold belongs to the request, not to the stream.** The store tags a result with the request's own key: urql's key for the query and its variables, before the instance offset `unshared` and `reopen()` add. The result is cleared on pause, on a change of that key, and with the store on unmount. `reopen()` asks the same question on a new stream, so it clears nothing: a reducer with a `restart` shows its last result as `reconnecting` until the new stream's is whole. The read still refuses a result tagged with another key, in the render that changes the variables.

**A refused replay drops the hold.** `transport-status.ts` gains `failedGeneration`: the generation under which `markFailed` last ran for the key, 0 before any. The host's `open` frame always precedes a `subscriptionFailed` frame, so a refused replay is stamped with the replay's own generation. The connection has failed while `failedGeneration === generation`. A result survives that only if it was whole under that same generation: a live stream that Local-Server kills keeps its data as last-known, as the read contract says.

The drop hangs on the event, not on a render. The hook's transport-status listener clears the store when the connection fails, so the result is gone before any code that runs after the failure, a `reopen()` in the same React batch included. The render applies the same test, for the render before the listener is subscribed. Once dropped, the hold stays dropped through later retries, until a result is whole again.

**`keepRefused` is the one exception**, a new `SubscriptionOptions` flag. With it a failure drops nothing: the last result stays, `phase` is `reconnecting`, and `error` says why. `usePermissionSettings` sets it: its form draws the refusal above the settings and offers *Try again*, and an edit in the form must outlive both. A view takes it only if it draws `error` over what it holds.

### 3. What the phases mean

| A view wants to | It tests |
| --- | --- |
| Draw the data, or an empty state | `hasSnapshot(phase)` |
| Say a thing is gone, and act on it (close a tab, rewrite the URL, show "deleted", fall back to a default) | an *authoritative* list: `phase === 'live'`, and the list holds a row for every item it names (`unread`). A held list lacks whatever was added during the outage until the replay's `Bookmark`. |
| Write against the data (a save that must not clobber) | `phase === 'live'` |
| Show that data may be stale | `phase === 'reconnecting'` |

`isAuthoritative(state, phase)` in `collection-watch.ts` is that test for a lookup by anything but the id. A lookup by id tests `phase === 'live' && !unread.has(id)`.

**A lookup that misses in a held list answers "not known yet", never "none".** `staging` is added to the kubeconfig during an outage, and the window's URL names it before the replay's `Bookmark`. The window waits on no cluster. It does not fall back to the default, and `useFixWindowContext` does not rewrite the URL.

**Two known IDs that differ are a fact, not an absence.** `chat-pane.tsx` draws a transcript and a composer only for a known, matching pair of cluster IDs. The messages watch is a separate stream and can deliver a chat's messages before the chats list has its row.

| The window's `clusterID` and the chat's | The pane draws |
| --- | --- |
| Both known, and equal | the chat |
| Both known, and different | the out-of-scope notice, in any phase with a snapshot |
| The chat's known, and the window on no cluster (an authoritative clusters list) | the out-of-scope notice, as today |
| The window's not known yet | its connecting state: no transcript, no composer, no notice |
| The chat's not known yet (no row, and the chats list is not live) | the same connecting state, whatever the messages watch holds |
| The chats list names the chat but could not read it | "This chat cannot be read right now", as today |
| No row for the chat in a live list | "This chat was deleted", as today |

### 4. Hooks in `src/lib/`

- **`clusters.tsx`.** `phase` is the clusters watch's. `useClusters()` returns `authoritative` beside `clusters` and `phase`, and `useKubeConfig()` passes it on. The health verdicts hold through a replay by their reducer.
- **`active-kube-context.tsx`.** A param that names no listed context resolves to `''` until the list is authoritative, and to the default only then. `noneSelected` is false while it waits. A window with no param follows the default as soon as there is a snapshot, as today.
- **`active-cluster.tsx`.** `useActiveCluster()` returns `known`: a cluster resolved, or an authoritative list says the window has none.
- **`incidents.tsx`.** `useIncidents()` returns `phase` and `authoritative`: all three of its sources are. An incident shows only with its target and its cluster, so a row either watch could not read can hide it.
- **`notifications.tsx`.** `NotificationsProvider` reads the hook's `phase` and `unread`.
- **`chats.tsx`, `memories.tsx`, `use-cache-collection-watch.ts`.** `phase` from the hook.
- **`permission-settings.tsx`.** `usePermissionSettings` sets `keepRefused` and reads `data`.

**A read that must be current does not hold.** It passes `{ hold: false }` and blanks through a replay, as today:

- `usePermissionModes` (`permission-settings.tsx`): the composer must not draw a permission mode that changed during the outage.
- `AuthProvider` (`auth.tsx`): a restarted Local-Server may have signed the user out.

`useSandboxConsole` folds with a reducer of its own, which has no `restart`.

### 5. Views hold nothing

Delete every `useLastSettled` call, then `use-last-settled.ts` and its test:

`lib/permission-settings.tsx`, `lib/dashboard-chat-tabs.tsx`, `components/chat/chat-nav.tsx`, `components/chat/chat-pane.tsx`, `components/shell/onboarding/provider-tiles.tsx` (5), `components/shell/onboarding/clusters-review.tsx`, `components/shell/notifications/dialog.tsx`, `components/shell/app-bar/notification-button.tsx`, `components/monitoring/incidents-dialog/dialog.tsx` (2), `components/settings/settings-dialog/permissions.tsx`, `routes/dashboard.tsx` (4).

At each, the value the hook returns is used directly. In the three chat views the held value is the cluster ID, named `scope`: each filters on `useActiveCluster().clusterID`, and reads "not known yet" off `known`.

One hold is not a `useLastSettled` call and goes too: `HeldKind` in `routes/dashboard.tsx`. It keeps the last resolved kind while `!hasSnapshot(phase)`, which covers `failed`. The kinds catalog is held by its fold, so `kind` is `serverKind`.

Callers that act on a miss wait for an authoritative one:

- `chat-pane.tsx`'s `deleted`, and `dashboard-chat-tabs.tsx`'s `whole`.
- `decidePress` in `lib/notifications.tsx`: a press whose notification the list lacks goes to the inbox only on a live list that does not name it. `followTarget` opens the notification's details, in place of its incident, only when `useIncidents()` is authoritative.
- `components/settings/settings-dialog/permissions.tsx` clears its picked cluster only on an authoritative clusters list.

Three holds stay, because each holds past a *deletion*, keyed on the thing it holds: `lib/graphql/use-held-row.ts`, `lib/object-yaml.ts`, and the YAML dialog `components/dashboard/overview/page.tsx` owns.

## Tasks

One PR, built in red/green cycles in this order.

1. **The fold** — Planned. `delivery`, the state and keyed state `restart`, `hold: false`, the replay's `Deleted`, the hook's `phase`, the request-keyed hold, `failedGeneration`, `keepRefused`.
2. **The hooks** — Planned. Section 4.
3. **The views** — Planned. Section 5.
4. **Guides and ADR** — Planned. *When it lands*, below.

## Acceptance cases

Each is a test, named for what it pins. Tests push frames through the mocked bridge and `flushSubscriptionsSynchronously()`; no sleeps.

**`transport-status.test.ts`**

- `markFailed` stamps `failedGeneration` with the key's generation; a later `open` leaves it.

**`state-watch.test.ts`, `keyed-state-watch.test.ts`, `event-feed.test.ts`, `collection-watch.test.ts`**

- A state watch restarts onto its last value, and with `hold: false` has no `restart`.
- A keyed state watch restarts onto its last map.
- Each `delivery`, per the table in section 1.
- A `Deleted` in a replay removes its row from the list on show; a held row the replay has yet to reach stays.
- `isAuthoritative`: false while not live, and while the list names an item it holds no row for.

**`use-folded-subscription.test.tsx`**

- A state watch's `data` is its last value from a reconnect's `open` until the replay's frame, with `phase` `reconnecting`. With `hold: false` it is undefined.
- A collection watch's `phase` is `reconnecting` through a replay and `live` at its `Bookmark`.
- **A variables change serves nothing held from the old variables**, in the render that changes them and in every later one (`serves no held result under changed variables`).
- **Variables A whole, then B never whole, then A again: `data` is undefined** until A is whole again.
- Pause, then unpause: nothing held from before the pause.
- `reopen()`: `data` is the old stream's result, with `phase` `reconnecting`, until the new stream's is whole.
- **A replay that Local-Server refuses serves nothing held** (`drops the held result when the replay is refused`): `data` is undefined and `phase` is `failed`, through the next retry's `open` too.
- **A refused replay, then `reopen()`, in one `act`: `data` stays undefined.**
- A live stream that Local-Server kills keeps `data`, with `phase` `reconnecting`.
- A replay whose transport drops keeps `data`, with `phase` `reconnecting`.
- With `keepRefused`, a refused replay keeps `data`, with `phase` `reconnecting` and `error` set, and a `reopen()` after it keeps it too.

**`clusters.test.tsx`**

- **A replayed tombstone removes its cluster at once**, before the `Bookmark`.
- A cluster's health verdict holds through a replay of the health watch.
- A caches replay that Local-Server refuses withdraws every `activeCache`.

**`active-kube-context.test.tsx`**

- **A context added during the outage keeps its window** (`does not move a window off a context the replay has yet to reach`): `context` is `''`, `noneSelected` is false and the URL is not rewritten; at the `Bookmark` `context` is `staging`.
- A param naming a context an authoritative list lacks falls back to the default, and the URL is rewritten.

**`active-cluster.test.tsx`**

- `prod` live, reconnect, context changes to `staging` before the replay's `Bookmark`: `clusterID` is `cluster-2` at once, and `active` never goes false.
- `known` is false while the list is not authoritative and the window resolves no cluster.

**`chat-nav.test.tsx`, `chat-pane.test.tsx`, `dashboard-chat-tabs.test.tsx`**

- After Back to `staging` mid-replay, each shows `staging`'s chats and none of `prod`'s.
- **`chat-pane.test.tsx`: no `prod` message is drawn on `staging`'s page.**
- `chat-pane.test.tsx`: with the window's cluster not known yet, the pane draws neither the transcript nor the notice. With the window on no cluster it draws the notice.
- **`chat-pane.test.tsx`: no message is drawn for a chat whose cluster is not known.** The messages watch has delivered and the chats list has no row yet. When the row arrives with `prod`'s ID, the pane goes straight to the out-of-scope notice.
- `chat-pane.test.tsx`: a chat a replaying list lacks is not "deleted" until the `Bookmark`.

**`notifications.test.tsx`**

- A press for a notification the replaying list lacks waits. On a live list it opens the inbox.
- A press whose notification names an incident the incidents list lacks waits while that list is not authoritative, and opens the details when it is.

**`routes/dashboard.test.tsx`**

- A replay of the kinds catalog that Local-Server refuses unmounts the kind page.

**`permission-settings.test.tsx`, and the permissions form's**

- `usePermissionModes().targets` is undefined from the reconnect until the replay's frame.
- *Try again* keeps the settings, after a refused read too.
- The picked cluster is kept while the clusters list replays without it.

**Each view that lost a `useLastSettled`**

- Its existing "holds through a reconnect" test still passes, driven through the watch.

**Whole-tree checks**

- `grep -r useLastSettled src`, `grep -r 'subscriptionPhase(' src` outside `use-folded-subscription.ts`, and `grep -r collectionPhase src` return nothing.

## Not in scope

- Moving event feed and sample feed consumers to a hold.
- A cursor tail (`logsTail`): it resumes from its cursor and holds no snapshot.
- Turning `useActiveCluster`'s result into a tagged union of loading, none and known.
- The three holds past a deletion that section 5 keeps.
- Naming the window's cluster by ID in the URL: [#2535](https://github.com/kubetail-org/kubetail/issues/2535).

## When it lands

- **`src/CLAUDE.md`**, *Connection lifecycle*: the hook returns `phase`; a state, keyed state and collection watch hold through a replay; **hold at the fold, never in a view**; a read that must be current passes `hold: false`; a refused replay is `failed` and holds nothing.
- **`docs/read-contracts/webview.md`** and **`docs/read-contracts/README.md`**: the phase comes from the hook; what each phase lets a screen do; a state watch and a keyed state watch keep their last value through a replay; a replay's `Deleted` shows at once.
- **`src/components/chat/CLAUDE.md`**, **`monitoring/CLAUDE.md`**, **`shell/CLAUDE.md`**, **`dashboard/CLAUDE.md`**: drop each line that tells a view to hold through a reconnect.
- **A new ADR** in `docs/adr/`: *Hold a watch's last result at the fold*. [`2026-08-09-transport-status-generation.md`](../../apps/desktop/docs/adr/2026-08-09-transport-status-generation.md) stays Accepted.
- Delete this spec. Close #2533 and #2483.
