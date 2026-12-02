# Step 3: the reads

Status: In progress

Needs: step 2 (#1932). It left these names, which this step builds on:

- In `services/notifications`, the types are `NotificationID` and `Severity`, and the errors are
  `ErrNotFound` and `ErrInvalid`.
- The writes are `MarkRead(ctx, id) error` and `MarkAllRead(ctx) (int, error)`. Each notifies
  `appdb.KeyNotifications` after a commit that changed a row.
- `runtime.go` builds the service as `rt.Notifications`, before the monitor. Other packages'
  tests build it with `notificationstest.New(t, db)`.
- The settings are read inside a transaction with `settings.SelectNotificationSettings` and
  `NotificationSettingsOf`. They are written with `settings.UpsertNotificationSetting`, whose
  values come from `NotificationOSEnabledValues` and `NotificationRetentionDaysValues`. The latter
  refuses days outside 1 to 365.
- `labels` is stored as a JSON object of strings.
- The indexes `notifications_created (created_at, id)` and `notifications_unread` serve the
  collection and the counts. A delivery's `seq` comes from `AUTOINCREMENT` and is never given
  again.
- The monitor's alert feed reads the same deliveries, and listens on `KeyNotifications` as well as
  `KeyIncidents`.

## Goal

After this step, the sidecar serves the notifications to the webview over GraphQL and to the host
over gRPC, and takes the user's writes. Nothing calls them yet, so the user sees no change.
`MonitorService` still serves the host.

The contracts, and each read's name on each surface, are in
[*Reads and writes*](README.md#reads-and-writes). This step implements each contract in full,
from its section of the
[read contracts](../../../apps/desktop/docs/read-contracts/README.md).

## What it builds

**The service's reads** (`sidecar/internal/services/notifications`). Each listens before its
first read, on `KeyNotifications` or, for the settings, `KeySettings`, and returns a `*Stream`:

| Method | Contract |
| --- | --- |
| `WatchCollection` | Collection watch |
| `WatchUnreadState` | State watch |
| `SubscribeOSNotificationEventFeed` | Event feed |
| `WatchSettingsState` | State watch |

**The service's setting writes**, `SetOSEnabled` and `SetRetentionDays`, each write their own key
in a transaction that reads the result back, and notify `KeySettings` after the commit, the key
`WatchSettingsState` listens on. `MarkRead` answers the notification it marked, so the mutation
can return it. `Notification` is one type for the insert and the reads: the insert ignores `ID`,
`CreatedAt` and `ReadAt`.

**The feed's pump is the service's own.** It keeps the highest `seq` it has sent. On each notice it
reads every delivery past that, in order, and sends each; then it re-reads the newest 100 and
sends again each whose `read` changed. It never re-reads a window in place of the rows past its
position, which would drop the oldest of a burst larger than the window. What it promises is
every delivery still stored when it reads: a row the cap deleted first is gone, and its `seq` is
a gap the subscriber never hears of.

**GraphQL**, a *Notifications* section of `sidecar/graph/schema.graphqls`:

- `scalar NotificationID`.
- `enum NotificationSeverity` (`Critical`, `Warning`, `Info`), `enum NotificationCategory`
  (`Monitoring`) and `enum NotificationEventType` (`IncidentAlerted`). The webview keys a `Record`
  on each, so a new member fails its build until it is drawn.
- `type Notification`: `id`, `category`, `eventType`, `severity`, `title`, `body`, `destination`,
  `occurredAt`, `createdAt`, `readAt`. It has no `labels` and no source.
- `union NotificationDestination`, of `NotificationIncidentDestination { incidentID: IncidentID! }`.
- `type NotificationCollectionWatchFrame`, as the other collection watches' frames are.
- `type NotificationSettings { osEnabled: Boolean!, retentionDays: Int! }`.
- Subscriptions: `notificationCollectionWatch`, `notificationSettingsStateWatch`.
- Mutations: `notificationMarkRead(id: NotificationID!): Notification!`, refused
  (`KUBETAIL_RECORD_NOT_FOUND`) for an unknown id; `notificationMarkAllRead: Int!`;
  `notificationOSEnabledSet(enabled: Boolean!): NotificationSettings!`;
  `notificationRetentionDaysSet(days: Int!): NotificationSettings!`, refused
  (`KUBETAIL_VALIDATION_ERROR`) for days outside the setting's range. Each writes its own key
  alone.
- Each field's description opens with its contract.

**gRPC**, `proto/notification.proto` and `sidecar/grpc/notification_server.go`:

- `NotificationService.WatchUnreadNotificationsState` streams `UnreadNotificationsState`:
  `total`, `critical`, `warning`, `info`.
- `NotificationService.SubscribeOSNotificationEventFeed` streams `OSNotificationEventFeedFrame`,
  an `EVENT` carrying an `OSNotification` or the one `BOOKMARK`.
- `OSNotification`: `notification_id`, `category`, `event_type`, `severity`, `labels`, `read`,
  `seq`, `created_at_unix_ms`. The message has no field for `title`, `body` or `destination`.

`make generate-desktop` writes `grpc/notificationpb` and `src/gql/`.

## What it leaves alone

- `MonitorService`, the host and every component of the webview.
- The host's `build.rs`, which compiles the new proto in step 5.

## Acceptance cases

Each read has a test of its first delivery, one later delivery and its ending, each on its own.

- The collection watch sends one `Added` per notification and then one `Bookmark`; an empty table
  sends the `Bookmark` alone.
- A read is a `Modified`, and the sweep's delete a `Deleted` carrying the row.
- The unread state watch sends its first frame at once, with all four counts zero for no unread.
- With one critical and three info unread, the state is `4, 1, 0, 3`; after the critical one is
  read it is `3, 0, 0, 3`.
- The event feed sends the newest 100 deliveries, newest first, then one `Bookmark`, then each as
  it commits.
- 101 deliveries that commit before a connected subscriber's next read are all sent, in `seq`
  order (`TestAConnectedSubscriberIsSentEveryStoredDelivery`).
- With the cap at 3, a connected subscriber that has its `Bookmark`, and four unread
  notifications committed before its next read, is sent the newest three in `seq` order and
  never the first (`TestADeliveryTheCapDeletedIsNeverSent`).
- A collection watch opened straight after a burst past the cap sends 1,000 `Added` frames.
- A notification that is read is sent again on the feed under its id, with `read` set.
- A notification with no delivery is never on the feed.
- With 101 deliveries, a new subscriber's snapshot is the newest 100, and the oldest is not sent.
- A notification read while no one subscribes is sent as read in the next snapshot, while it is
  among the newest 100.
- `notificationMarkRead` returns the notification as the watch then delivers it, and a second call
  changes nothing.
- Each settings mutation returns what `notificationSettingsStateWatch` then delivers.
- `notificationOSEnabledSet(false)` followed by `notificationRetentionDaysSet(7)` leaves the
  switch off and the days 7, whatever either caller last read.
- Each surface reports a failed source by its own contract. A GraphQL subscription ends with
  one errors-only frame marked `subscriptionFailed`. A gRPC stream ends with `codes.Internal`,
  and a subscribe that fails before its first frame with `codes.Unavailable`, as the monitor's
  server answers today.
- `OSNotification` has no `title`, `body` or `destination` field
  (`TestAnOSNotificationCarriesItsLabelsAlone`).

## Checks

```sh
make generate-desktop
make lint-desktop vet-desktop test-desktop
make cover-desktop
```

## When it lands

- `sidecar/CLAUDE.md`: the *Notifications* entry names its reads.
- `apps/desktop/CLAUDE.md`: *Host↔sidecar transport* lists the notification service's two reads
  beside the monitor's.
