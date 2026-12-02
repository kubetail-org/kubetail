# Notification inbox

Status: Proposed

A sequence of five steps, each with a spec beside this file (*Steps*).

Ref: #1896, #1701

## Goal

Kubetail Desktop gets one inbox for what the app has to tell the user. The bell, the tray and OS
notifications all draw from it. Monitoring alerts are its first producer.

Today the bell and the tray dot show the open incidents, and an OS notification is an incident's
alert. After this work they show unread notifications, and an incident's alert is one kind of
notification. A later producer (an approval waiting, an update on offer) adds its rows, its
kind's names and how each surface draws it, and changes no table, read or transport.

## What the user sees

- **The bell** shows a dot in the highest unread severity (critical red, warning amber, info
  blue) and no number. Pressing it opens a popup that lists the retained notifications, newest
  first, read and unread, with *Mark as read* on each and *Mark all as read*.
- **The full inbox** is a view of the main window with the same list and an *All / Unread* filter.
- **The tray** shows the same dot. Its menu gains a summary line (`4 unread · 1 critical · 3 info`,
  or `No unread notifications`) and *Open notifications…*, which opens the full inbox in the main
  window. The menu lists no notification.
- **An OS notification** is shown for a new notification only while no Kubetail window has focus.
  Pressing it opens the app on what it names.
- **An unread notification stays until it is read**, unless more than 1,000 are kept, when the
  oldest go.
- **Nothing marks a notification read but the user**: following it to its destination, opening its
  details, opening its incident from the Incidents dialog, or a *Mark as read* press. Opening the
  popup, the inbox or the tray menu marks nothing.
- **Read is not resolved, and the dots show the unread alone.** Once its notification is read, an
  open incident shows on neither the bell's dot nor the tray's. A read notification's incident may
  still be open. Each incident row in the inbox shows its incident's live state, and the popup's
  foot links to the Incidents dialog with the count of open incidents.
- The bell's tooltip, the tray's tooltip and both accessible labels carry the summary line, so
  color is never the only signal.

There are no toasts, banners or modal prompts.

## Design

The sidecar decides and stores, the host shows, and the webview reads over GraphQL, as for
alerts today.

### Names

**A notification is a row of the inbox. What the OS shows is an OS notification, and every name
for it says so**: `OSNotification`, `os_notifications/`. The host's and
the webview's existing names for the OS's take the prefix (*What goes*). A change notification and
the agent's task notification keep their qualified names.

### Store

`app.db` gains two tables, in `0001_init.sql` while `desktop/v0.1.0` is unreleased. A new
`sidecar/internal/services/notifications` owns them.

`notifications`:

| Column | Meaning |
| --- | --- |
| `id` | UUIDv7, from `appdb.NewID` |
| `event_key` | The producer's stable key for the event; unique |
| `category` | `monitoring` in this spec |
| `event_type` | The producer's name for the event: `incident_alerted` |
| `severity` | `critical`, `warning` or `info`, held by a `CHECK` as `incidents.severity` is |
| `title`, `body` | Text for the inbox |
| `source_type`, `source_id` | The object behind it; both set or both NULL |
| `labels` | A JSON object of bounded strings, `{}` for none: what the host's OS text is built from |
| `destination` | A JSON object naming where a press goes; NULL for details alone |
| `occurred_at`, `created_at` | When the event happened, and when it was stored, in ms |
| `read_at` | NULL until read; set once and never cleared |

`notification_deliveries` holds what this installation is to show through the OS, shown or not:
a row per queued notification, with `seq`, an `AUTOINCREMENT` key, so a number follows commit
order and is never given again, as `logstore`'s ids are, and `notification_id`, unique, deleted
with its notification. The table is written once per notification and never synced, so neither
the cost of `sqlite_sequence` nor an id only this file mints matters here. It replaces
`monitor_alert_seq`, and `incidents.alert_seq` goes. `incidents.alerted_at` stays: it is
what makes an incident alert once.

Indexes: `event_key` unique, `(created_at, id)`, a partial index on unread rows, and
`(source_type, source_id)`.

**A producer inserts in its own transaction.** `notifications.Insert(ctx, tx, notification)` writes
the row in the transaction that decides the event, and the producer notifies the change bus after
the commit. An insert whose `event_key` exists writes nothing. The service sits in `services`, so
the monitor in `agent` can import it.

