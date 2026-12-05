---
title: Spell out a job's matrix values in its name
date: 2026-12-05
scope: repo
status: Accepted
---

# Spell out a job's matrix values in its name

## Context

[Name workflow jobs verb first](2026-11-19-name-workflow-jobs-verb-first.md) puts a matrix job's values in parentheses after its name, and left most of them to GitHub: a `name:` with no `${{ }}` expression gets the job's matrix values appended.

What GitHub appends depends on how the matrix is written. It appends the values of the top-level keys, and every value of a matrix built from `include:` alone, config keys such as `runner` and `triple` included. It never appends an `include:` key that extends a combination, such as an `os` set per package manager. Renaming the `check-builds-*` and `check-channels-cli` jobs (#2053) hit all three cases: some names gained runner names, and others lost a value that told two legs apart. Making GitHub append the right values meant restructuring five matrices, and from the YAML alone a reader couldn't tell what a name would show.

## Decision

A matrix job's `name:` spells out each value it shows with `${{ matrix.<key> }}`, in parentheses, comma-separated, from OS to arch to variant: `Install and Check · COPR (${{ matrix.os }}, ${{ matrix.arch }})`. It lists the keys that tell the job's legs apart and leaves out config keys. A fixed value that isn't in the matrix stays out of the name; the comment above the job says it.

This replaces the earlier ADR's reliance on GitHub appending the values. Its name format, verb set and other rules stand.

## Alternatives considered

- **Let GitHub append the values, and shape each matrix so it appends the right ones.** It keeps names short in the YAML, but the matrix's structure then serves the name: a config key moves out of `include:` or a key moves to the top level only to change what shows, and a later edit to the matrix silently changes the name.
- **Spell out values only where GitHub would append the wrong ones.** Fewer edits, but two ways to write a name, and the reader still has to work out which one applies.

## Consequences

- What a name shows is read from its `name:` line, and a matrix's structure no longer affects it.
- A new key that tells legs apart must be added to the name by hand, or two legs show the same name.
- While a job is skipped, GitHub shows its expressions unexpanded.
- 23 jobs in `ci-*.yml`, `codeql.yml` and a few publish and release workflows still rely on GitHub appending their values. They are renamed when next touched, or in a cleanup of their own.
