---
title: Give the Local Server a top-level folder
date: 2026-12-14
scope: repo
status: Accepted
---

# Give the Local Server a top-level folder

## Context

[Keep one folder per component](2026-11-17-one-folder-per-component.md) gives each component one top-level folder, and puts the apps under `apps/`. Kubetail Desktop then arrived as three parts under `apps/desktop/`: a React webview, a Rust host and a Go sidecar at `apps/desktop/sidecar`, a module outside the root `go.work`.

In December 2026 the sidecar was renamed in what users and the files on their machine see: its binary became `kubetail-server`, its folders and sockets `server`, and its name in prose the Local Server. The folder, the Go module, its packages, the make targets and CI still said `sidecar`, in about 7,800 places, so the code and the product disagreed.

The Local Server is meant to serve more than the desktop app. How the repo will hold the other parts more than one app may share is not yet known.

## Decision

**The Local Server moves to `local-server/`, beside `cli/` and `dashboard/`, and its module path becomes `github.com/kubetail-org/kubetail/local-server`.** The name is the one its guides and the webview use, and tells it from the repo's other servers (`cluster/api`, the Dashboard). It stays outside the root `go.work`, keeps a `go.work` of its own, and keeps taking no fsnotify pin ([Leave the desktop sidecar outside the fsnotify pin](2026-11-25-leave-the-desktop-sidecar-outside-the-fsnotify-pin.md) holds for it at its new path). It still ships only inside Kubetail Desktop and is released by the `desktop/v*` tag.

No folder groups it with other parts yet. One folder has nothing to group, and the layout of parts still to be written is decided when they have code.

Everything named for the sidecar takes the Local Server's name: the make targets and `*-changed.sh` areas (`desktop-server`), the CI jobs, caches and artifacts, the `KUBETAIL_SERVER_*` variables, the host's `services/server` module and `ServerService`, and the prose. The webview, the host, the protos and the packaging stay in `apps/desktop/`. The vendored source archive carries `local-server/` beside `apps/desktop/`, at the paths they have in the repo.

These keep the old name. Kubernetes sidecar containers, a different concept. ADRs and dated security records, which are append-only. The `'sidecar'` value of `tool_calls.runs_on` in `app.db`, which a shipped migration's CHECK allows and which a new migration would have to rewrite on every user's machine.

This amends the earlier ADR: a part more than one app is meant to run has a folder of its own, outside any one app's.

## Alternatives considered

**Rename in place, to `apps/desktop/server`.** It keeps a server meant for more than one app inside one app's folder.

**`server/`.** The repo has several servers, and `server` alone does not say which.

**`core/local-server`, the first of a folder of shared parts beside `apps/`.** It commits to a layout for parts that do not exist yet. Moving a top-level folder into a group later is a rename like this one.

**Put the Local Server in the root `go.work`.** A workspace resolves one version of each dependency, so it would force the fsnotify pin and the other modules' dependency graph on the server, which shares no code with them.

**Give the Local Server its own release tag.** It ships inside the desktop app alone, so a tag of its own would version something no one installs by itself.

## Consequences

The server's code, guides and tests are found under `local-server/`, and its CI path filter no longer overlaps `apps/desktop/**`. The desktop's checks span two folders: `make lint-desktop`, `vet-desktop` and `test-desktop` cover both, the `desktop` path filters list `local-server/**`, and so does the Desktop component in `.github/codecov.yml`, which the desktop's coverage gate reads.

Paths that counted folders broke silently and were fixed with the move: the dev profile's root, `run-tauri-dev.go`'s, the build script's, codegen's, protoc's and the host's layout fixture's. Each reads a path relative to the module, so the next move breaks them the same way.

Codecov's `desktop-server-*` flags start with no history. Packages built from the vendored archive (Launchpad, COPR, OBS, GURU, MacPorts, AUR) read `local-server/go.mod` and run `go run scripts/build-server.go` from `apps/desktop/`; a recipe outside this repo that still runs `build-sidecar.go` fails until it follows.

## Revisit when

A second part comes to be shared by more than one app, which decides how shared parts are laid out, or Kubetail Cloud runs the Local Server's code, which would make `local-server` the wrong name.
