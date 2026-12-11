---
title: Sync a localStorage key across windows where every window must agree
date: 2026-12-11
scope: frontend
status: Accepted
---

# Sync a localStorage key across windows where every window must agree

## Context

Every Kubetail window's webview shares one `localStorage`.
[Keep the chrome's shape as an app-wide default in localStorage](2026-10-17-chrome-shape-is-an-app-wide-default-in-localstorage.md)
writes the sidebars' widths and open flags there with no live sync between windows, which suits
them: resizing one window should leave the others alone. That record reads as a rule for all of
`localStorage`, and it was written for chrome shape alone.

The update notice is the first state that fits neither store as they stood. Its × hides one
version's notice for good
(→ [the host checks for updates on every platform](2026-12-11-the-host-checks-for-updates-on-every-platform-and-the-webview-shows-its-offer.md)).
Only the webview reads a dismissal: the host keeps offering the update in the tray whatever the
webview hides. Yet every open window draws the notice, so a dismissal in one window that leaves
it standing in another reads as a bug.

## Decision

**State that only the webview reads lives in the webview**, in `localStorage`, under a key
`storageKey` forms. `host.json` holds what the user set as a setting and what the host reads.

**A key every window must agree on at once is re-read on the `storage` event.** The browser
fires it in each window but the one that wrote, so the writer sets its own state and the others
follow. `useShownUpdateOffer` (`src/lib/update-offer.ts`) is the first: it re-reads
the offered version's `kubetail:update-dismissed-<version>` when the event names a key of that
prefix, or names none, which is a cleared store. It reads the key again once it listens (`useSyncExternalStore`), so a write made
while a window loads is not missed.

**Chrome shape stays unsynced**, as its record decides. Whether a key syncs is chosen per key,
by whether two windows that disagree about it look wrong.

## Alternatives considered

**Keep the dismissal in `host.json`.** Every write to it is already broadcast to every window,
so the sync would come free. The host would then store a value it never reads, in a file meant
for the user's settings, and each webview-only value that needed a sync would grow that file.

**Have the host own the dismissal**, behind a command, filtering what it sends to the notice.
It moves a decision about what one surface draws into the process that draws nothing, and the
tray, which ignores a dismissal, would need the unfiltered offer beside it.

**Leave each window to its own reload.** The notice is drawn in every app window, so the user
would dismiss it once per window.

## Consequences

- A webview-only value needs no host change to be shared and synced.
- The sync rests on each engine delivering `storage` events between the app's windows. WebView2
  runs every window in one browser process. WKWebView and WebKitGTK give each window a web view
  of its own, and delivery between them is unverified. Where an event does not arrive, the other
  window follows at its next load, which is how an unsynced key behaves.
- A synced key's reader handles a value another window wrote, so it validates what it reads, as
  every `kubetail:*` key's reader does.

## Revisit when

An engine the app ships on does not deliver `storage` events between windows, and a synced key
needs every window to agree. The host's broadcast is then the carrier.
