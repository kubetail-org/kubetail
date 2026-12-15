# Security record — the Local Server binary's signing identifier, 15 December 2026

**Subject:** the binary the host starts, and every package installs, is `kubetail-local-server`.
On macOS a binary's name is its signing identifier, and every keychain item the server stores
trusts its designated requirement, which names that identifier. The decision is
[ADR: name the Local Server's binary kubetail-local-server](../adr/2026-12-15-name-the-local-server-binary-kubetail-local-server.md);
the earlier record is [the server binary's signing identifier](2026-12-14-the-server-binary-signing-identifier.md);
the living model is [credentials.md](../security-model/credentials.md) (CRED-34).

## What changes

- **The designated requirement names `identifier "kubetail-local-server"`** under the team in
  `APPLE_DEVELOPER_TEAM_ID`. `scripts/build-server.go` writes `kubetail-local-server-<triple>`,
  Tauri's `externalBin` bundles it as `Contents/MacOS/kubetail-local-server`, and
  `release-desktop.yml` fuses the two slices under that name.
- **The release pins it.** `scripts/check-macos-app.sh` fails the release when the server in the
  signed `.app` is not identifier `kubetail-local-server` under the team, or a slice's designated
  requirement is not Developer ID's default for it (`check-macos-app.bats`).
- **The IPC endpoints in shared namespaces carry the name**: the named pipe
  `\\.\pipe\kubetail-local-server-<host pid>-<n>`, and the default socket
  `kubetail-local-server-<pid>.sock` in the temp folder. Each is still created owner-only.

## What does not change

- **What an item trusts.** An item trusts one designated requirement, Developer ID's default for
  the binary that created it. Only the identifier in it moves.
- **The keyring service.** Items keep the service `Kubetail` (`Kubetail-<profile>` for a dev
  build), so on Linux and Windows a build finds the entries an earlier one saved.
- **The Local Server's check of its host.** It still accepts only a peer signed as
  `com.kubetail.desktop` under the team (`local-server/internal/lib/ipc/hostcheck.go`).

## What it does not hold

- **An item an earlier build stored trusts `kubetail-server`**, and the renamed binary cannot read
  it. A read that macOS refuses counts as no credential and never raises the system's password
  prompt, so the build starts signed out. A save replaces the item, as every save does
  (`TestASaveNeverUpdatesAnItemInPlace`), and the new item trusts `kubetail-local-server`. Nothing
  migrates or deletes the old item.

## Hand check

On a signed, notarized release, on a Mac holding credentials an earlier release stored:

1. `codesign -dv Kubetail.app/Contents/MacOS/kubetail-local-server` shows identifier
   `kubetail-local-server` and the team.
2. The release starts signed out, and no system prompt appears.
3. Signing in stores a credential the next launch reads back with no prompt.
