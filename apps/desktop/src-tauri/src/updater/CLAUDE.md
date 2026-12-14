# src-tauri/src/updater — the updater

Every platform checks; macOS and Windows install, and Linux's notice links the release ([ADR](../../../docs/adr/2026-12-11-the-host-checks-for-updates-on-every-platform-and-the-webview-shows-its-offer.md)). A package manager's install checks nothing ([ADR](../../../docs/adr/2026-12-11-an-install-a-package-manager-owns-makes-no-update-check.md)): MacPorts builds without the `updater` feature, and a Linux channel's package installs `PACKAGE_MANAGER_MARKER`. Also owns the `*-update-*.sh`, `check-release-published.sh` and `check-signing-policy-current.sh` scripts and the workflows that run them; the scripts take the product, `cli` or `desktop`, and serve the CLI's publication too. → ADRs: [ML-DSA-87 and ECDSA P-384 pairs](../../../docs/adr/2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md), [a list of pairs](../../../docs/adr/2026-12-13-the-updater-trusts-a-list-of-update-key-pairs.md).

`install.rs` and `platform.rs` use `tauri-plugin-updater`, macOS/Windows-only. `platform.rs` and `linux.rs`, wiring alone, are in `.github/codecov.yml`'s `ignore`. The rest builds and is tested everywhere.

## The check

- **A release build checks one envelope** (`manifest::ENDPOINT`) at launch and every 12 hours by the wall clock, on an hourly tick, since Tokio's timers stop in sleep. A 404 or 403 is no update.
- **The envelope is DSSE's (`dsse.rs`), and `manifest::verify` requires a signature by each key of one pair `update-keys.json` lists before reading the payload**, then its type, the `stable` channel and a final version. A refused manifest fails like a network error. → [ADR](../../../docs/adr/2026-12-12-sign-update-manifests-in-a-dsse-envelope-and-describe-them-with-json-schema.md)
- A check over `CHECK_TIMEOUT` fails like any other. The check and the download send the Local Server's User-Agent (`client_builder`).
- **A manifest names no Linux target**, so Linux reads its version alone (`check_release`).
- **The tray's item and each window's notice are one state**, set under `Pending`'s lock (`change_offer`); never set one alone.

## The install

- **An update found becomes the tray's first item and follows each later check** (`Offer::checked`). A failed download, or one silent for `DOWNLOAD_STALL`, puts the offer back.
- **The download stops at the signed size and must match the signed SHA-512**; only then does `install::prepare` make the plugin's `Update`. Its minisign check, by the release's throwaway key, is no part of the trust.
- **The install stops the Local Server before it requests the restart** (`lib.rs::stop_for_install`), since nothing prevents a restart's `ExitRequested`. On Windows the plugin ends the process after starting `msiexec`, so `on_before_exit` runs the stop, `cleanup_before_exit` and `exited`.

## The keys and publishing

- **The release holds no update key**: it writes an unsigned manifest, and refuses placeholder keys first.
- **Only `publish-desktop-updates.yml`'s `sign` job reads the pairs' secrets**, with `main`'s code, once the release key pair's signatures over `SHA512SUMS` verify. `publish.yml` dispatches it on `main` when a final is published. It signs with each slot of secrets set ([`docs/update-keys.md`](../../../docs/update-keys.md)).
- **One envelope carries each signing pair's signatures.** `upload` takes only the envelope `sign` wrote in the same attempt, once `verify` accepts it, and moves the channel back only with `force`.
- **`check-channels-desktop.yml` checks the live envelope daily** (`updates-envelope`, `examples/check_update_manifest.rs`): a listed pair must verify it, its payload less `channel` must be the latest final's unsigned manifest, and each bundle must match. The examples are why `updater` is `pub`.
- `testdata/make-fixtures.sh` makes the fixtures, the CLI's too. **`schemas/` describes what each product's signer writes**: change both together.
