---
title: The PPA publishes for Ubuntu 26.10 and drops 25.10
date: 2026-12-05
scope: repo
status: Accepted
amends:
  - [Ubuntu gets the app from the Kubetail PPA, built from source](2026-12-04-ubuntu-gets-the-app-from-the-kubetail-ppa-built-from-source.md)
---

# The PPA publishes for Ubuntu 26.10 and drops 25.10

## Context

`ppa:kubetail/kubetail` carries `kubetail-cli` for `jammy noble questing resolute` and
`kubetail-desktop` for `noble resolute`. Ubuntu 26.10 (`stonking`) was released on 2026-10-15 and
is supported until 2027-07-15. Ubuntu 25.10 (`questing`) reached end of life on 2026-07-09. The
dates are from Ubuntu's release calendar in Debian's `distro-info-data`. Issue #2069.

The desktop package builds with `rustc-1.97` and `cargo-1.97` from the series' archive. On
2026-12-05 stonking's archive carried:

| Component | Rust                                      |
| --------- | ----------------------------------------- |
| main      | `rustc-1.97` (`1.97.1+dfsg-0ubuntu1`)     |
| universe  | `rustc-1.95`, `rustc-1.96`                |

`cargo-1.97` and `rustc-1.97` are built for amd64 and arm64. Both packages take Go from
`ppa:longsleep/golang-backports`; stonking's own `golang-1.27` is 1.27.1, older than the `go`
lines.

## Decision

The PPA publishes for the series Ubuntu supports:

- `kubetail-cli` for **jammy, noble, resolute and stonking**.
- `kubetail-desktop` for **noble, resolute and stonking**. stonking builds with the same
  `rustc-1.97` as noble and resolute, so `control.tmpl` and `rules` do not change.

`check-channels-cli.yml` installs the CLI on each of those series and not on questing.
`check-builds-desktop.yml` keeps building the desktop package on noble alone.

## Alternatives considered

- **Keep uploading to questing.** Ubuntu ships no security updates for it, and each upload costs a
  build and PPA space for a series users should leave.
- **Delete questing's packages from the PPA.** A questing machine would lose the package it has.
  The packages stay; they get no new versions.
- **Test the desktop build on stonking too.** It uses the same Rust as noble on a newer system,
  as resolute does, and the check already builds on noble.

## Consequences

- stonking users install the CLI and the app with `apt`. questing users keep the last version
  they installed, with no updates.
- stonking's build is not tested before an upload. A stonking-only failure shows up on Launchpad.
- A stonking build waits until longsleep's PPA carries the `go` line's Go for stonking.
- Ubuntu 27.04's release and 26.10's end of life change the series lists again.

## Revisit when

Ubuntu releases or retires a series, or stonking's archive drops `rustc-1.97`.
