---
title: The updater trusts ML-DSA-87 and ECDSA P-384 pairs, and a manifest signed at publication
date: 2026-12-06
scope: cross-cutting
status: Accepted
amended_by:
  - [Sign update manifests in a DSSE envelope and describe them with JSON Schema](2026-12-12-sign-update-manifests-in-a-dsse-envelope-and-describe-them-with-json-schema.md)
  - [The updater trusts a list of update key pairs](2026-12-13-the-updater-trusts-a-list-of-update-key-pairs.md)
---

# The updater trusts ML-DSA-87 and ECDSA P-384 pairs, and a manifest signed at publication

## Context

The in-app updater trusted two minisign keys, a current one and an offline standby
([ADR](2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md)). Minisign is Ed25519: a
quantum computer that breaks elliptic curves forges it, and whoever forges an update runs code on
every installed app. No release had shipped an updater key yet, so no installed app needed to
migrate ([#1950](https://github.com/kubetail-org/kubetail/issues/1950)).

The release key pair already signs each release's checksum lists with ML-DSA-87 and ECDSA P-384
([ADR](../../../../docs/adr/2026-12-06-sign-releases-with-ml-dsa-87.md)). Two constraints shaped
what the updater could do:

- `tauri-plugin-updater` 2.14.1 installs only an `Update`, which only `Updater::check` or
  `Updater::restore_update` makes, and `Update::install` checks a minisign signature against its
  `Updater`'s key.
- A `release` event runs a workflow as the tag's commit has it. A workflow it triggers that signs
  would run historical code beside today's keys.

## Decision

**Every build trusts two pairs, each an ML-DSA-87 and an ECDSA P-384 key**, the signatures of
CNSA 2.0 and CNSA 1.0: a current pair and an offline standby, both in `src-tauri/update-keys.json`
as base64 of their DER. The two-key scheme of the earlier ADR carries over with a pair in place of
each key: a manifest per pair, `latest-<pair id>.json` on `updates.kubetail.com`, checked current
first, and rotation by promoting the standby. A pair's id is the first 8 bytes of the SHA-512 of
its ML-DSA-87 key's DER.

**A manifest needs both signatures of one pair.** A forgery then needs a break of ML-DSA-87 or of
its implementation *and* of ECDSA P-384. The host verifies with `aws-lc-rs`'s `ML_DSA_87` and
`ECDSA_P384_SHA384_ASN1` (`updater/manifest.rs`), reads at most 64 KiB of an envelope and nothing
of it before both verify, then requires the manifest's `format`, the `stable` channel, the pair's
id and a final version newer than the app. The bundle's download stops at the signed size and is
refused unless its SHA-512 is the signed one (`updater/download.rs`).

**Only publication signs.** `release-desktop.yml` holds no update key: it writes an unsigned
manifest, `kubetail-desktop-<version>-update-manifest.json`, which `SHA512SUMS` lists and the
release key pair signs with every other file, and which the build attests. Publishing a final runs
`desktop-released.yml`, which holds no secret and dispatches `publish-desktop-updates.yml` on
`main` with the version as data. Its `sign` job runs `main`'s code and key policy in
`desktop-update-signing`, takes only the unsigned manifest from the release, and signs it only
after the release key pair's signatures over `SHA512SUMS` for the tag verify against `main`'s
`release-keys.json`. So republishing an older final after a rotation signs it with the pairs in
service. A rerun whose commit's policy `main` has since changed fails
(`scripts/check-signing-policy-current.sh`). The `upload` job, in `updates`, holds the AWS role and
no key, and accepts envelopes only from a `sign` of the same attempt.

**The bucket holds exactly the envelopes publication signed.** `upload` deletes every other live
`latest-<id>.json`, a retired pair's included, and refuses a version older than any live one without
`force` (`scripts/plan-update-upload.sh`). An app built when a retired pair was current then
reads that pair's endpoint as absent and takes the next pair's offer. Withdrawing a bad release is
a dispatch of the last good final with `force`.

**The plugin still installs, with a throwaway minisign key.** The release makes a minisign key,
signs each bundle with it, writes its public half and signatures into the unsigned manifest, and
deletes the private half. At install the host builds an `Updater` with that public key and hands
`restore_update` the plugin's manifest for its target (`updater/install.rs`). The minisign check is
not part of the trust: a quantum attacker could derive the throwaway private key from its public
half. The signed SHA-512, checked before `install`, is what binds the bytes.

The procedures are in [`docs/update-keys.md`](../update-keys.md).

## Alternatives considered

- **ML-DSA-87 alone.** It is new, and so are its implementations; a flaw in either would hand over
  every installed app. ECDSA P-384 beside it costs 104 bytes a signature.
- **ML-DSA-87 with Ed25519.** CNSA 1.0 names ECDSA P-384, not Ed25519, so a pair of ML-DSA-87 and
  P-384 meets either suite.
- **Sign in `release-desktop.yml`**, as the minisign keys did. A prerelease, a draft or a dry run
  would then carry a signature an app could install, and the key would sit in a job the tag's code
  runs.
- **Sign from the release event.** The signing code would be the tag's, and an old tag's code would
  run beside today's keys.
- **The pair's ECDSA P-384 key as the minisign key.** Tauri's minisign format is Ed25519, and its
  signing step would need a long-lived key in the release build.
- **Fork the plugin, or write our own installers.** A fork must track every security fix upstream;
  our own installers would redo the macOS bundle swap and the MSI hand-off the plugin already does.
- **Keep a retired pair's envelope live.** An app built when it was current reads it first, so a
  withdrawal would not reach that app.

## Consequences

- `desktop-update-signing`'s protection rules now guard code execution on every installed app. The
  environment admits `main` and, by decision, `staging`, which only admins can push; restricting it
  to `main` closes that.
- One stolen account or token that can dispatch a workflow on `main` can still sign until the
  environment requires a second person's review.
- A signed manifest carries no expiry. Whoever can answer for `updates.kubetail.com`, by
  controlling it or breaking TLS to it, can replay a withdrawn release's envelope to an app older
  than that release that trusts its pair. The next release moves apps past it.
- Retiring the previous pair deletes its secrets and changes no file: only a `sign` in the same
  attempt as `upload` shows which pairs are in service.
- The unsigned manifest's shape is the contract between every past release and today's signer,
  which refuses any other.
- `aws-lc-rs` builds AWS-LC from C in the host's build, on every platform.
- The release files hold no `latest-*.json`; every file is named `kubetail-desktop-<version>…`.

## Revisit when

- `tauri-plugin-updater` can install bytes the host verified without a minisign check.
- ML-DSA-87 alone is trusted as ECDSA is today.
