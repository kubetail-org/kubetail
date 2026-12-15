---
title: The forwarder of a command outside the sandbox lives in outside
date: 2026-12-10
scope: local-server
status: Accepted
---

# The forwarder of a command outside the sandbox lives in outside

## Context

[Start every process outside the sandbox through one function](2026-12-10-start-every-process-outside-the-sandbox-through-one-function.md)
put the start in `internal/run/outside`, but the forwarder that `outside.Command` starts stayed in
`internal/run/sandbox`. It was an "outside" mode of `sandbox-init`, chosen by `--control` and
`--started`, so it could reuse `sandbox-init`'s flag parsing and a few helpers. Its command line
came from `sandbox.OutsideArgs`, and the forwarder itself was `sandbox/forward_outside_unix.go`.

That split put code that confines nothing in the package that confines a run. A reader looking for
how an unconfined process starts had to know to look in `sandbox`. #2231 adds the macOS disclaim,
which the forwarder calls. In `sandbox` it would add more unconfined code there, and `sandbox`
cannot import `outside`, which imports `sandbox`.

## Decision

**The forwarder of a command outside the sandbox is `kubetail-local-server outside-init`, in
`internal/run/outside`** (`forward_unix.go`, with `forward_linux.go`, `forward_darwin.go` and
`waitexited_darwin*.go`). `outside.Main` dispatches it. `main` calls it right after `sandbox.Main`
and before `scrubExecEnvironment`, whose re-exec would otherwise swallow it. Every test binary that
starts a command through `outside.Command` calls `outside.Main` from its `TestMain`.
`sandbox-init` has no outside mode and no `--dir`; it is a sandboxed run's forwarder alone.
`outside` no longer imports `sandbox` outside its tests.

**The helpers both forwarders used are copied, not shared.** `dropStops`, `codeOf` and `fail` are
a few lines each, and the exit code 125 is a constant. `reap` and `waitExited`, with its darwin cgo
and nocgo versions, were used only by the outside forwarder, so they moved.

## Alternatives considered

- **Leave the forwarder in `sandbox`.** It keeps one flag parser for both, but leaves unconfined
  code, the disclaim included, where a reader expects only confinement.
- **Move the shared helpers to a leaf package under `internal/run` that both import.** It would
  hold three small functions and a constant. The two forwarders already differ in their failures:
  one says why on stderr, the other on its started pipe. A package for so little would tie them
  together without saving any logic.

## Consequences

Each forwarder has its own subcommand, flags and tests, so a change to one cannot reach the other.
The copied helpers can drift apart. That is acceptable: each forwarder's tests pin its own
behaviour, such as an exit of 128 plus the signal and 125 for its own failure.

A binary that starts a command outside the sandbox must call `outside.Main` before it reads its
own flags. A test binary that forgets it fails its tests on the first start, since the forwarder
then runs the test suite instead.
