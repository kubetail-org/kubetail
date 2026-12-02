# Step 1: name the OS's notifications as the OS's

Status: Planned

Needs: nothing.

## Goal

After this step, every name in the host and the webview that means an OS notification says
`os_notification`. The word alone is then free for the inbox's rows, which step 2 adds. Nothing
behaves differently.

The rule and its reason are in [*Names*](README.md#names).

## What it changes

| Now | After |
| --- | --- |
| The command `notification_press_take` | `os_notification_press_take` |
| The command `notification_permission_state_watch`, and any other command named `notification_permission…` | `os_notification_permission_state_watch`, and the same prefix |
| The event `notification-press-waiting` | `os-notification-press-waiting` |
| The Rust type `NotificationPermission` | `OsNotificationPermission` |
| The TypeScript type `NotificationPermission` | `OSNotificationPermission` |
| `useNotificationPermission`, `useNotificationPresses` | `useOSNotificationPermission`, `useOSNotificationPresses` |
| The test `no_window_may_send_a_notification` | `no_window_may_send_an_os_notification` |
| The test `notification_press_take_takes_the_callers_press` | `os_notification_press_take_takes_the_callers_press` |

Where it reaches:

- **Host:** `src-tauri/src/commands.rs`, `window_manager.rs`, `state.rs`, `lib.rs`,
  `alerts/mod.rs`, `alerts/macos.rs`, `alerts/permission.rs`, `src-tauri/build.rs` and
  `src-tauri/capabilities/default.json`.
- **A command is named in three places**: `invoke_handler()`, `build.rs`'s `COMMANDS` and its
  `allow-…` permission in `capabilities/default.json`. `every_command_is_in_the_app_manifest`
  fails on a miss.
- **Webview:** `src/lib/incidents.tsx` and `src/components/settings/settings-dialog/monitoring.tsx`,
  with their tests.

## What it leaves alone

- **Names that are not Kubetail's**: `UNUserNotificationCenter` and Apple's other types,
  `tauri-plugin-notification`, its `notification:` permission strings, and
  `NSWorkspaceDidWakeNotification`.
- **`alerts/`**, which step 5 replaces, and `<state>/alerts.json`.
- **`notification-button.tsx`**: the bell is the inbox's button.
- **Where the hooks live.** Step 4 moves the permission hook out of `src/lib/incidents.tsx`.
- The sidecar's change notifications and the agent's task notifications.
- **`docs/security/2026-11-27-monitoring-alerts.md`**, which names the commands as they were. A
  security record is dated and append-only.

## Acceptance cases

- Neither of these, run over `src/` and `src-tauri/`, prints a line. The first drops the lines
  that carry the prefix; the second matches the types and hooks only where no `OS` or `Os` leads
  them.

  ```sh
  grep -rnE "notification[_-](press|permission)" src src-tauri | grep -vE "os[_-]notification[_-](press|permission)"
  grep -rnE "(^|[^sS])NotificationPermission|useNotificationP" src src-tauri
  ```
- An incident raises its OS notification, and its press opens the Incidents dialog on it, as
  before.
- Settings' Monitoring tab shows the permission's state, as before.

## Checks

```sh
make lint-desktop vet-desktop test-desktop
make cover-desktop
```

`make lint-desktop` fails on a security-model row that cites a test by its old name.

## When it lands

- `apps/desktop/docs/security-model/monitoring.md` (MON-12, MON-14) and `webview.md`: the tests
  they cite, by their new names.
- `src-tauri/CLAUDE.md` (`alerts/`) and `src/components/monitoring/CLAUDE.md`: the commands, the
  event and the hooks, by their new names.
