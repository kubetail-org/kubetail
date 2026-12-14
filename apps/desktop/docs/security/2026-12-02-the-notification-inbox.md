# Security record — The notification inbox, 2 December 2026

**Subject:** a notification is a row of the inbox in `app.db`, which the Local Server's
`services/notifications` keeps. The webview reads and marks rows over GraphQL. The host reads two
gRPC streams on `NotificationService` (`apps/desktop/proto/notification.proto`). One is the unread
state, for the tray. The other is the OS feed, which the host shows through the OS
(`src-tauri/src/os_notifications/`). `MonitorService` and its alert feed are gone. This record
replaces the boundary set out in [monitoring alerts](2026-11-27-monitoring-alerts.md). The living
model is [security-model.md](../security-model.md).

## What changes

**The OS text is built per event type.** The host holds a fixed template for each `event_type`,
around the labels the producer stored. `incident_alerted` is the one there is, and it reads as the
alert did. An `event_type` the host lacks shows `New notification` and no label. A notification's
`title` and `body` are for the inbox alone, and never reach the OS.

**A press names a notification, not an incident.** `os_notification_press_take` hands the page an
id or none. The page looks the id up in its own map and follows that row's `destination`, a closed
set the Local Server validated when the row was inserted. A press the host cannot name opens the inbox.

**On Windows and Linux, a plugin id is a delivery's `seq`.** No run gives a `seq` twice, so an id
names one notification for good. The host names a press only from the newest 64 it showed this run.
A tap on an earlier run's notification opens the inbox, and never names one this run showed.

**The host reads focus.** With a Kubetail window focused as a group shows, the host shows nothing,
and moves its cursor on.

**The host withdraws a notification that becomes read**: on macOS by its identifier, and on Linux
through the plugin for one this run showed.

**The tray gains a summary line and *Open notifications…*.** The line is counts from the unread
state, never a label. The item surfaces or builds the main window and leaves it a press with no id.
It adds no command, event or capability.

## What holds it

- **No page can send an OS notification**, as before (`no_window_may_send_an_os_notification`).
- **No label reaches the OS unstripped or unbounded**
  (`a_body_strips_control_characters_and_bounds_each_label`, `a_linux_body_escapes_markup_in_labels`).
  An unknown event type shows none (`an_unknown_event_type_shows_no_label`).
- **A press reaches only the page of the window it surfaced**
  (`os_notification_press_take_takes_the_callers_press`). It carries an id, which the page only
  looks up.
- **A tap names a notification only from what this run showed**
  (`a_tap_the_host_cannot_name_opens_the_inbox`,
  `a_tap_on_an_earlier_runs_notification_names_none_of_this_runs`).
- **Focus is read at show** (`a_window_focused_at_show_shows_nothing_and_moves_the_cursor`,
  `focus_is_read_as_a_group_shows`).
- **A read notification is never shown** (`an_event_read_before_its_group_shows_is_never_shown`).
- **A failed withdrawal changes nothing else.** The host logs it and moves on
  (`linux_withdraws_only_what_this_run_showed`, `windows_withdraws_nothing`).
- **No model output reaches the OS.** The templates are the host's, and the labels are the ones
  the monitor's integration wrote.
- **The feeds ride the one host↔Local Server socket**, whose peer is checked on every dial.

## Residuals

- **Windows withdraws nothing.** Its plugin's removal does nothing, so a read notification stays in
  the Action Center. Windows reports a press only while the notification is on screen.
- **A withdrawal can fail.** The notification then stays in the OS, though it is read in the inbox.
- **A label within its bounds is shown as the cluster wrote it**, as before.
- **The OS keeps what it showed** in its history, beyond the inbox's retention.
- **macOS is checked by hand.** Its notification center serves only a signed app in its bundle, so
  the prompt, a shown notification, its press and its withdrawal are verified in a signed build.
