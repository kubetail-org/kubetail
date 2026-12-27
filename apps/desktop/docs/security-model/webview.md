# The webview and the windows

[← Security model](../security-model.md)

This page covers what keeps hostile code and markup out of the webview, and what a window may do. The production CSP admits only the sources the bundle loads, with no remote origin and no `eval`, and top-level navigation is restricted to the app origin. Cluster data and a chat answer are drawn as text: the webview renders no HTML from them. No permission is granted to a window ahead of a consumer, and a log window holds only the viewer's commands. The host does not restrict which GraphQL operations it forwards, and the schema's breadth is held by review; both are decisions.

## Protections

| ID | Protection | Status | Residual |
| --- | --- | --- | --- |
| WEB-1 | The production CSP admits nothing by default and names each source the bundle loads: its own scripts, styles, images and fonts, and Tauri's IPC. It admits no remote origin, no `eval`, no `data:` or `blob:` URL, no frames, no workers and no form posts. | **Enforced** | — |
| WEB-2 | Top-level navigation is restricted to the app origin: `build_window` installs `on_navigation` and `on_new_window`, both default-deny. | **Enforced** | CSP does not govern navigation. Per-engine firing is verified by hand, not by a test. |
| WEB-3 | The navigation allowlist is `is_app_origin`: the bundled app origins are admitted, and the dev server only by a debug build. | **Enforced** | — |
| WEB-4 | The webview renders no HTML from cluster data: no `innerHTML`, no `dangerouslySetInnerHTML`. | **Enforced** | — |
| WEB-5 | A chat answer is rendered to React elements, never an HTML string. Raw HTML in it stays text. | **Enforced** | — |
| WEB-6 | Printer columns are evaluated by a restricted reader, not a template engine. | **Enforced** | — |
| WEB-7 | An unverified cluster connection is visible in the UI. | **Enforced** | Local-Server draws no verdict, so the frontend tests are the fence. |
| WEB-8 | No permission is granted to the webview ahead of a consumer: a window calls only the commands its capability allows, and no page emits an event or calls the menu, tray, image, resources, path or app API. An app window holds twenty-one commands. | **Enforced** | — |
| WEB-9 | A log window holds the viewer's commands and cannot open a window, change a preference, quit or open the account URL. | **Enforced** | — |
| WEB-10 | The command list in `build.rs` is held to `invoke_handler`'s. | **Enforced** | — |
| WEB-11 | Each log-window command also checks its caller's window kind. | **Enforced** | — |
| WEB-12 | A webview's subscriptions are torn down by the host on reload and close. | **Enforced** | — |
| WEB-13 | `tauri.conf.json` declares no windows. Chrome decisions stay in `build_window`. | **Enforced** | — |
| WEB-14 | No GraphQL field is served ahead of a consumer. | **By decision** | A mutation with no caller is what review is for. `chatRunCollectionWatch`, `chatRunSandboxSet`, `chatRunPermissionModeSet` and `chatRunCancel` have none until the run controls' UI. |
| WEB-15 | The host forwards only operations the app ships. | **By decision**, not built | CSP reduces injection risk but does not restrict the authority of permitted bundled code. |
| WEB-16 | No window may send an OS notification. The host shows each OS notification as text fixed per event type around its labels, each stripped of what draws as nothing and bounded. | **Enforced** | A label within its bounds shows as the cluster wrote it; macOS's center is checked by hand in a signed build. |
| WEB-17 | A Linux notification's body reaches the notification server with `&`, `<` and `>` escaped, so a label draws no link and no bold text on a server that reads markup. | **Enforced** | — |
| WEB-18 | An OS notification's press hands a page a notification's id and nothing else, and only the page of the window it surfaced takes it: `os_notification_press_take` reads the caller's label off its `Webview`. | **Enforced** | — |
| WEB-19 | A load the CSP refuses is recorded in the webview log, at `error`, by its directive and the blocked source's origin or scheme. No page content goes with it. The host injects the listener before the page loads, so a load refused before the bundle starts is recorded too. | **Enforced** | A page that runs script can replace the IPC the record is sent through. |
| WEB-20 | The production CSP admits no inline style: a `style` attribute in markup or set by `setAttribute` is refused, and so is a `<style>` element the page adds. React's `style` props, the log viewer's colours among them, are applied through the CSSOM, which the CSP does not govern. | **Enforced** | — |
| WEB-21 | The engine refuses a string at an HTML or script sink: the production CSP requires Trusted Types and admits no policy. | **Enforced** | — |
| WEB-22 | An engine without Trusted Types runs the app without them. | **By decision** | There, an HTML sink is held by the lint rules alone (WEB-4). |
| WEB-23 | `Object.prototype` is frozen in every webview before the page runs, so prototype pollution cannot reach code holding the cluster surface. | **Enforced** | Other built-in prototypes are not frozen. |