**The sidecar decides whether a notification is queued for the OS**, at insert, from the
`notifications.os.enabled` setting, by adding its `notification_deliveries` row in the same
transaction. The host decides only what it alone knows: focus and the OS
permission.

**`destination` is a closed set**, validated at insert: `{"type":"incident","incidentID":…}` in this
spec. It names a place and never an action. It is not called a target: that is the monitor's
word, and a key of `labels`.

**`category`, `event_type` and a destination's `type` are checked in the service, not by the
schema**, as `monitor_targets.integration` and `incidents.signal` are, so a new producer adds an
entry there and needs no migration.

**Retention** is the service's own sweep, as the monitor sweeps its incidents. It counts from
`read_at`: a row read more than `notifications.retention_days` ago (30 by default) is deleted,
whatever its `created_at`, so a notification stays in the history that long after the user reads
it. An unread row is kept. A deleted source deletes no notification: its row opens its details.

**The table never holds more than 1,000 notifications.** The insert that would pass the cap deletes
down to it in its own transaction: read rows first, oldest first by `created_at` then `id`, as the
inbox orders them, then unread rows the same way. No sweep is waited for, so no window ever loads
more. It is the one path that deletes an unread notification, and it does so only as a new one
arrives.

### Monitoring as a producer

The monitor inserts one notification for each incident whose `alerted_at` goes from NULL to set,
in the transaction that sets it, on every path that does: the fold, a triage's outcome, the
automatic triages a setting write fails, and the stranded ones a start fails. The last two can
alert several incidents in one transaction.

- `event_key`: `monitor:incident:<incident id>`
- `severity`: the signal's
- `title`: the signal's label; `body`: `<subject> on <target>`
- `labels`: `subject`, `target`, `signal`, each within the monitor's 256 bytes
- `destination`: the incident

**Every incident the monitor accepts makes a notification the service accepts.** The monitor's
core bounds only the subject's label today (`withinBounds`); a target's is cut by its integration
alone, and a signal's is bounded by nothing. Step 2 has the core bound all three at 256 bytes, and
the service's bounds are no tighter. The host cuts each label for the OS as it shows it.

The alert rule (`alert.go`) does not change. A baseline incident and a dismissed automatic triage
add no notification.

### Reads and writes

Four reads, each a subscription, each on a contract
[`docs/read-contracts/`](../../../apps/desktop/docs/read-contracts/README.md) already defines. None
has a query beside it: nothing reads once and leaves.

| Subject | Family, kind | Contract | For |
| --- | --- | --- | --- |
| Notifications | Collection, items | Collection watch | The webview |
| Unread notifications | State, value | State watch | The host's tray |
| OS notifications | History, events | Event feed | The host's `os_notifications/` |
| Notification settings | State, value | State watch | The webview's Settings |

Each read's name on each surface:

| Surface | Notifications | Unread notifications | OS notifications | Notification settings |
| --- | --- | --- | --- | --- |
| Go, on the service | `WatchCollection` | `WatchUnreadState` | `SubscribeOSNotificationEventFeed` | `WatchSettingsState` |
| gRPC | — | `WatchUnreadNotificationsState` | `SubscribeOSNotificationEventFeed` | — |
| GraphQL | `notificationCollectionWatch` | — | — | `notificationSettingsStateWatch` |
| Frame or value | `NotificationCollectionWatchFrame` | `UnreadNotificationsState` | `OSNotificationEventFeedFrame` | `NotificationSettings` |
| Webview | `NotificationCollectionWatch`, `NotificationCollectionWatchDocument`, folded by `collectionWatchReducer` | — | — | `NotificationSettingsStateWatch`, `NotificationSettingsStateWatchDocument`, folded by `stateWatchReducer` |

**The service listens before it reads.** Each producer notifies the change bus after its commit;
the service listens for the notifications key, re-reads and diffs. Nothing on the wire tells a
client to re-read.

**The collection watch** (`"A collection watch of the notifications."`):

- Its snapshot is one `Added` per retained notification, then one `Bookmark`. A read is a
  `Modified`, and retention's delete a `Deleted`.
- **It never filters.** *All / Unread* is the webview's own filter over the map it holds.
- **It embeds no other collection.** A notification carries its `destination`, a union whose
  members hold typed ids (`IncidentID`), and the webview joins it to the incidents it holds. The
  schema gains a `NotificationID` scalar and a `NotificationSeverity` enum, and exposes no
  `source_id`: an id of no one type is one the webview would have to parse.
