---
title: Keep the dashboard chat's open tabs per window, outside the URL
date: 2026-12-16
scope: frontend
status: Accepted
amended_by: 2026-12-17-end-a-tabs-wait-when-its-pane-finds-the-chat-deleted.md
---

# Keep the dashboard chat's open tabs per window, outside the URL

## Context

The dashboard's right sidebar holds the chat. It is gaining a tab strip: the chats open in this
window, a new chat and a History button. Two pieces of state follow from it: which chat
the sidebar shows, and which chats have a tab.

Which chat the sidebar shows is already window state. It is the `chat` search param on `_app`
(→ [URL search params as window state](2026-08-09-url-params-as-window-state.md)): per window,
deep-linkable, and each change is a navigation that `HistoryNav`'s Back and Forward walk. That
record says new window-scoped state should follow the same pattern.

Every Kubetail window's webview shares one `localStorage` and has its own `sessionStorage`.
[Keep the chrome's shape as an app-wide default in localStorage](2026-10-17-chrome-shape-is-an-app-wide-default-in-localstorage.md)
puts the sidebars' widths and open flags in `localStorage`, as a default every new window starts from.

## Decision

The active chat stays the `chat` search param. The set of open tabs is the window's chrome, not
what it shows: an ordered list of chat ids in the window's `sessionStorage` under
`kubetail:dashboard-chat-tabs`. `DashboardChatTabsProvider` (`src/lib/dashboard-chat-tabs.tsx`)
holds it, mounted by `AppLayout` for the window's life, and every reader takes the one copy
through `useDashboardChatTabs`.

The URL wins. When the `chat` param moves to a chat with no tab, the chat gets one, so a deep
link, a History row and Back or Forward all open a tab, whether or not the right sidebar is open.
Closing a tab takes its id out of the set and deletes nothing. An id whose chat is gone leaves the
set only once the chat list is whole: its snapshot has landed and no change was dropped. The strip
draws only the window cluster's dashboard chats; the others stay in the set, hidden.

This amends the URL-params record: state that is chrome stays out of the URL even when it is per
window.

## Alternatives considered

**The URL.** The set is chrome, as a sidebar's width is. In the URL, every tab opened or closed
would be a navigation, and Back would walk each one before reaching the page the user came from.
`retainSearchParams` would also carry a growing list into every route.

**`localStorage`.** Every window shares it. Two windows would read and write one set, each
opening and closing the other's tabs. The chrome-shape record keeps `localStorage` for an
app-wide default, which a window reads and need not agree on; the tab set is one window's own.

**Component state alone.** A reload would lose the tabs.

## Consequences

Each window keeps its own tabs, and a reload keeps them. A new window starts with none, and the
tabs end with the window session.

The provider must see every move of the `chat` param and every deletion, whatever is drawn, so
it keeps a chat list watch of its own open for the window's life, in chat mode too, beside the
list's other readers. The chat pane and the chat list each open their own, since each needs a
list whose snapshot postdates its mount: a chat created a moment ago is then not read as deleted,
and a sandbox or network switch is confirmed by a fresh list. The window pays one more connection
and cold list for that.

A tab is added only when the `chat` param changes, not whenever it names a chat missing from the
set: closing the active tab drops its id before the navigation away lands.

A chat just created can reach the URL before the list. An id the param moves to before the list
holds it waits until the list holds it or its tab is closed, so a switch away in between keeps its
tab. The window keeps the wait in memory, so an id that names no chat stays in the set, hidden,
until the window reloads. The first complete list after a reload drops it, unless the URL still
names it. The active chat is never dropped as gone either. A deleted active chat's pane says it was deleted and waits for the user
to start a new one; until the URL moves, its id stays in the set, hidden.

The key is disposable, like every `kubetail:*` key: a bad value reads as an empty set, and a write the
store refuses leaves the set in memory for the window alone.
