# Step 5: the host, and the press

Status: In progress

Needs: step 4 (#1934). It left these names, which this step's webview side builds on:

- `NotificationsProvider`, `useNotifications()`, `useNotificationMarkRead()` and `incidentIDOf`
  are in `src/lib/notifications.tsx`. `IncidentsProvider` still takes
  `os_notification_press_take`, as an incident's id, in `src/lib/incidents.tsx`.
- **A row's press follows its notification in `NotificationList`**
  (`components/shell/notifications/list.tsx`). It waits for `useIncidents()`, then opens the
  Incidents dialog on an incident the lists hold. Otherwise it opens the details in place, which
  mark the notification read once drawn. The OS press has no list to open details in, so the
  rule moves to a hook in `src/lib/notifications.tsx` that both call, and the press's details
  draw in the inbox.
- The Incidents dialog's detail marks its incident's notifications read
  (`useMarkIncidentNotificationsRead`), so a press that opens the dialog needs no send of its
  own.
- The inbox is `/notifications` (`routes/notifications.tsx`), under `_app`.

## Goal

After this step, the host shows OS notifications from the notification feed, the tray shows unread
notifications and opens the inbox, and a press carries a notification's id. `MonitorService` and
the alert code are gone. This step changes the boundary, so it carries the security record.

The rules are in [*Host*](README.md#host), and what goes in [*What goes*](README.md#what-goes).

## What it builds

**The gRPC client.** `src-tauri/build.rs` compiles `proto/notification.proto`, and
`services/sidecar/` (`grpc.rs`, `service.rs`) dials `NotificationService` where it dialled
`MonitorService`.

**`os_notifications/`**, in place of `alerts/`:

- It follows `SubscribeOSNotificationEventFeed`, orders by `seq`, and backs off and resubscribes
  as the alert listener does.
- **The cursor** is `<state>/os-notifications.json`: `schemaVersion` 1 and `handledSeq`. It is
  written after each group is handled, never before a snapshot's `Bookmark`. With none stored, the
  host handles each event whose `created_at_unix_ms` is at or after its launch.
- **The text** is `Kubetail` and a body from a fixed template per `event_type`:
  `incident_alerted` is `<subject> on <target>: <signal>`, each label stripped of control and
  format characters and cut to 120, 60 and 60 characters, and escaped on Linux. An `event_type`
  the host lacks shows `New notification` and no label.
- **Focus is read as a group is shown**, not as its notifications commit. A focused Kubetail
  window then means none of it is shown. The cursor moves on either way.
- **Replay and withdrawal are bounded**, as the README's feed says: a snapshot holds the newest
  100, and the host neither shows nor withdraws what is older. A `seq` the feed skips is one the
  cap deleted, and the host waits for none.
- **Groups** stay at five and a summary.
- **Read events.** An event that arrives with `read` set is dropped if not yet shown. If shown,
  the host withdraws it where the platform can: on macOS through
  `removeDeliveredNotifications`; on Linux through the plugin, for a notification this run
  showed; on Windows never, since the plugin's removal does nothing there. A failed or missing
  withdrawal is logged and changes nothing else.
- **A press** hands the notification's id to the `WindowManager`, to wait for its window's page.
  A summary's press hands none.
- **A press the host cannot name hands none too**, and so opens the inbox. macOS reports the
  identifier the notification was shown under, which is its id.
- **On Windows and Linux a notification is shown under its `seq`**, the integer the plugin
  reports a press by. A `seq` is never given twice, in this run or another, so an integer names
  one notification for good; the counter that starts again at 1 each launch goes. The host holds
  the newest `MAX_PRESSABLE` (64) it showed this run and names a press from those alone: a tap
  on an older one, or on one an earlier run showed, finds nothing and opens the inbox. A summary,
  and a `seq` past the plugin's 32 bits, is shown under a negative integer, which names nothing.
- **A press the platform never reports does nothing.** Windows reports one only while the
  notification is on screen, not from the Action Center.

**The tray** (`tray/`):

- It follows `WatchUnreadNotificationsState`. `dot_for` takes the highest severity with a count
  above zero: red, amber or blue, or no dot.
- The menu gains a disabled item holding the summary line, and *Open notifications…*, between the
  window items and Quit. The line's text changes in place; no item is added or moved as
  notifications arrive. The tray's tooltip is the same line.
- **`TrayAction::OpenNotifications`** surfaces the main window, creating it first if it is
  closed, and leaves it a press with no notification id, which opens the inbox as a summary's
  does. It adds no command, event or capability.

**The webview's side of the press**, in `src/lib/notifications.tsx`:

- `NotificationsProvider` takes `os_notification_press_take` in place of `IncidentsProvider`. It
  finds the notification by id, follows its destination as a row's press does, and marks it read
  once that is drawn. A press with no id opens the inbox.
- **A press waits for the notifications to land, and for the incidents if it names one, then
  always ends somewhere**: a notification the settled map lacks opens the inbox, since an OS
  notification can outlive its row; an incident the settled lists lack opens the notification's
  details.
- **A press with no id navigates to `/notifications`**, closing the popup if open. An inbox
  already open is left as it is.

**What goes in the sidecar:** `proto/monitor.proto`, `sidecar/grpc/monitor_server.go`,
`grpc/monitorpb`, and the monitor's `SubscribeAlertEventFeed`, `WatchOpenIncidentsState` and
`Alert`.

## Acceptance cases

Each test is named for the property it pins.

- A group shown while a window has focus shows no OS notification, then or after the window
  loses focus (`a_window_focused_at_show_shows_nothing_and_moves_the_cursor`).
- Focus is read at show, both ways: a notification that commits with a window focused, whose
  group shows after the window loses focus, is shown; one that commits with none focused, whose
  group shows after a window gains it, is not.
- With no cursor stored, a first snapshot holding one delivery created just before the launch and
  one just after shows the second alone.
- After a disconnect with 101 deliveries pending, the host shows five and a summary of the newest
  100, and its cursor is the newest `seq`.
- A notification that commits while the app is closed is shown once at the next launch.
- Forty at once show five and a summary.
- An event read before its group shows is never shown, on every platform. One read after is
  withdrawn on macOS, and on Linux when this run showed it; on Windows it stays.
- A press on a cold start, taken before either list lands, opens the Incidents dialog once both
  do. A press whose notification is gone opens the inbox, and one whose incident is gone opens
  the details.
- An `event_type` the host lacks shows fixed text with no label
  (`an_unknown_event_type_shows_no_label`).
- A body strips control characters and bounds each label, and escapes markup on Linux.
- No window may send an OS notification (`no_window_may_send_an_os_notification`).
- A press reaches only the page of the window it surfaced, as a notification's id
  (`os_notification_press_take_takes_the_callers_press`).
- A press the platform reports, of a notification the host can name, opens the Incidents dialog
  on its incident and marks it read. Dismissing the OS notification marks nothing.
- A reported tap whose plugin id the host no longer holds opens the inbox
  (`a_tap_the_host_cannot_name_opens_the_inbox`).
- Across two runs no two notifications are shown under one integer: a tap in the second run on
  one the first run showed opens the inbox, and never a notification the second run showed
  (`a_tap_on_an_earlier_runs_notification_names_none_of_this_runs`).
- With one critical and three info unread the tray's dot is red and its line reads
  `4 unread · 1 critical · 3 info`; with none unread there is no dot and it reads
  `No unread notifications`.
- *Open notifications…* with the main window closed creates it and lands on `/notifications`;
  with the inbox open it opens no second one.
- Opening the tray menu changes no `read_at`.
- A missing, corrupt or unknown-version `os-notifications.json` reads as nothing stored.
- `grep -ri "alert_seq\|AlertEventFeed\|OpenIncidentsState\|monitorpb"` under `apps/desktop/`
  finds nothing but ADRs and security records.

By hand, in a signed macOS build, since the notification center serves no unsigned app: the
permission prompt, a shown notification, its press, and its withdrawal.

## Checks

```sh
make generate-desktop
make lint-desktop vet-desktop test-desktop
make cover-desktop
```

## When it lands

- **ADRs**, in `apps/desktop/docs/adr/`: *The bell and the tray show unread notifications*, which
  records the inbox, the names and why the delivery order is its own table. *Raise an OS
  notification from the host, with text fixed per event type*, which supersedes *Raise an alert
  from the host, with fixed text*: flip the old one's status and repoint every link to it.
- **Security:** a record under `docs/security/` for the inbox. A
  `docs/security-model/notifications.md` subject takes MON-12 to MON-16 and MON-19 from
  `monitoring.md`, restated for a notification, and adds a row for focus and one for a withdrawal
  that fails. `docs/security-model.md` maps it.
- **`docs/persisted-data.md`:** the *Handled alert* row becomes `os-notifications.json`, and the
  three `<state>` rows name it.
- **Guides:** `apps/desktop/CLAUDE.md` (*Host↔sidecar transport* names the notification service
  alone), `src-tauri/CLAUDE.md` (`tray/` and `os_notifications/`),
  `sidecar/internal/agent/CLAUDE.md` (the monitor serves no feed),
  `src/components/monitoring/CLAUDE.md` and `src/components/shell/CLAUDE.md` (who takes the press).
- **This sequence:** the README goes with this step's spec.