- **The webview counts the unread itself**, from the map. There is no GraphQL summary read.

**The settings state watch** delivers `NotificationSettings`, the OS switch and the retention in
days. Each setting has a mutation of its own, `notificationOSEnabledSet` and
`notificationRetentionDaysSet`, and each returns the value: a write of one never carries the other,
so a window holding a stale copy cannot undo another window's choice.

**The unread state watch**: its first frame is sent at once, and each frame is the whole
`UnreadNotificationsState`, the total and a count per severity. The host draws the dot, the
summary line and the tooltip from the latest frame alone.

**The OS notification event feed**:

- Its snapshot is the newest 100 rows of `notification_deliveries`, newest first, then one
  `Bookmark`; then each as it commits. The host orders by `seq`, never by arrival.
- **The 100 bounds the snapshot alone.** A connected subscriber is sent every delivery still
  stored when it next reads: on each notice the service reads every row past the highest `seq`
  it has sent, in order. A changed `read` is found among the newest 100.
- **A delivery goes with its notification**, so the cap bounds the feed too: of a burst that
  passes the cap before the subscriber reads, the rows the cap deleted are never sent.
- **An event's id is its notification's.** A notification that is read is sent again under that
  id with `read` set, so the host upserts by id.
- An event carries the id, `category`, `event_type`, `severity`, `labels`, `read`, `seq` and
  `created_at_unix_ms`, the notification's `created_at`, and never `title` or `body`.
- **Replay is bounded, by decision.** A host that was away for more than 100 deliveries is sent
  the newest 100, and shows no OS notification for the older ones. Each of them is in the inbox,
  unread, unless the cap has since deleted it.
- **Withdrawal is best effort, by decision.** The host learns of a read from a re-sent event, so
  it withdraws only what is in the retained 100 while it listens or when it next subscribes.
  Retention cannot outrun that: it deletes a row only `retention_days`, at least one, after it is
  read. The cap can, past 1,000 rows, and an OS notification it leaves behind opens the inbox.
- **It is a feed and not a cursor tail**, though the host keeps a position: an event changes
  when it is read, and a tail's entries never change.

`NotificationService` (`proto/notification.proto`) replaces `MonitorService`.
`SubscribeAlertEventFeed` and `WatchOpenIncidentsState` go, and no read of the monitor's loses its
last caller: the Incidents dialog and the popup's foot still read `IncidentsProvider`.

Mutations: `notificationMarkRead(id)` returns the notification as `notificationCollectionWatch`
then delivers it. `notificationMarkAllRead` marks the rows unread when it runs and returns how
many it marked.

### Host

- **`alerts/` becomes `os_notifications/`** and reads the new feed. The stored cursor,
  the groups of five and a summary, and the press path keep their shape. The cursor holds a `seq`
  and is stored in `<state>/os-notifications.json`: a number from `alerts.json` counts another
  sequence, and read as a `seq` it would hide every notification up to it.
- **The OS text is the host's**: a fixed template per `event_type`, around the event's labels,
  each stripped and bounded as `alert_body` does today. An `event_type` the host lacks shows fixed
  text with no label. No `title`, `body` or model output reaches the OS.
- **The host checks focus as it shows a group**, not as a notification commits. With a Kubetail
  window focused then, it shows nothing and moves the cursor on, so the notification is never
  shown later.
- **With no cursor stored**, the host handles the events whose `created_at_unix_ms` is at or after
  its launch, as it does for alerts today.
- **An event that arrives read** is skipped if not yet shown, and withdrawn if shown. Withdrawal
  is best effort.
- **A press the platform reports carries the notification's id** to the page of the window it
  surfaced, or none when the host cannot name it, which opens the inbox. macOS names every press
  by the identifier the notification was shown under. On Windows and Linux a notification is
  shown under its `seq`, which no run gives twice, and the host names a press only from the
  newest 64 it showed this run. Windows reports a press only while the notification is on
  screen.
- **The tray** (`tray/`) follows `WatchUnreadNotificationsState`. `dot_for` takes its highest
  severity. The menu gains a disabled summary item and *Open notifications…*, a `TrayAction` that
  surfaces or creates the main window and leaves it a press with no notification id, as a press
  waits today.

