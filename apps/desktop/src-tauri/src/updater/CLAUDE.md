# src-tauri/src/updater — the updater

Every platform checks; macOS and Windows install, and Linux's notice links the release ([ADR](../../../docs/adr/2026-12-11-the-host-checks-for-updates-on-every-platform-and-the-webview-shows-its-offer.md)). A package manager's install checks nothing ([ADR](../../../docs/adr/2026-12-11-an-install-a-package-manager-owns-makes-no-update-check.md)): MacPorts builds without the `updater` feature, and a Linux channel's package installs `PACKAGE_MANAGER_MARKER`. Also owns the `*-update-*.sh`, `check-desktop-release-published.sh` and `check-signing-policy-current.sh` scripts and the workflows that run them. → [ADR: the updater trusts ML-DSA-87 and ECDSA P-384 pairs](../../../docs/adr/2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md).

`install.rs` and `platform.rs` use `tauri-plugin-updater`, macOS/Windows-only. `platform.rs` and `linux.rs`, wiring alone, are in `.github/codecov.yml`'s `ignore`. The rest builds and is tested everywhere.

## The check

- **A release build checks each pair's envelope** (`update-keys.json`) at launch and every 12 hours by the wall clock, on an hourly tick, since Tokio's timers stop in sleep. Current pair first, then the standby, absent until promoted: a 404 or 403 is no update. The first update found wins (`check_each`).
- **`manifest::verify` checks both signatures of one pair before reading the bytes**, then `format`, the `stable` channel, the pair's id and a final version. A refused manifest fails that pair's check like a network error.
- A check over `CHECK_TIMEOUT` fails like any other. The check and the download send the sidecar's User-Agent (`client_builder`).
- **A manifest names no Linux target**, so Linux reads its version alone (`check_release`).
- **The tray's item and each window's notice are one state**, set under `Pending`'s lock (`change_offer`); never set one alone.

## The install

- **An update found becomes the tray's first item and follows each later check** (`Offer::checked`). A failed download, or one silent for `DOWNLOAD_STALL`, puts the offer back.
- **The download stops at the signed size and must match the signed SHA-512**; only then does `install::prepare` make the plugin's `Update`. Its minisign check, by the release's throwaway key, is no part of the trust.
- **The install stops the sidecar before it requests the restart** (`lib.rs::stop_for_install`), since nothing prevents a restart's `ExitRequested`. On Windows the plugin ends the process after starting `msiexec`, so `on_before_exit` runs the stop, `cleanup_before_exit` and `exited`.

## The keys and publishing

- **The release holds no update key**: it writes an unsigned manifest, and refuses placeholder keys before the draft.
- **Only `publish-desktop-updates.yml`'s `sign` job reads the pairs' secrets**, with `main`'s code, after the release key pair's signatures over `SHA512SUMS` verify. `publish.yml` dispatches it on `main` when a final is published. The standby is offline ([`docs/update-keys.md`](../../../docs/update-keys.md)).
- **`upload` leaves the bucket holding exactly the envelopes `sign` wrote in the same attempt**, and moves the channel back only with `force`.
- **`check-channels-desktop.yml`'s `updates` job checks the live envelopes daily** with `examples/check_update_manifest.rs`, through `check::fetch`, `manifest::verify` and `download::download`: the current pair's must offer the latest final, and every bundle must match. It is why `updater` is `pub`.
- `testdata/make-fixtures.sh` makes the fixtures.
