---
title: Check a signed manifest in the background and only notify
date: 2026-12-13
scope: cli
status: Accepted
amended_by: 2026-12-13-keep-the-clis-files-in-the-platforms-directories.md
---

# Check a signed manifest in the background and only notify

## Context

Until #2310 the CLI asked the GitHub API for the repo's latest release around every command, on every install, and printed a warning on stderr each time. A stale cache made a command wait at exit for up to 10 seconds. Nothing vouched for the answer: whoever could answer for the GitHub API could name any version.

The desktop app already reads a signed manifest from `updates.kubetail.com`. The CLI has update key pairs of its own ([ADR](2026-12-12-give-the-cli-update-key-pairs-of-its-own.md)), knows when a package manager owns its install ([ADR](2026-12-13-know-a-managed-install-by-a-marker-or-its-path.md)), and `publish-cli-updates.yml` publishes its envelope at `cli/stable/latest.json`.

## Decision

The notice is a courtesy, and the design is sized to that.

- **Who checks.** `updatecheck.Check` runs only on a `direct` install, for a semver build, when stderr is a terminal, when the config loads and leaves `general.update-check` on, and around any command but `version` and `completion`, which the package builds run from a build directory. A check that does not run makes no request and writes nothing.
- **What it trusts.** It reads one envelope, `updatecheck.Endpoint`, with `updatecheck.Fetch`, and prints only a version that a pair it was built with has signed. The daily channel check, `cmd/check-update-envelope`, fetches with the same function.
- **When it fetches.** 12 hours after the last fetch that completed, and no sooner than an hour after the last one tried. A fetch completes on a verified envelope, or on a 404 or 403, which means nothing is published, and replaces the cached envelope whatever its version, so a release the channel moves back replaces the one it withdraws. A fetch sends the cached envelope's entity tag in `If-None-Match` (RFC 9110) when the reader's pairs verify that envelope, and a 304 completes it with the cached envelope standing. Anything else leaves the cache as it was.
- **What it caches.** `~/.kubetail/cache/update-check.json` holds the last completed fetch's envelope as fetched, its entity tag, the fetch times, and when each version was last announced. It holds no decision: binaries of other versions and keys share a home, so each reader verifies the envelope against its own pairs and compares the version with its own. Each write replaces the file atomically, and the last writer's copy stands. There is no lock.
- **How it runs.** The fetch starts in the background once cobra has resolved the command. After a command that succeeds, `Execute` waits at most a second for it, cancels a request still running and reads the cache as it stands. After one that fails, it cancels the fetch and prints nothing.
- **What it prints.** One line on stderr, naming the newer version and its release page: at most once in 24 hours per version, and only while a fetch has confirmed the offer within 7 days. The CLI installs nothing.

This changes one part of [release each component by its own tag](2026-11-09-release-each-component-by-its-own-tag.md): the CLI's update check no longer parses the tag of the repo's latest release. The tag contract stands, since CLIs released before this one still read `releases/latest` and parse `cli/v<semver>`.

## Alternatives considered

- **Keep asking the GitHub API.** Its answer is unsigned, it is rate-limited per address, and every install would keep asking, managed or not.
- **Install the update.** A package manager owns most installs and updates them itself. For a direct install, replacing the binary in place needs a writable install directory and a rollback path, for a notice the user can act on in one command.
- **Block at exit until the fetch finishes.** The old check did, for up to 10 seconds on a slow network. A courtesy should not hold a command; a second bounds what a slow fetch costs, and a long command lets the fetch finish while it runs.
- **Cache the decision, "notify of 0.13.0".** Two binaries of different versions or keys sharing a home would each act on the other's decision: the newer one's fetch would clear the older one's offer, and an envelope one binary trusts would speak for another that does not.
- **Fetch without a terminal and stay silent.** A CI job on a fresh machine would fetch on every run for a notice nobody reads, and a warm cache is worth little there.
- **Take the fetch interval from `Cache-Control`.** The header is unsigned, so whoever answers for the endpoint could stretch the interval; the binary keeps its own.
- **A lock around the cache.** Commands that run at the same moment may each fetch and each print once. A lock would need stale-lock recovery on every platform for a line of text.

## Consequences

- The notice follows the channel within one fetch. A process that loses a race, or a cache write that fails, can leave the cache one answer behind until the next fetch completes.
- Whoever controls the network and holds no key can block the fetch or replay an older signed envelope, and so keep a client on an older answer for as long as they do, as with the desktop's. They cannot make it announce anything else.
- A CLI that cannot confirm an offer for 7 days goes quiet rather than repeat a stale one.
- A new channel that neither installs the marker nor adds a path rule makes its users fetch and see the notice.

## Revisit when

The CLI installs its own updates, or follows a channel other than `stable`.