### Webview

- **`NotificationsProvider`** (`src/lib/notifications.tsx`), mounted in `AppLayout` beside
  `IncidentsProvider`, holds the one `notificationCollectionWatch`, since its consumers mount
  late. The bell, the popup and the inbox read the same map through `useNotifications()`, so they
  cannot disagree.
- **Before the `Bookmark` nothing is known**: the bell draws no dot and the list draws as
  loading, never *No unread notifications*. Through a reconnect they hold the last map
  (`useLastSettled`).
- **The bell** (`shell/app-bar/notification-button.tsx`) becomes the popup's
  trigger. Escape and
  an outside press close it, and Escape returns focus to the bell.
- **The full inbox** is a route under `_app`, `/notifications`. Its filter is its own state.
- **Following a notification**: the webview maps its `destination` to a place (an incident opens the
  Incidents dialog on it), and sends `notificationMarkRead` once that place or the details is
  drawn.
- **Following waits for the lists it needs, then always ends somewhere.** The notifications and
  the incidents land apart, so a press waits until both have. An incident the settled lists lack
  opens the notification's details; a notification they lack opens the inbox.
- **Opening an incident any other way** marks its notifications read too: the provider finds them
  by their destination's `incidentID`.
- **`title`, `body` and every label go through `VisibleText`.**
- Settings gains a *Notifications* tab: the OS switch, the retention, and the permission line that
  the Monitoring tab holds today. `useNotificationPermission` becomes `useOSNotificationPermission`,
  in `src/lib/os-notification-permission.ts`.

### Syncing later

Cloud sync is not built here. These rules keep it possible, and each holds from step 2:

- **`notifications` holds only what every installation would agree on, and
  `notification_deliveries` only what is this installation's.** Whether a notification was queued,
  shown or withdrawn here never goes on the `notifications` row.
- **A row is readable without its source.** `title`, `body` and `labels` are a snapshot, and a
  `destination` or `source_id` an installation cannot resolve opens the details. An incident's
  and a chat's id are local today.
- **A row changes in one way: `read_at` is set.** Nothing marks a notification unread, so two
  copies merge by taking the earlier `read_at`, and no other column needs a merge rule.
- **Nothing deletes a row but retention and the cap**, which each installation applies for
  itself. A sync carries no delete.
- **An id is a UUIDv7 and `event_key` is the one dedup key**, so a row made elsewhere inserts as a
  local one does, through the same checks and bounds.
- **`notifications.os.enabled` is this installation's**, as the OS permission is.
  `notifications.retention_days` may follow the user.

What sync must still decide is in *Open questions*.

### A later producer: an approval request

Not built here. It shows what a second producer adds, and that the store, the reads and the three
surfaces need no change for it. It is a security change with a record of its own, since the
approval request is the whole gate.

What the producer adds:

