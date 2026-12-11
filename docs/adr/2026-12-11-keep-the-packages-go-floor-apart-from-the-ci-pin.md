---
title: Keep the packages' Go floor apart from the CI pin
date: 2026-12-11
scope: repo
status: Accepted
amends:
  - 2026-12-04-move-the-repo-to-go-1-27.md
---

# Keep the packages' Go floor apart from the CI pin

## Context

[Move the repo to Go 1.27](2026-12-04-move-the-repo-to-go-1-27.md) pinned Go 1.27.4 everywhere,
the `go` line of every `go.mod` and `go.work` included, so each distro package's Go floor moved
with the CI pin.

In December 2026 the dependency audit failed on `main` (issue #2261). govulncheck found six
standard-library advisories in Go 1.27.4 that our code reaches, in `net/http`, `encoding/json`
and `mime/multipart`. All six are fixed in 1.27.5. A distro's Go never downloads a newer
toolchain, so raising the `go` lines to 1.27.5 would fail every package build on a farm that
does not carry 1.27.5 yet. When 1.26.11 came out, several farms took weeks to ship it.

## Decision

The CI pin and the package floor are two separate versions:

- **The pin** is the patch CI builds and tests with and our own release artifacts ship. It lives
  in the `go-version` default in `.github/actions/setup-environment/action.yml` and in the
  `golang` images in the release Dockerfiles. It moves to every patch that fixes an advisory.
- **The floor** is the `go` line of every `go.mod` and `go.work`. It is the oldest patch of the
  pinned minor that every packaging farm carries. It rises when the farms do, not with each pin.

Each package template keeps reading its floor from the `go` line of `cli/go.mod` or
`apps/desktop/sidecar/go.mod`. This replaces "the floor moves with the pin" in the 1.27 ADR;
the rest of that ADR stands.

## Alternatives considered

- **Raise the floor with the pin.** No package could build without the fix, but every farm
  that lags a patch would fail to build our packages until it catches up. That is the 1.26.11
  outage this repo moved to 1.27 to avoid.
- **Raise the floor to a farm's version per channel in each template.** That gives one floor
  per channel to track. Each one drifts from the `go` line that the module itself states.

## Consequences

- Our release binaries and images are built with the patched Go.
- A distro package built on a farm whose Go is below the pin ships that Go's standard library,
  with the advisories the pin fixes. Whether to patch is up to the distro's Go. The audit on
  `main` checks the pin, not the floor, so it passes while such packages exist.
- The `go` lines and the `go-version` pin can differ. `make lint-repo-toolchains` checks the
  pin against the images, not against the `go` lines.

## Revisit when

An advisory is severe enough that no package should build without its fix. Then raise the floor
anyway, and let a lagging farm fail to build rather than ship it.
