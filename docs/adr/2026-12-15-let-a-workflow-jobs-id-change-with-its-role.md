---
title: Let a workflow job's id change with its role
date: 2026-12-15
scope: repo
status: Accepted
---

# Let a workflow job's id change with its role

## Context

When every job was renamed verb first (→ [ADR](2026-11-19-name-workflow-jobs-verb-first.md)), only `name:` changed. Job ids stayed, since cache keys start with them and `needs:` refers to them. `.github/CLAUDE.md` turned that into a rule: change only `name:`, never a job id.

`check-builds-desktop.yml` builds the desktop on each OS in jobs named `build-macos` and `build-windows`, and on Linux in a job named `build`. When the Linux job took on the hardening check its macOS sibling runs, its id was the one left out of the pattern. The rule kept it so, though nothing depended on the old id beyond the jobs' own `needs:`.

## Decision

A job's id may change when its role changes, or to match its siblings. The change updates every `needs:` and `needs.<id>` that names it, in the same commit. `check-builds-desktop.yml`'s `build` is now `build-linux`.

## Alternatives considered

- **Keep ids fixed and change only `name:`.** The checks list stays right, but the file reads wrong: a job named for one OS among jobs named for theirs, and a reader of `needs:` sees an id that no longer says what the job does.
- **Allow an id change only outside the `ci-*.yml` files**, whose cache keys start with the id. The caches cost one cold run after a rename and are pruned by the workflow's own `Prune · Caches`. That is too small a cost to need a rule of its own.

## Consequences

- An id can follow its job's role and its siblings' pattern, at the cost of a wider diff on a rename.
- A renamed `ci-*.yml` job saves its caches under a new key, so its next run starts cold, and the old key ages out.
- A job id is still unique across the `ci-*.yml` files, since cache keys start with it.
- What reads a job from outside its file, such as `report-stress.yml` and a ruleset's required check, reads its `name:`, which this leaves as it was.

## Revisit when

The `main` ruleset or another tool refers to a job by its id, so a rename would break something a commit cannot update.