| Piece | For an approval request |
| --- | --- |
| The insert | In the transaction that writes the call `awaiting_approval` (`agent/chat`'s `approval.go`) |
| `event_key` | `approval:<approval id>`, a row per `approvals` row, a call's or an action's |
| `category`, `event_type` | `permission`, `approval_requested` |
| `severity` | `warning`: a run is stopped on the user |
| `title`, `body` | Fixed text and the chat's title. Never the command, the request or the model's description |
| `labels` | The cluster's label alone |
| `source_type`, `source_id` | `approval` and its id |
| `destination` | A new type, `{"type":"chat","chatID":…,"approvalID":…}` |
| Host template | Fixed text around the cluster's label: *A chat on `<cluster>` is waiting for your approval* |
| Webview | The destination opens the chat at the request (`approvalAnchor`) |

What holds because of this spec:

- **A notification leads to the drawn request and never decides it.** A destination names a place,
  the inbox and the OS notification draw no Approve, and Approve still arms only on the request held
  still on screen.
- **No model output reaches the OS**: the feed carries labels and never `title` or `body`.
- **Read is not decided.** Reading the notification leaves the approval `pending`.

What that work adds to the inbox itself:

- **The producer marks its own notification read** when the approval leaves `pending` (decided
  in the chat, abandoned, or its run cancelled), in that transaction. The feed then sends it again
  as read and the host withdraws it. This is a second way a notification becomes read, beside the
  user's; `read_at` is still the one column that changes.
- **A request drawn on screen marks its notification read**, as opening an incident does, by
  its destination's `approvalID`.

What it must decide:

- **A request the user is watching.** The sidecar cannot tell, so every request inserts a row, and
  the bell's dot shows until the request is drawn. A short wait before the insert would avoid
  that, and takes the insert out of the request's transaction.
- **Whether the row leaves the machine** once sync exists. An approval can be decided only where
  its run is.

## Out of scope

- Other producers. *A later producer* sketches an approval request. An update on offer is known to
  the host, which has no write path to the inbox.
- Grouping (`group_key`), an archive, per-category or per-cluster OS preferences, rate limits.
- A recorded outcome of each OS delivery. The host logs what it showed, suppressed or failed to
  show.

## Open questions

1. **Whether a dismissed automatic triage should leave a info notification** with no OS notification
   (MON-20 says it raises nothing today).
2. **For sync: one event seen by two installations.** Two that monitor one cluster each open an
   incident under a local id, so `monitor:incident:<incident id>` gives two keys and two rows. A
   key both would compute needs an incident identity that is not local, which is the incident
   sync's question.
3. **For sync: what leaves the machine.** A notification's text names workloads and clusters. A
   sync needs its own security record, and a rule for whether a row from elsewhere is queued for
   the OS here.

## What goes

Each old path goes in the step that brings its replacement, never later: with both live, an
incident raises two OS notifications. Nothing is kept for compatibility, since no release has
shipped it.

| Goes | Replaced by | Step |
| --- | --- | --- |
| `incidents.alert_seq` and `monitor_alert_seq`, and the monitor's code that numbers and serves alerts | `notification_deliveries` | 2 |
| `MonitorService` in `proto/monitor.proto`, `sidecar/grpc/monitor_server.go` and `grpc/monitorpb` | `NotificationService`, `proto/notification.proto` | 5 |
| The monitor's `SubscribeAlertEventFeed` and `WatchOpenIncidentsState` | The notification service's feed and unread state | 5 |
| The host's `alerts/` module and its `Alert` text (`alert_body`) | `os_notifications/` and its templates | 5 |
| `<state>/alerts.json` (`handledAlertSeq`) | `<state>/os-notifications.json` (`schemaVersion` 1, `handledSeq`) | 5 |
| The tray's `watch_open_incidents` | Its watch of the unread state | 5 |
| A press that carries an incident's id | One that carries a notification's id | 5 |
| The bell's list and count of open incidents, and its target status lines | The popup; the lines stay in the Incidents dialog | 4 |
| The permission line in Settings' Monitoring tab, and the permission hook in `monitoring/` | The *Notifications* tab, and `useOSNotificationPermission` in `src/lib/os-notification-permission.ts` | 4 |
| `notification_press_take`, `notification-press-waiting`, `notification_permission_state_watch`, `NotificationPermission` | The same under `os_notification` (`os_notification_press_take`…) | 1 |

Step 2 leaves the alert feed serving from `notification_deliveries`, so the host shows alerts
unchanged until step 5.

## Steps

Each step is one PR into `wip/notification-inbox`, built in this order, with a spec of its own.
After each, the branch builds, its checks pass and the app works: an incident still raises one OS
notification, and its press still opens its incident.

| Step | Builds | Status |
| --- | --- | --- |
| [1](1-rename.md) | The host's and the webview's names for the OS's notifications take `os_notification` | Planned |
| [2](2-store.md) | The tables, `services/notifications`, and the monitor's insert | Planned |
| [3](3-reads.md) | The four reads and the mutations, beside `MonitorService` | Planned |
| [4](4-webview.md) | The provider, the popup, the inbox view and the *Notifications* tab | Planned |
| [5](5-host.md) | The host over the new feed, the tray, the press; `MonitorService` goes | Planned |

Between steps 4 and 5 the bell shows unread notifications while the tray still shows open
incidents.

Each step's spec holds its own acceptance cases and what it changes in the guides. This file holds
the design they share, and goes with step 5.

## When it lands

Each step updates the guides, the register and the security model it names. Step 5 writes the
ADRs and the security record. The PR from `wip/notification-inbox` into `main` checks that no
guide links a superseded ADR, and that
`grep -ri "alert_seq\|AlertEventFeed\|OpenIncidentsState\|monitorpb"` under `apps/desktop/`
finds nothing but ADRs and security records.
