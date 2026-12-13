---
title: The Launchpad builds take Go 1.27 from longsleep's PPA
date: 2026-12-04
scope: repo
status: Accepted
amended_by: [Move the repo to Go 1.27](../../../../docs/adr/2026-12-04-move-the-repo-to-go-1-27.md)
amends:
  - [Ubuntu gets the app from the Kubetail PPA, built from source](2026-12-04-ubuntu-gets-the-app-from-the-kubetail-ppa-built-from-source.md)
---

# The Launchpad builds take Go 1.27 from longsleep's PPA

## Context

The repo pins Go 1.26.11, and every `go.mod`'s `go` line says `go 1.26.11`. The PPA's packages,
`kubetail-desktop` and `kubetail-cli`, build with `golang-1.26-go` from
`ppa:longsleep/golang-backports`. longsleep published Go 1.27.4 on 2026-11-10, the day Go 1.26.11
came out, but its 1.26 builds are still at 1.26.10. `check-builds-desktop.yml`'s Launchpad jobs could
not install the Build-Depends `golang-1.26-go (>= 1.26.11)`, and an upload would sit in dependency
wait. Debian's Go never downloads a newer toolchain, so `kubetail-cli`'s build on 1.26.10 stops
at the `go` line too. Issue #2001.

Go builds a module with any toolchain at least as new as its `go` line, so Go 1.27 builds both.

## Decision

Both packages Build-Depend on `golang-1.27-go` and put `/usr/lib/go-1.27/bin` first on `PATH`.
`kubetail-desktop` keeps its floor at the archive's `go` line: `golang-1.27-go (>= ${GO_VERSION})`.
The repo, CI and the other packages stay on Go 1.26.

## Alternatives considered

- **Wait for longsleep's 1.26.11.** It has not come in the weeks since 1.27.4 did, and each later
  1.26 patch can lag the same way. The check stays red and the PPA gets no release meanwhile.
- **Lower the `go` lines to 1.26.10.** The `go` line would stop following the pin, and a module
  could not use a fix from the pinned patch.
- **Upgrade the repo to Go 1.27 everywhere.** That changes every toolchain pin, image and distro
  package at once, to fix one PPA. It is a separate change.

## Consequences

- The PPA's packages build with a different Go than CI, the release binaries and the other
  distros' packages.
- longsleep's newest 1.27 patch can lag too, but it starts out ahead of the 1.26 pin.
- A Go 1.27 behaviour change reaches Ubuntu users before CI tests it.

## Revisit when

The repo moves to Go 1.27, or a `go` line outruns longsleep's newest 1.27.
