---
title: Move the repo to Go 1.27
date: 2026-12-04
scope: repo
status: Accepted
amended_by: 2026-12-11-keep-the-packages-go-floor-apart-from-the-ci-pin.md
---

# Move the repo to Go 1.27

## Context

The repo pinned Go 1.26.11, and every `go.mod`'s `go` line said `go 1.26.11`. Each distro package
takes its Go floor from that line, and a distro's Go never downloads a newer toolchain, so a farm
without 1.26.11 cannot build the package. Several farms lacked it in December 2026, while every
one carried Go 1.27.4:

| Channel | Go 1.27.4 | Go 1.26.11 |
|---|---|---|
| Launchpad (`ppa:longsleep/golang-backports`) | yes | no, stops at 1.26.10 |
| COPR (Fedora 45) | yes, the default | no |
| OBS (Leap, Tumbleweed) | yes | no |
| AUR (Arch) | yes | no |
| Alpine 3.25, edge | yes | no |
| Homebrew | yes | no |
| MacPorts | `go-1.27` | `go-1.26` |
| Nix (nixpkgs 26.05) | `buildGo127Module` | no, 1.26.10 |
| Gentoo | testing only | testing only |

[The Launchpad builds take Go 1.27 from longsleep's PPA](../../apps/desktop/docs/adr/2026-12-04-the-launchpad-builds-take-go-1-27-from-longsleeps-ppa.md)
worked around the first row alone, and left the PPA building with a different Go than CI. Issue
#2004.

## Decision

The repo pins Go 1.27.4: the `go-version` default in `.github/actions/setup-environment/action.yml`,
the `golang` images in the release Dockerfiles, and the `go` line of every `go.mod` and `go.work`,
`tools/` and `apps/desktop/sidecar/` included. Each package template keeps reading its Go floor from
the `go` line of `cli/go.mod` or `apps/desktop/sidecar/go.mod`, so the floor moves with the pin.

This replaces the Launchpad ADR's "the repo, CI and the other packages stay on Go 1.26". Its
Build-Depends on `golang-1.27-go` stand, now matching CI.

## Alternatives considered

- **Stay on 1.26 and work around each farm.** Each workaround is per channel, like the Launchpad
  one, and each leaves a package building with a Go CI never ran.
- **Lower the `go` lines to 1.26.10.** The `go` line would stop following the pin, and Nix's
  nixpkgs 26.05 and the farms without any 1.26 build would still fail.
- **Wait for the farms to ship 1.26.11.** Some have not in the weeks since it came out, and each
  later 1.26 patch can lag the same way.

## Consequences

- Every channel builds with the Go its farm ships, and with the minor version CI tests.
- Go 1.27 supports macOS 13 and later, so the CLI drops macOS 12. The desktop app already requires
  macOS 15.
- Gentoo stable has no Go 1.27. The GURU ebuild is testing-only, and `ACCEPT_KEYWORDS="~arch"`
  pulls a testing Go that meets its floor.
- A later 1.27 patch can outrun a farm as 1.26.11 did. The floor makes that fail at install time,
  but does not prevent it.

## Revisit when

A farm the packages build on carries no Go at the pinned patch.
