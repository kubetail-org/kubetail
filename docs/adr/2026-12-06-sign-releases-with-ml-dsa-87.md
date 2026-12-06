---
title: Sign releases with ML-DSA-87
date: 2026-12-06
scope: repo
status: Accepted
---

# Sign releases with ML-DSA-87

## Context

Until December 2026 a CLI or desktop release was vouched for by GPG over `SHA256SUMS` and by GitHub's build provenance attestations. Both are classical: a quantum computer that breaks RSA or elliptic curves forges each. Issue #1950 asked for a post-quantum signature over what a release ships. `scripts/install.sh` and the krew, AUR, winget, Chocolatey and OBS publish workflows read `SHA256SUMS`, and users and tools check `SHA256SUMS.asc`.

The keys live in GitHub, so a compromise of the organization can sign with them, and it can also change the repo, the release files and the website's repo. A fingerprint a user trusts has to be published somewhere such a compromise does not reach.

## Decision

A release publishes `SHA256SUMS` and `SHA512SUMS`. The release key pair signs each list: its ML-DSA-87 key (FIPS 204, CNSA 2.0's general-purpose signature at the level it requires) to `<list>.sig`, and its ECDSA P-384 key, over SHA-384 (CNSA 1.0's signature), to `<list>.p384.sig`, so a verifier that holds to either suite can check a release. The bot's GPG key signs each list to `<list>.asc`. Both release key signatures are over a statement, `kubetail-release-checksums/1`, the tag, the list's name and the list, so an older release's files cannot pass for a newer one's and one list's signature cannot pass for the other's. A verifier builds the statement from the tag it asked for; it never reads the tag from a file.

`release-keys.json` pins the signing keys. Its slots each hold a pair, one key per algorithm: `current`, which signs, and while a planned rotation's window lasts, `previous`. A verifier accepts the two signatures only from one slot's pair. Its `gpg` names the bot's GPG primary key, which signs, itself or by a signing subkey; it has no slots, since an OpenPGP key rotates its subkeys under the primary. The fingerprints are published on `www.kubetail.com/security/release-keys`, in DNS TXT records and in the repo. A rotation publishes a new pair there: there is no standby, since a user checks the keys there at download time, unlike an installed app, which checks updates against keys built into it. The scripts check every key by the algorithm and curve its SubjectPublicKeyInfo names, since `openssl pkeyutl` takes them from the key.

The release key pair is apart from the desktop updater's keys: every installed app trusts the updater keys without asking, so a leak of a release key must not hand them over. It signs in each real release's own `release` job, before the draft exists, in the `release-signing` environment, which also holds a copy of the GPG key; a dry run signs with throwaway keys and enters no environment. Each job that signs or tests ML-DSA runs on `ubuntu-26.04`, whose OpenSSL is 3.5.

## Alternatives considered

- **Replace GPG.** GPG cannot sign with ML-DSA-87 here: the post-quantum OpenPGP keys pair ML-DSA with a classical key, and GnuPG's support for them is not where release tooling can rely on it. Dropping `.asc` would break every user and tool that checks it today, for no gain the `.sig` does not already give.
- **SLH-DSA.** Its signatures are 17 to 50 KB, and nothing here needs a hash-based scheme over ML-DSA.
- **LMS or XMSS** (NIST SP 800-208), which CNSA 2.0 names for signing software and firmware. They are stateful: a reused state lets the key be forged, and a CI job that reruns is exactly where a state gets reused.
- **Sign `SHA512SUMS` alone, listing `SHA256SUMS`.** Tools that take SHA-256 alone would then need `SHA512SUMS` to check anything.
- **Attach the public key to the release, or print it in the notes, instead of committing it.** Whoever can replace a release's files can replace a key beside them. The committed key is what the signing scripts and step 2a's publisher check against; users compare its fingerprint with places off GitHub.

## Consequences

- A user checks a download with OpenSSL 3.5 or later and the commands in `SECURITY.md`. macOS's LibreSSL cannot.
- A real release fails until `release-keys.json` holds real keys and `RELEASE_MLDSA87_SIGNING_KEY` and `RELEASE_ECDSA_P384_SIGNING_KEY` are `current`'s private halves.
- The ECDSA P-384 signatures fall to a quantum attacker, as the GPG ones do. They are there for verifiers held to CNSA 1.0; the ML-DSA-87 signature is the check that holds.
- After a leak of a release key, users trust the new pair only from the keys page and DNS: no key published before the incident vouches for it.
- One stolen account or token with access to `release-signing` can still sign until the environment requires a second person's review.
- The GPG signatures stay classical, Ed25519, and bind no tag. They are kept for their users, not as the check that holds.
- Once GnuPG verifies post-quantum signatures, the GPG key that signs releases changes to a post-quantum OpenPGP key, in one breaking switch: the old key certifies the new one, the new fingerprint is published off GitHub and announced a release ahead, and `gpg` in `release-keys.json` changes to it. The `.asc` files keep their names. The Launchpad uploads and the winget and MacPorts commits keep the Ed25519 key until those services accept the new one, so the release jobs then need a GPG key of their own.

## Revisit when

GnuPG and the common OpenPGP tools verify post-quantum signatures, or GitHub's attestations sign with a post-quantum algorithm.
