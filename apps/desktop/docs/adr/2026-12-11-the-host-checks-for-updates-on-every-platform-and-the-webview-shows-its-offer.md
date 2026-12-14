---
title: The host checks for updates on every platform, and the webview shows its offer
date: 2026-12-11
scope: cross-cutting
status: Accepted
---

# The host checks for updates on every platform, and the webview shows its offer

## Context

A release build on macOS and Windows checks `updates.kubetail.com` at launch and every 12 hours,
verifies each pair's signed manifest and offers a newer final as a tray item, "Update to Kubetail
X.Y.Z and Restart"
([the updater trusts ML-DSA-87 and ECDSA P-384 pairs](2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md)).
Someone who never opens the tray never sees it. Linux had no check at all: a hand-installed `.deb`
or `.rpm` never said it was out of date, even after a security fix (H-4a in `docs/TODO.md`,
issue #2274).

Each final's manifest is already on `updates.kubetail.com`, signed by both keys of a pair. The
host's check (`updater/check.rs`) and `manifest::verify` build and are tested on every platform;
only the install (`install.rs`, `platform.rs`) is macOS and Windows alone. A manifest names a
bundle per target and no Linux target. The webview has no network access and holds the whole
cluster surface, so it opens nothing outside the app itself.

## Decision

**The host is the one update checker, on every platform.** Linux runs the same schedule and the
same verification as macOS and Windows, and reads the verified manifest's version alone
(`check::check_release`): a final newer than the app is offered (`manifest::is_newer`). A debug
build and a build without the `updater` feature check nothing, as before. An install a package
manager owns checks nothing either
([an install a package manager owns makes no update check](2026-12-11-an-install-a-package-manager-owns-makes-no-update-check.md)).

**The webview shows the host's offer.** The offer is a state watch,
`update_offer_state_watch`, carrying `{version, action}` or `null` to each app window, at once
and on each change (`updater/offer_watch.rs`). `updater::offer` sets it and the tray's item in one
call, so the two never name different versions; the tray withdraws its offer while an install
runs, and so does the notice. Log windows do not show it.

**The notice is one quiet line under the app bar**: "Kubetail X.Y.Z is available", one action and
a dismiss (×).

- **macOS and Windows: Restart to Update**, the `install_update` command, which runs exactly what
  the tray's item runs.
- **Linux: Download**, the `open_release_page` command, which opens the release's page in the
  system browser. The command takes no URL and no version: the host builds the page's URL from the
  version it offers, as `open_account_url` names its own.
- **× hides that version for good, in every window**, in the webview's `localStorage`
  (a key per version, `kubetail:update-dismissed-<version>`). A dismiss is one write, which no
  other window's dismiss can undo, and a release put back to a dismissed final does not bring its
  notice back. Any other version shows the notice. Only the webview
  reads a dismissal, and the tray's item ignores it, so it stays out of `host.json`; the other
  open windows hear of it by the `storage` event
  (→ [sync a localStorage key across windows](2026-12-11-sync-a-localstorage-key-across-windows-where-every-window-must-agree.md)).

**There is no switch to turn the check off yet.** It is a follow-up in `docs/TODO.md`.

## Alternatives considered

- **The Local Server checks and publishes the answer on the GraphQL surface**, as H-4a first proposed.
  It would put a second implementation of the manifest's verification in Go, beside the host's,
  and a second path to `updates.kubetail.com` with its own User-Agent and failure handling. The
  host already runs the check on two platforms; running it on the third is one more caller.
- **A tray item on Linux.** Linux's trays vary by desktop, some show none, and the item's whole
  point there would be a link. The notice reaches every user who opens a window.
- **An event plus a "read the offer" command**, the shape `host.json` uses. A state watch sends a
  page that has just loaded the current value on subscribe, so it needs no second command, and it
  is the shape `os_notification_permission_state_watch` already uses.
- **The webview picks its action by sniffing the platform.** The host knows whether it installs,
  so it says so in the frame; the webview draws what it is sent.
- **A setting that turns the check off, now.** It needs a `host.json` key, a Settings row and a
  decision on what an off check means for the tray. The notice is useful without it, and a check
  sends nothing but the request and the User-Agent.

## Consequences

- A direct Linux install contacts `updates.kubetail.com` at launch and every 12 hours, as macOS
  and Windows do. The request carries the Local Server's User-Agent and nothing else.
- A pre-release build is offered the final it precedes; a pre-release is never offered, since
  `manifest::verify` refuses one.
- The tray and the notice share one state. A new place that withdraws or restores the offer goes
  through `updater::offer`, or the two drift.
- Three host commands grow the app window's capability: `update_offer_state_watch`,
  `install_update` and `open_release_page`. None takes an argument the host acts on.
- A dismissed version is per profile, shared by every window, and lost with the webview's
  storage, which shows the notice once more.

## Revisit when

Users ask to turn the check off, or Linux gains an install path the app may update itself (an
AppImage or a Flatpak the app owns).
