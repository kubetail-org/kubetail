# src/components/shell — the app's frame

The app bar, both sidebars, the window frame and its controls, the startup and onboarding gates and `layouts/app-layout.tsx`. Also owns `src/lib/`'s `window-drag.ts`, `focus-trap.ts`, `persisted-size.ts`, `right-sidebar.tsx`, `notifications.tsx`, `update-offer.ts` and `first-question.tsx`. **`context-omnibox/` is described in the cluster guide** ([`../cluster/CLAUDE.md`](../cluster/CLAUDE.md)): open it before changing the omnibox.

## Startup

**`ReadyGate` draws `AppMark`** at 80px, centred, in every state (none in a log window, as in `index.html`), with a 56px `data-tauri-drag-region` strip over its top edge so the window drags before the app bar mounts. `index.html` carries a static copy of the mark and the strip inside `#root`, so first paint and React's first commit show the same thing in the same place — keep them matching. The icons come from `src-icons/` (`apps/desktop/CLAUDE.md`).

**`OnboardingGate`** (`onboarding/`) wraps `AppLayout` in `_app.tsx`, so log windows never show it. It draws the onboarding screen until the host's `onboardingCompleted` (`src/lib/desktop-settings.ts`) is `true`, which *Skip setup* and *Ask* set, and follows the settings broadcast, so any window finishing it reveals this one. A failed write still reveals the app, with a retry notice until a save lands. A tile is connected while the catalog serves one of its providers that is not `Restoring` (a sign-in-only one regardless), and checking while its credentials are: a provider's `Restoring` covers its sign-in too. The cluster cards write through `cluster-mutations.ts`, as Settings does. **A key is typed only into Settings' `ProviderSetupForm`**, the webview's one secret box.

## Window layout

`layouts/app-layout.tsx` is the one place the window's shape is expressed: a 56px app bar over an inset box, the content row, holding the left sidebar, `<main>` and the right sidebar. Nothing is fixed-positioned. Traps:

- **The app bar is a `deep` Tauri drag region**; controls inside stay clickable via Tauri's hit test, and the omnibox opts out with `data-tauri-drag-region="false"`. A press that drags never reaches the webview as a click, and Base UI's popovers dismiss on an outside click, so the bar's `onPointerDown` (`dismissPopupsOnWindowDrag`, `src/lib/window-drag.ts`) clicks the pressed element itself. `startsWindowDrag` there mirrors Tauri's drag hit test; diff it against `drag.js` on a Tauri upgrade.
- On macOS `TrafficLightGutter` (88px, shared with the log window's bar) reserves the native lights; `window_manager.rs`, the dialogs' drag band and both boot strips mirror the 56px. **Only the two bars and the onboarding screen check the platform** (this one, `log-window/bar.tsx` and `onboarding/screen.tsx`) — registering `useAppShortcuts` only off macOS keeps its `Ctrl/Cmd+N`/`Q` from firing beside the native menu's. Bar tokens are `--app-bar*` in `index.css`.
- **The left sidebar**: the library's `SidebarProvider` owns `Cmd/Ctrl+B`; open/collapsed is controlled from the layout via `usePersistedFlag`, since the library's `sidebar_state` cookie is never read back. Open is its stored width, capped to fit the row (`leftSidebarRoom`); its contents keep the open width, clipped and `inert` when closed. **Narrowness is the provider's own `isMobile`, never a second media query** — `toggleSidebar` branches on it to flip `open` or `openMobile`, so a component using another rule flips a state nothing shows. Narrow, the panel opens as a drawer over the content row. The controls at its top wear `SIDEBAR_CONTROL_CLASS` (`src/lib/control-style.ts`).
- **The drawer is `role="dialog" aria-modal`, held by `useFocusTrap`** (`src/lib/focus-trap.ts`). Both yield to an overlay opened inside it: the trap stands aside while its node sits under an `aria-hidden="true"` element, and the drawer's Escape listener is on `window`, after the `document` listener a dialog dismisses on, so one keypress closes the dialog alone.
- **The update notice** (`update-notice.tsx`) is a band under the app bar, never an overlay or in the bar, which carries no body text. → [ADR](../../../docs/adr/2026-12-11-the-host-checks-for-updates-on-every-platform-and-the-webview-shows-its-offer.md)
- **The right sidebar** (`right-sidebar.tsx`) is a row item, taking width from the page; the dashboard's holds its chat alone. A drag stops where `<main>` reaches its floor, `min(320px, 50%)` of the row (`PAGE_MIN_WIDTH`); on a narrower window it shrinks to its minimum first, leaving the stored width alone. Its state is `useRightSidebar` (`src/lib/right-sidebar.tsx`), persisted **per mode** (open state and width); `usePersistedSize` re-reads when its key changes. **The `aside` does not scroll**; its contents own a scroller each.

## A failed write

**`FailedWriteNotice` shows every failed mutation**, and any write the user started that its caller reports with `reportHostActionError`, a copy included: `__root.tsx` mounts it beside the frame, and it portals above the dialogs. It draws `AppError.failedWrite`. **A view opts out only of the refusals it draws, for every caller**: of all of them through `useMutationShowingOwnError` or `SHOWS_OWN_ERROR`, of some by their codes with `showsOwnRefusals`.

## The bell

**`NotificationsProvider`** (in `AppLayout`, inside `IncidentsProvider`) holds the one `notificationCollectionWatch`, the mark-read sends and the OS notification's press. Its hooks are null until the `Bookmark` and hold the last map through a reconnect.

**The bell** (`app-bar/notification-button.tsx`) dots the loudest unread severity, labelled by `summaryLine`, and opens a popup whose *View all notifications* opens the inbox (`notifications/dialog.tsx`): a list and a detail pane. **Opening either marks nothing.** An inbox press selects a row; its incident badge opens the incident. A popup or OS press waits for the lists and follows `followTarget`: the Incidents dialog, or the inbox on the row. An OS press with no id, or naming one a live list lacks, opens the inbox. **Every view a notification leads to marks it read once drawn.**

## Window frame

**The window frame is per-platform** (macOS native / Windows frameless-opaque / Linux frameless-transparent). `WindowFrame` (`components/primitives/window-frame.tsx`, at `__root.tsx`) paints Linux's border and shadow. `WindowResizeHandles` is its **sibling**, never a child — the frame's `contain: paint` would clip it. `main.tsx` adds `<html class="frameless">` on Linux only. **Full-height screens use `min-h-(--app-min-h)`, never `min-h-svh`.** Maximized Linux goes full-bleed (`useWindowMaximized`). → [ADR: per-platform window chrome](../../../docs/adr/2026-08-09-per-platform-window-chrome.md).

Off macOS there is no native menu bar: `AppMenu` (`app-bar/menu.tsx`), or the onboarding screen before it mounts, registers `Ctrl/Cmd+N`/`Q` through `useAppShortcuts` (`src/lib/app-shortcuts.ts`), and `WindowControls` draws the caption buttons. They and the omnibox wear `APP_BAR_HOVER_CLASS` from `src/lib/control-style.ts`: the app bar imports `window-controls.tsx` and `context-omnibox/`, so neither imports from `app-bar/`.
