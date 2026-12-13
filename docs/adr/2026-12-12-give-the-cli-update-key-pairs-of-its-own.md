---
title: Give the CLI update key pairs of its own
date: 2026-12-12
scope: cli
status: Accepted
---

# Give the CLI update key pairs of its own

## Context

Until December 2026 the CLI asked the GitHub API for the repo's latest release and believed the answer. Issue #2310 replaces that with the desktop app's design: a signed manifest on `updates.kubetail.com`. The desktop trusts a list of pairs, each an ML-DSA-87 and an ECDSA P-384 key, and accepts a DSSE envelope that both keys of one listed pair signed ([ADR: DSSE](../../apps/desktop/docs/adr/2026-12-12-sign-update-manifests-in-a-dsse-envelope-and-describe-them-with-json-schema.md), [ADR: a list of pairs](../../apps/desktop/docs/adr/2026-12-13-the-updater-trusts-a-list-of-update-key-pairs.md)). Those ADRs settle the envelope and the signature policy for the CLI too. The release key pair signs `SHA512SUMS`. The CLI's manifest only names a version for a notice; the desktop's names a bundle an app installs.

## Decision

The CLI trusts a list of pairs of its own, `pairs` in `cli/internal/updatecheck/update-keys.json`, embedded in the binary. Its private halves live in a `cli-update-signing` environment, in numbered slots, and offline, as the desktop's do.

`updatecheck.Verify` is a port of the desktop's `manifest::verify` and `dsse::verify`, in the same order: the envelope's size, both signatures of one listed pair over DSSE's encoding, then the payload type, `application/vnd.kubetail.cli-update.v1+json`, and the manifest's channel and final version. It reads the envelope and the manifest as the desktop's serde and base64 crate do, so one set of bytes passes both or neither, but for malformed text in a field neither reads, which only the CLI refuses. No signature covers such a field, so the difference can make the CLI refuse an envelope, never change which payload either accepts. The envelope is served at `https://updates.kubetail.com/cli/stable/latest.json`. It uses Go's `crypto/mldsa` and `crypto/ecdsa` and adds no dependency to the binary.

The desktop's `make-fixtures.sh` writes both verifiers' fixtures with the same OpenSSL-made keys, the CLI manifest's schema sits beside the desktop's, and `scripts/check-update-keys.sh` checks either product's file.

## Alternatives considered

- **Reuse the desktop's pairs.** One leak would then reach both products, and the desktop's keys guard code every app installs without asking. The payload type already keeps one product's manifest from passing for the other's, but shared keys would tie the two lists together.
- **Reuse the release key pair**, which already signs `SHA512SUMS`. It is rotated by publishing a new pair, since a person checks it at download time. An installed CLI checks against keys built into it, so it needs a second pair in its list, and the release key's leak must not also hand over every install's update notice.
- **Verify `SHA512SUMS` directly, without a manifest.** The CLI would need the release key pair built in, with the rotation problem above, and would have to find the latest release some other way, which is what the GitHub API call did.
- **One signature, ML-DSA-87 alone.** The desktop's reasoning holds: ECDSA P-384 guards against a break in ML-DSA-87 or its implementation, and the cost is a second key to handle.

## Consequences

A maintainer generates and holds at least two more pairs, and `release-cli.yml` refuses to release until they are committed. No check compares them with the desktop's pairs or the release key pair: that they are new keys rests on the maintainer who generates them and on the review of the change that commits them. The two verifiers must stay in step: a change to the envelope or to the checks is made in both, and the shared fixtures catch a drift in the signature formats. An installed CLI keeps the list it was built with, so publication must sign with a pair in it to reach it.

## Revisit when

The CLI installs its own updates: its manifest would then carry files to trust, and the case for sharing the desktop's design in full grows.
