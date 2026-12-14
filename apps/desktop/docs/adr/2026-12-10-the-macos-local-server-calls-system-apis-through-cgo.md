---
title: The macOS Local Server calls system APIs through cgo
date: 2026-12-10
scope: local-server
status: Accepted
---

# The macOS Local Server calls system APIs through cgo

## Context

The Local Server was built with `CGO_ENABLED=0` on every platform. On macOS it kept credentials through
`zalando/go-keyring`, which runs `/usr/bin/security`. A Keychain item trusts the program that
created it, so every item trusted `security`, and any process of the user could read it back with
no prompt. Storing an item that trusts the Local Server, and checking the code signature of the process
that connects to it, both need Security.framework, which Go reaches only through cgo.

The release builds each macOS architecture on a macOS runner of its own, so the host's clang
targets the binary's architecture and no cross-compiler is needed. A developer in the Linux sandbox
still vets and compiles the darwin build, with cgo off.

## Decision

`scripts/build-server.go` builds a macOS target with `CGO_ENABLED=1` and every other with `0`.
Xcode's compiler and linker otherwise stamp the runner's macOS as the binary's minimum, so the
script passes them the bundle's `minimumSystemVersion` (`tauri.conf.json`). It appends
`-mmacosx-version-min` to `CGO_CFLAGS` and `CGO_LDFLAGS`, the caller's or Go's default. Go's build
cache keys on those, so a changed minimum rebuilds. The files that call Security.framework are
`darwin && cgo`: `oskeyring/keychain_darwin.go` and `ipc/hostcheck_darwin.go`.

A darwin build without cgo compiles, `debug` or not. Its keyring answers `ErrUnavailable` to
every call (`keychain_nocgo_darwin.go`), so it keeps no credential, and it never falls back to
`security`. Its host check is the pid alone. `scripts/build-server.go` sets `CGO_ENABLED=1` for
every macOS target, so a release build without a C compiler fails rather than ship it.

A `debug`-tagged macOS build with cgo (`pnpm tauri:dev`, `make build-desktop-server-dev`) keeps
go-keyring. A dev build is signed ad hoc, by its hash, so an item trusting it would prompt after
every rebuild, and it already stores under its own service name. CI's darwin vet job vets and
staticchecks it as a build of its own (`scripts/lib/go-builds.sh`), and
`make test-local-server-keyring` tests it there, beside both cgo-free builds.

CI vets darwin on a macOS runner, with cgo on (`ci-desktop.yml`), and staticchecks darwin's builds
there with the unused-code check off. Staticcheck's Linux job checks every build at once, darwin's
through the cgo-free files, with the unused-code check on: the code the cgo files share with the
rest is used by tests on every platform. The coverage run's macOS leg builds with cgo, as the
release does. `scripts/check-macos-app.sh` checks that each slice of the shipped Local Server runs on
the bundle's minimum macOS.

The toolchain pin does not cover Xcode's clang. The runner image's Xcode builds the C side, which
is a few calls into system frameworks whose ABI Apple keeps stable.

## Alternatives considered

- **A `darwin && !cgo` file that does not compile.** A cgo-free build could then never ship, but
  every darwin check from Linux would fail too, a developer's `GOOS=darwin go vet` included. The
  release assertion guards the same thing.
- **Calling Security.framework without cgo**, through `purego` or hand-written trampolines. It adds
  a dependency or unsafe code that is harder to review than a few lines of C.
- **Running every build's staticcheck on macOS**, so the unused-code check sees the cgo files. It
  moves the costliest Go check onto the costliest runner for two small files.
- **Merging a macOS staticcheck run into the Linux one** through an artifact. It keeps the
  unused-code check whole, at the cost of a dependency between jobs.
- **A helper binary in Swift or Rust that holds the credentials.** It needs a second signed binary,
  its own IPC and its own host check.

## Consequences

- cgo changes neither the DNS resolver nor `os/user` on macOS: Go calls libSystem for both there,
  with cgo or without.
- A darwin file that calls C is checked only on macOS. From Linux, `GOOS=darwin` compiles the
  `!cgo` files in their place.
- No unused-code check sees inside the cgo files: the macOS run turns it off, and Linux compiles
  the cgo-free files in their place.
- The darwin vet runs on a macOS runner, which is slower and costs more than a Linux one.
- #2231 (privacy permissions of the processes Kubetail starts) reuses this setup.

## Revisit when

Go gains a supported way to call system frameworks without cgo, or the CLI starts to run the
Local Server, whose darwin build is cross-compiled from Linux today.
