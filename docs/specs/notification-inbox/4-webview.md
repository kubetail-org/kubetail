# Step 4: the webview

Status: In progress

Needs: step 3 (#1933). It left this surface, which this step's documents read:

- `notificationCollectionWatch` sends `NotificationCollectionWatchFrame { type, notification }`
  in no promised order, so the webview sorts it. Each `Notification` has `id`, `category`,
  `eventType`, `severity`, `title`, `body`, `destination`, `occurredAt`, `createdAt` and
  `readAt`.
- `destination` is the union `NotificationDestination`. Its one member is
  `NotificationIncidentDestination { incidentID }`, and a null is a notification with its details
  alone.
- `notificationSettingsStateWatch` sends `NotificationSettings { osEnabled, retentionDays }`.
- `notificationMarkRead(id)` returns the `Notification`, and is refused
  `KUBETAIL_RECORD_NOT_FOUND` for an unknown id. `notificationMarkAllRead` returns the count.
- `notificationOSEnabledSet(enabled)` and `notificationRetentionDaysSet(days)` each return the
  settings. Days outside 1 to 365 are refused `KUBETAIL_VALIDATION_ERROR`, and a lowered
  retention deletes what it now excludes at once.
- `make generate-desktop` writes `src/gql/` from the documents this step adds.

## Goal

After this step, the bell shows unread notifications, its popup and the full inbox list them, and
Settings has a *Notifications* tab. The tray still shows open incidents, and a press on an OS
notification still carries an incident's id: step 5 changes both.

What the user sees is in [*What the user sees*](README.md#what-the-user-sees), and the rules in
[*Webview*](README.md#webview).

## What it builds

**The reads**, `src/lib/notifications.tsx`:

- `NotificationsProvider`, mounted in `AppLayout` beside `IncidentsProvider`, holds the one
  `NotificationCollectionWatch`, folded by `collectionWatchReducer`.
- `useNotifications()` returns the notifications newest first, by `createdAt` then `id`, or null
  until the `Bookmark`. `useUnreadNotifications()` returns the total and a count per severity from
  the same map.
- `useNotificationMarkRead()` and `useNotificationMarkAllRead()` send the mutations, one in flight
  per notification. The provider holds what is in flight and refused.
- `useNotificationSettings()` holds `NotificationSettingsStateWatch` and sends
  `notificationOSEnabledSet` and `notificationRetentionDaysSet`, each from its own control.
- `summaryLine(unread)` words the summary: `4 unread · 1 critical · 3 info`, a severity with none
  left out, and `No unread notifications`.

**The list**, `src/components/shell/notifications/`, one component the popup and the inbox both
draw:

- A row draws its severity, `title`, `body`, and its time through `RelativeTime`, read and unread
  apart by more than color. `title` and `body` go through `VisibleText`.
- An incident's row adds its incident's state from `useIncidents()`: open, *Resolved* only for a
  last end reason of `Resolved`, or nothing for an incident the lists lack.
- Pressing a row follows it: an incident's opens the Incidents dialog on it
  (`openDialog('incidents', id)`); a row with no destination opens its details in place.
  `notificationMarkRead` is sent once the dialog or the details is drawn, never on the press
  alone.
- **The details** are the row opened where it stands, in the popup or the inbox: its severity,
  category, `title`, the whole `body` unclipped, and its time in full. A notification whose
  incident the lists lack adds one fixed line saying the incident is no longer kept. They hold no
  action but *Mark as read*, and pressing the row again closes them.
- **A press waits for the incidents to land** (`useIncidents()` is null until they do) and only
  then decides: an incident the settled lists lack opens the details. It never opens the details
  for an incident that is still loading.
- *Mark as read* on each unread row, and *Mark all as read*.
- `NOTIFICATION_CATEGORY_LABEL` and the event types' labels are `Record`s over their enums.

**The bell**, `shell/app-bar/notification-button.tsx`:

- Its dot takes the highest unread severity's color and no number; no unread, no dot. Its tooltip
  and accessible label are the summary line.
- It opens a non-modal popup anchored to it: the summary line, the list, and a foot with the count
  of open incidents, which opens the Incidents dialog on none.
- Escape and a press outside close the popup, and Escape returns focus to the bell. Opening or
  closing it marks nothing.
- The list of open incidents and the target status lines leave the bell. The lines stay in the
  Incidents dialog.

**The full inbox**, `src/routes/notifications.tsx`, wired in `routeTree.ts` under `_app`:

- The summary line, an *All / Unread* filter that starts on *All* and is the route's own state,
  the list, and *Mark all as read*.
- *Unread* with none left says *No unread notifications*; no notifications at all says so.
- Its scroll chain takes `min-h-0`, as `src/CLAUDE.md`'s *Window state* says.

**Opening an incident any other way marks its notifications read.** The Incidents dialog's
detail, once drawn, sends `notificationMarkRead` for each unread notification whose destination
names its incident.

**Settings**, `settings-dialog/notifications.tsx`: the OS switch, the retention in days, and the
permission line. `useOSNotificationPermission` moves to `src/lib/os-notification-permission.ts`,
and the line leaves `monitoring.tsx`.

## What it leaves alone

- The press: `IncidentsProvider` still takes `os_notification_press_take` as an incident's id.
- The host and the tray.
- Figma has no screen for the popup or the inbox. They are built from the Settings dialog's and
  the Incidents dialog's tokens, and the design is synced after, when asked.

## Acceptance cases

- Before the `Bookmark` the bell draws no dot and the list draws as loading, never *No unread
  notifications*. Through a reconnect both hold the last map.
- With one critical and three info unread the dot is red and the summary reads
  `4 unread · 1 critical · 3 info`. Reading the critical one turns it blue, and the summary reads
  `3 unread · 3 info`.
- Opening the popup, closing it and opening the inbox send no mutation.
- Pressing an incident's row opens the Incidents dialog on it, and the mutation follows the
  dialog's draw.
- A row whose incident is gone opens its details and is then marked read.
- A row pressed before the incidents land opens the Incidents dialog once they do, and its
  details if they land without its incident.
- Opening an incident from the Incidents dialog marks its notification read.
- *Unread* drops a row once it is read, and *All* keeps it.
- The popup and the inbox, open in two windows, show the same read state.
- A `title` holding a control or reordering character is spelled out.
- Escape closes the popup and focus is on the bell.
- The *Notifications* tab's switch sends `notificationOSEnabledSet` alone and its days field
  `notificationRetentionDaysSet` alone, and a refused write is drawn.
- With the tab open in two windows, turning the switch off in one and changing the days in the
  other, before either hears of the other, leaves the switch off and the days changed.

## Checks

```sh
make lint-desktop-webview vet-desktop-webview test-desktop-webview
make cover-desktop
```

`pnpm lint:tailwind` after the classes change.

## When it lands

- `src/components/shell/CLAUDE.md`: *The bell*, and the inbox route.
- `src/components/monitoring/CLAUDE.md`: the bell no longer reads the incidents, the permission
  hook is gone from the area, and the detail marks notifications read. Its first line drops the
  hook's module if it names one.
- `src/components/settings/CLAUDE.md`: the *Notifications* tab.
- `src/CLAUDE.md`: the guides table, if the list's folder gets a guide.
