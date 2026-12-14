# Notifications

[← Security model](../security-model.md)

A notification is a row of the inbox in `app.db`, and the host shows what the Local Server queues for the OS. No page can send an OS notification. The host builds the text from a fixed template per event type, around labels a cluster wrote, so each label is stripped and bounded. A press hands a page a notification's id and nothing else. The OS keeps what it showed, and Windows withdraws nothing.

## Protections

| ID | Protection | Status | Residual |
| --- | --- | --- | --- |
| NTF-1 | No page can send an OS notification. | **Enforced** | — |
| NTF-2 | An OS notification's text is fixed per event type, around labels each stripped of control and format characters, bounded, and escaped on Linux. An event type the host lacks shows no label. | **Enforced** | — |
| NTF-3 | An OS notification's press reaches only the page of the window it surfaced, as a notification's id. A tap the host cannot name, or one on an earlier run's notification, names none. | **Enforced** | — |
| NTF-4 | No model output reaches an OS notification. | **Held by review** | — |
| NTF-5 | macOS asks for notification permission once, and shows, reports a press and withdraws through its notification center. | **Built** | Checked by hand in a signed build: the center serves no unsigned app. |
| NTF-6 | A group shown while a Kubetail window has focus shows nothing, then or later. | **Enforced** | — |
| NTF-7 | A read notification is never shown. One shown and then read is withdrawn on macOS, and on Linux when this run showed it, and a summary once all it counts are read; a failed withdrawal changes nothing else. | **Enforced** | Windows withdraws nothing, and a failed withdrawal leaves the notification in the OS. |
| NTF-8 | The OS keeps the notifications it showed in its history. | **By decision** | They outlive the inbox's retention. |

## Evidence

### NTF-1

- **Where:** `src-tauri/src/window_manager.rs`, `src-tauri/capabilities`
- **Records:** [the notification inbox](../security/2026-12-02-the-notification-inbox.md), [monitoring alerts](../security/2026-11-27-monitoring-alerts.md)
- `no_window_may_send_an_os_notification`, `default_capability_grants_what_the_app_window_calls` — no capability grants a `notification:` permission.

### NTF-2

- **Where:** `src-tauri/src/os_notifications`
- **Records:** [the notification inbox](../security/2026-12-02-the-notification-inbox.md)
- `a_body_strips_control_characters_and_bounds_each_label` — 120 characters for the subject, 60 each for the target and the signal.
- `a_linux_body_escapes_markup_in_labels` — `&`, `<` and `>` are escaped whatever the server says it reads.
- `an_unknown_event_type_shows_no_label` — fixed text, and no label.

### NTF-3

- **Where:** `src-tauri/src/commands.rs`, `src-tauri/src/os_notifications`
- **Records:** [the notification inbox](../security/2026-12-02-the-notification-inbox.md)
- `os_notification_press_take_takes_the_callers_press` — the press is read off the caller's `Webview`.
- `a_tap_the_host_cannot_name_opens_the_inbox`, `a_tap_on_an_earlier_runs_notification_names_none_of_this_runs` — a plugin id is a `seq`, named only from the newest 64 this run showed.

### NTF-4

- **Where:** `src-tauri/src/os_notifications`
- **Records:** [the notification inbox](../security/2026-12-02-the-notification-inbox.md), [automatic triage](../security/2026-11-28-automatic-triage.md)
- Note: the templates are the host's, and the labels the integration wrote; no `title`, `body` or triage field reaches the OS. → [ADR: raise an OS notification from the host, with text fixed per event type](../adr/2026-12-02-raise-an-os-notification-from-the-host-with-text-fixed-per-event-type.md)

### NTF-5

- **Where:** `src-tauri/src/os_notifications/macos.rs`, `src-tauri/src/os_notifications/permission.rs`
- **Records:** [the notification inbox](../security/2026-12-02-the-notification-inbox.md)
- Note: a host outside a bundle, as `tauri dev` runs it, never calls the center and raises no notification.

### NTF-6

- **Where:** `src-tauri/src/os_notifications`
- **Records:** [the notification inbox](../security/2026-12-02-the-notification-inbox.md)
- `a_window_focused_at_show_shows_nothing_and_moves_the_cursor`, `focus_is_read_as_a_group_shows` — focus is read as the group shows, and the cursor moves on either way.

### NTF-7

- **Where:** `src-tauri/src/os_notifications`
- **Records:** [the notification inbox](../security/2026-12-02-the-notification-inbox.md)
- `an_event_read_before_its_group_shows_is_never_shown`, `an_event_read_after_its_group_shows_is_withdrawn_once` — a read event drops an unshown notification, and withdraws a shown one once.
- `macos_withdraws_by_identifier`, `linux_withdraws_by_plugin_id`, `windows_withdraws_nothing` — each platform withdraws what it can, and a failure is logged alone.
- `a_summary_is_withdrawn_once_all_it_counts_are_read`, `a_group_held_back_for_focus_keeps_no_summary` — a summary stays while one it counts is unread, and is withdrawn once; a group not shown evicts none.

### NTF-8

- **Records:** [the notification inbox](../security/2026-12-02-the-notification-inbox.md), [monitoring alerts](../security/2026-11-27-monitoring-alerts.md)
- Note: the inbox keeps a read row `notifications.retention_days`; the OS keeps its own history. → [ADR: the bell and the tray show unread notifications](../adr/2026-12-02-the-bell-and-the-tray-show-unread-notifications.md)
