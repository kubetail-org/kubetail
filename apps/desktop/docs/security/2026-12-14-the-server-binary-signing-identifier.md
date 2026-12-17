# Security record — the server binary's signing identifier, 14 December 2026

**Subject:** the binary the host starts, and every package installs, is `kubetail-server`. On
macOS a binary's name is its signing identifier, and every keychain item the server stores trusts
its designated requirement, which names that identifier. The identifier is the boundary every
macOS credential is bound to. The decision is
[ADR: each component keeps its files in a subfolder of the shared roots](../adr/2026-12-14-each-component-keeps-its-files-in-a-subfolder-of-the-shared-roots.md);
the earlier record is [macOS credentials bound to the signed Local-Server](2026-12-10-macos-credentials-bound-to-the-signed-local-server.md);
the living model is [credentials.md](../security-model/credentials.md) (CRED-34).

## What changes

- **The designated requirement names `identifier "kubetail-server"`** under the team in
  `APPLE_DEVELOPER_TEAM_ID`. `scripts/build-server.go` writes `kubetail-server-<triple>`, Tauri's
  `externalBin` bundles it as `Contents/MacOS/kubetail-server`, and `release-desktop.yml` fuses the
  two slices under that name.
- **The release pins it.** `scripts/check-macos-app.sh` fails the release when the server in the
  signed `.app` is not identifier `kubetail-server` under the team, or a slice's designated
  requirement is not Developer ID's default for it (`check-macos-app.bats`).

## What does not change

- **What an item trusts.** An item trusts one designated requirement, Developer ID's default for
  the binary that created it. Only the identifier in it moves.
- **The keyring service.** Items keep the service `Kubetail` (`Kubetail-<profile>` for a dev
  build), so on Linux and Windows a build finds the entries an earlier one saved.

## What it does not hold

- **An item an earlier build stored trusts `kubetail-sidecar`**, and the renamed binary cannot read
  it. A read that macOS refuses counts as no credential and never raises the system's password
  prompt, so the build starts signed out. A save replaces the item, as every save does
  (`TestASaveNeverUpdatesAnItemInPlace`), and the new item trusts `kubetail-server`. Nothing
  migrates or deletes the old item; it stays in the login keychain, readable by nothing but a
  binary that meets its old requirement.

## Hand check

On a signed, notarized release, on a Mac holding credentials an earlier release stored:

1. `codesign -dv Kubetail.app/Contents/MacOS/kubetail-server` shows identifier `kubetail-server`
   and the team.
2. The release starts signed out, and no system prompt appears.
3. Signing in stores a credential the next launch reads back with no prompt.