## Evidence

### WEB-1

- **Where:** `src-tauri/tauri.conf.json`
- `production_csp_is_exactly_the_reviewed_policy` — reads the shipped config and compares the whole directive map to the reviewed policy, so any widening fails.
- Note: Tauri adds a hash for `index.html`'s inline script to `script-src`, and a nonce for its inline style to `style-src` alone, so the policy names no `style-src-elem`.
- Note: Vite inlines no asset as a `data:` URL and leaves out the module preload polyfill, which fetches (`vite.config.ts`).
- **Records:** [the webview's CSP](../security/2026-12-05-the-webviews-csp.md)

### WEB-2

- **Where:** `src-tauri/src/window_manager.rs`
- `build_window_installs_the_navigation_policy` — `build_window` installs `on_navigation` and `on_new_window`.

### WEB-3

- **Where:** `src-tauri/src/window_manager.rs`
- `the_bundled_app_origins_are_admitted`, `everything_that_is_not_the_app_is_refused`, `the_dev_server_is_admitted_only_by_a_debug_build` — the allowlist, `is_app_origin`.

### WEB-4

- **Where:** `src/`
- `lint/oxlint-plugin.test.ts` — pins each ban the config gives the rule.
- Note: the rules are `kubetail/no-restricted-syntax` (`lint/oxlint-plugin.js`), and `react/no-danger` and `no-restricted-imports` in `.oxlintrc.json`.

### WEB-5

- **Where:** `src/components/primitives/markdown/markdown.tsx`
- `markdown/markdown.test.tsx` — pins a tag rendering as its characters and a link drawing without an `href`.
- Note: the transcript test pins the same through `ChatTranscript`.
- Note: the model's text is cluster data at one remove, so it sits behind the same lint rules.

### WEB-6

- **Where:** `src/lib/jsonpath.ts`
- `src/lib/jsonpath.test.ts` — pins the reader.
- Note: the `custom/cluster-data-is-text` config object refuses a template engine, by import and by call.

### WEB-7

- **Where:** `src/lib/kube-config.tsx`, `local-server/internal/services/cluster/clusters.go`
- `src/lib/kube-config.test.tsx` — `tlsUnverifiedReason`'s tests.
- `src/components/cluster/cluster-picker/list.test.tsx` — the cluster picker list's badge test.
- Note: the omnibox's badge tests pin it too.
- Note: a server with no scheme counts as plain http unless the kubeconfig names a CA or a client certificate or skips verifying, as client-go dials it.
- Note: `src/lib/kube-config.tsx` holds the verdict, and `services/cluster/clusters.go` the mirrored entry.

### WEB-8

- **Where:** `src-tauri/capabilities/default.json`, `src-tauri/capabilities/logs.json`, `src-tauri/build.rs`
- `default_capability_grants_what_the_app_window_calls` — pins the app window's permission list.

### WEB-9

- **Where:** `src-tauri/capabilities/logs.json`
- `logs_capability_grants_the_viewer_and_nothing_else` — pins the log window's permission list.

### WEB-10

- **Where:** `src-tauri/build.rs`
- `every_command_is_in_the_app_manifest` — holds `build.rs`'s command list to `invoke_handler`'s.

### WEB-11

- **Where:** `src-tauri/src/commands.rs`, `src-tauri/src/log_windows.rs`
- `a_log_window_command_is_refused_to_the_wrong_kind_of_window` — each log-window command checks its caller's window kind.
- `page_a_log_window_cannot_open_an_object_window` — a log window opens no window on an object.

### WEB-12

- **Where:** `src-tauri/src/lib.rs`
- `cancel_webview_drops_only_that_webviews_subscriptions` — only that webview's subscriptions are dropped.

### WEB-13

- **Where:** `src-tauri/src/window_manager.rs`
- `window_manager.rs` — the unit test in it.

### WEB-14

- **Where:** `local-server/graph/schema.graphqls`
- **Records:** [the schema's breadth is held by review](../adr/2026-09-03-schema-breadth-is-held-by-review.md), [a run holds the settings it started with](../security/2026-12-22-a-run-holds-the-settings-it-started-with.md)

### WEB-15

- **Records:** [no GraphQL operation allowlist](../adr/2026-09-03-no-graphql-operation-allowlist.md), [TODO](../TODO.md#security)
- Note: what the schema's breadth costs is S-9's other half, in the TODO.

### WEB-16

- **Where:** `src-tauri/src/os_notifications/mod.rs`, `src-tauri/capabilities/default.json`, `src-tauri/capabilities/logs.json`
- `no_window_may_send_an_os_notification` — neither capability grants a notification permission.
- `a_body_strips_control_characters_and_bounds_each_label` — a newline, an escape or 10,000 bytes yields one bounded line.
- **Records:** [monitoring alerts](../security/2026-11-27-monitoring-alerts.md)

### WEB-17

- **Where:** `src-tauri/src/os_notifications/mod.rs`
- `a_linux_body_escapes_markup_in_labels` — a label's link and bold tags reach the server as text.
- **Records:** [monitoring alerts](../security/2026-11-27-monitoring-alerts.md)

### WEB-18

- **Where:** `src-tauri/src/window_manager.rs`, `src-tauri/src/commands.rs`
- `os_notification_press_take_takes_the_callers_press` — another window's page takes nothing, and a take clears the press.
- `a_press_waits_in_the_app_window_last_focused` — the press waits for the window it surfaced, a log window's focus aside.
- **Records:** [monitoring alerts](../security/2026-11-27-monitoring-alerts.md)

### WEB-19

- **Where:** `src/lib/csp-violation-log.ts`, `src-tauri/src/webview_log.rs`, `src-tauri/src/window_manager.rs`
- `src/lib/csp-violation-log.test.ts` — a violation is sent as a `csp` record with no sample, no document URL and a URL cut to its origin.
- `build_window_injects_the_csp_violation_log` — every window is built with the script.
- `a_csp_violation_is_written_at_error` — the host writes a `csp` record at `error`.
- Note: verified in a release build on WebKitGTK 2.54: an image refused before the bundle loads is recorded.

### WEB-20

- **Where:** `src-tauri/tauri.conf.json`, `src/components/logs/ansi-text.tsx`, `src/routes/__root.tsx`
- `production_csp_is_exactly_the_reviewed_policy` — the policy names no `style-src-attr` and no `'unsafe-inline'`.
- `src/components/logs/ansi-text.test.tsx` — a colour is a style object from fancy-ansi's `toRuns`, and text that spells out markup sets no style.
- `src/routes/__root.test.tsx` — Base UI renders no `<style>` element under the root route; `src/index.css` holds its scrollbar rule.

### WEB-21

- **Where:** `src-tauri/tauri.conf.json`, `src/components/logs/ansi-text.tsx`, `vite/resolve-entity-decoder.ts`
- `production_csp_is_exactly_the_reviewed_policy` — `require-trusted-types-for 'script'` and `trusted-types 'none'`.
- `vite/resolve-entity-decoder.test.ts` — micromark's entity decoder resolves to the build with no HTML sink, and the build that writes to `innerHTML` fails the build.
- Note: verified in a release build on WebKitGTK 2.54 and in Chromium, WebView2's engine: a raw `innerHTML` write throws, and markdown's entities still draw. Tauri's injected scripts use no sink.

### WEB-22

- **Records:** [enforce Trusted Types where the engine has them](../adr/2026-12-05-enforce-trusted-types-where-the-engine-has-them.md)

### WEB-23

- **Where:** `src-tauri/tauri.conf.json`
- `every_webview_freezes_the_object_prototype` — `freezePrototype` is on.
- Note: verified in a release build on WebKitGTK 2.54. The webview's unit suite passes with the prototype frozen, but for two `@testing-library/user-event` paste tests: test tooling, not shipped.
