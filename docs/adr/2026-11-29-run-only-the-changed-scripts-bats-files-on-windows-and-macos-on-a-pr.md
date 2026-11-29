---
title: Run only the changed scripts' bats files on Windows and macOS on a PR
date: 2026-11-29
scope: repo
status: Accepted
---

# Run only the changed scripts' bats files on Windows and macOS on a PR

## Context

[Run each OS once on a PR and the other platforms on main](2026-11-10-run-each-os-once-on-a-pr-and-the-other-platforms-on-main.md) kept `Shell · Test`, now `ci-repo.yml`'s `Test · Shell`, on one runner per OS on every PR. Each leg ran every bats file.

Starting a process is slow on Windows, so each test costs several times what it does on Linux. After #1717 added four bats files, `Test · Shell (windows)` took 517s, against 300s before and 189s for the same suite on Linux. A PR that changed one script waited on the whole suite.

The Windows leg is still worth having. CI runs `go-test.sh`, `cover-profile.sh`, `stress.sh` and `build-sidecar-for-host.sh` in bash on Windows runners, Windows developers run `make` in Git Bash, and the leg has caught real bugs (#1478).

## Decision

On a PR, `Test · Shell (linux)` runs every bats file, with `make test-repo FULL=1`. The Windows and macOS legs run `bash scripts/test-changed.sh repo`, against the PR's base: `bats_scope`'s files, each changed script's own bats file and those of the scripts that source it. They log the files they skip. A push to `main` or a dispatch runs every bats file on all three.

This replaces the earlier ADR's "`Shell · Test` on one runner per OS" on every PR for Windows and macOS. Its other legs are unchanged.

## Alternatives considered

**Drop the Windows and macOS legs on a PR, as the arm64 legs are dropped.** It saves the most time, but a break in a script CI runs on Windows would show up only after merge, when running that script's own bats file takes seconds.

**Split the Windows suite across several runners.** It cuts the wait but not the runner-minutes, and each runner pays for checkout, make and bats again.

**Make the slow bats files faster.** Worth doing file by file, but the cost is per process, so it grows again with every new test.

## Consequences

A PR that changes one script runs that script's bats files on Windows and macOS, in seconds. A PR that changes no script with a bats file runs no bats there.

A Windows- or macOS-only failure in a bats file the scope leaves out shows up on `main`, after merge. `bats_scope` follows a script that sources the changed one (`. scripts/<name>.sh`), not one that calls it with `bash scripts/<name>.sh`. A change to the `Makefile` alone runs no bats on Windows or macOS.

The two legs check out the full history, which the diff against the PR's base needs.

## Revisit when

A Windows- or macOS-only failure in a bats file reaches `main` that a full run on the PR would have caught.
