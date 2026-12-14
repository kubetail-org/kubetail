---
title: Pin the shared folder layout by its fixture, and keep the layout package internal
date: 2026-12-14
scope: host-contract
status: Accepted
---

# Pin the shared folder layout by its fixture, and keep the layout package internal

## Context

The Local Server and its host place Kubetail's folders from the same roots, each its own subfolder ([ADR: the server places Kubetail's folders itself](../../../apps/desktop/docs/adr/2026-11-23-the-local-server-places-kubetails-folders-itself.md)). The Local Server's code is `internal/app/layout`. The Tauri host reimplements it in Rust (`src-tauri/src/paths.rs`), and both test against one fixture, `internal/app/layout/testdata/layouts.json`.

Three of the desktop's developer scripts, `run-tauri-dev.go`, `clean-dev-data.go` and `uninstall-desktop.go`, also need the layout: they find a dev profile's or a release's folders to run, clear or delete them. They import `internal/app/layout`, so they live in `local-server/scripts/`, inside the server's module, though they belong to the app.

The Local Server is meant to serve more than one host app ([ADR: give the Local Server a top-level folder](../../../docs/adr/2026-12-14-give-the-local-server-a-top-level-folder.md)). Writing down its contract with a host ([`host-contract.md`](../host-contract.md)) raised the question of whether `layout` is part of it.

## Decision

**The fixture is the contract; the Go package is the Local Server's own.** A host matches `layouts.json`, in whatever language it is written, and a change to where a folder lands changes the fixture, the Local Server and every host in one commit. `internal/app/layout` stays internal.

The desktop's three developer scripts stay in `local-server/scripts/`, beside the package they import. `make clean-desktop-data` and `make uninstall-desktop` run them with `go -C local-server`, and `pnpm tauri:dev` runs `run-tauri-dev.go` the same way.

## Alternatives considered

**Make `layout` a public package, `local-server/layout`, and move the scripts to `apps/desktop/scripts/`.** The scripts would then need a Go module of their own in `apps/desktop/`, with a `replace` of the Local Server's module and a `go.sum` that follows every server dependency `layout` pulls in. A public package is also a Go API that other modules may come to depend on, beside the fixture that already pins the same thing. It trades a script's location for a second contract and a third Go module.

**Copy the layout into the scripts.** Two Go copies of one layout, kept in step by hand, which is the drift the fixture exists to stop.

## Consequences

A host in any language has one thing to match, and its tests read the same file the Local Server's do. The Local Server can change how `layout` is built without a host noticing, as long as the fixture holds.

`local-server/scripts/` holds scripts that belong to the desktop app. Their names say so, and `local-server/CLAUDE.md` says why they sit there.

## Revisit when

A second host app needs the layout from Go, or the desktop gains a Go module of its own for another reason.
