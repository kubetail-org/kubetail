# Step 2a — Tray dot

Prerequisite: step 1 on `wip/desktop-bell`. [The sequence's README](README.md) holds the decisions.

The tray icon's dot follows the bell state: it shows while something is new, in the colour of its severity, and the tooltip says the severity in words.

## Design

**The host reads `BellService.WatchBellState`** in place of `MonitorService.WatchOpenIncidentsState`. `tray::watch_open_incidents` becomes `tray::watch_bell_state`, supervised by `follow` as now. The host holds the last frame and nothing else.

**`Dot` gains `Info`.** `dot_for` maps `new_severity`: `critical`, `warning` and `info` each to its dot, `""` to none, and a value this build lacks to `Warning`.

| Dot | Colour | `icon.rs` |
| --- | --- | --- |
| Critical | red | `dc2626` |
| Warning | amber | `f59e0b` |
| Info | blue | `3b82f6` |

macOS draws the system colours on its layer (`macos.rs`): `systemRedColor`, `systemOrangeColor` and, for Info, `systemBlueColor`. The dot keeps its corner and size.

**The tooltip is fixed text**, a tested function of the dot: `Kubetail`, `Kubetail: new critical`, `Kubetail: new warning`, `Kubetail: new information`. It is set with the dot, and a failed set is tried again on the next frame, as a failed draw is. Linux's tray shows no tooltip, so there the tray menu opens with the same words as a disabled line, left out when nothing is new. The watch rebuilds the Linux menu, through `rebuild_tray_menu` as the auth state does, whenever the dot changes, and only then.

**The old read is removed in the same change**: the RPC and `OpenIncidentsState` from `monitor.proto`, `Monitor.WatchOpenIncidentsState`, its statement and its server method.

## Tasks

| Task | Status | PR |
| --- | --- | --- |
| 1. Follow | Planned | — |
| 2. Say | Planned | — |
| 3. Remove | Planned | — |

1. **Follow.** The client's stream, `watch_bell_state`, `Dot::Info` and its colour on both drawings.
2. **Say.** The tooltip's text and its set; Linux's menu line and its rebuild on a changed dot.
3. **Remove.** `WatchOpenIncidentsState` on every surface, then `make generate-desktop`.

## Acceptance

- Each severity draws its dot, and none draws the plain icon (`the_dot_takes_the_colour_of_the_new_severity`).
- The icon is redrawn only when the dot changes, and a failed draw is tried again on the next frame.
- The tooltip names the severity in words and holds no text from the sidecar (`the_tooltip_is_fixed_text`).
- A critical incident open but seen draws no dot.
- On Linux the menu opens with the severity line, has none when nothing is new, and is rebuilt when the dot changes and not on a frame that leaves it (`the_linux_menu_follows_the_dot`).
- The watch resumes after a sidecar restart and ends on quit.
- Nothing in the repo names `WatchOpenIncidentsState`.

## When it lands

- `apps/desktop/src-tauri/CLAUDE.md`'s `tray/` line says what the dot means, its three colours and the tooltip.
- `apps/desktop/sidecar/internal/agent/CLAUDE.md` drops `WatchOpenIncidentsState` from the monitor's alert line.
- `apps/desktop/CLAUDE.md`'s *Host↔sidecar transport* drops the open incidents from what gRPC carries.
- The root `docs/adr/2026-11-10-test-each-component-on-the-platforms-it-ships-for.md`'s matrix, if the Linux menu line adds code specific to one OS.
