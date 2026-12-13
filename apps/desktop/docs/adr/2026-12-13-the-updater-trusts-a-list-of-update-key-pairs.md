---
title: The updater trusts a list of update key pairs
date: 2026-12-13
scope: cross-cutting
status: Accepted
---

# The updater trusts a list of update key pairs

## Context

Each build trusted two fixed roles of update key pair, each an ML-DSA-87 and an ECDSA P-384 key
([ADR](2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md)):
a `current` pair that signed and an offline `standby`, in `src-tauri/update-keys.json`. A third
role, `previous`, existed only as the `_PREVIOUS` signing secrets, for apps built two rotations
ago. Rotating meant promoting the standby, moving secrets and deciding the old pair's fate, in
seven ordered steps. The roles made the scheme hard to reason about.

The verifier already treated the pairs as a list: `manifest::verify` takes `&[Pair]` and accepts
an envelope that any one pair fully verifies. Only `update-keys.json`, the `Keys` struct, the
signer and the docs carried the roles. The app had not been offered to users, so no installed app
constrained the change ([#2320](https://github.com/kubetail-org/kubetail/issues/2320)).

## Decision

**Each build trusts a list of pairs, and accepts an update that any one pair in it signed.**
`update-keys.json` is `{"pairs": [{"ml_dsa_87": …, "ecdsa_p384": …}, …]}`, and `manifest::Keys`
holds a `Vec<Pair>`. The host passes the whole list to `check::fetch`. A release requires at least
two pairs, no key shared between pairs and no placeholder (`scripts/check-update-keys.sh`).

**Publication signs with every pair whose private keys are set as secrets.** The secrets are
numbered slots, `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_<n>` and
`DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_<n>`. `scripts/sign-update-manifest.sh` signs with each slot
whose two keys are set, in slot order, and refuses a slot with one key, two slots sharing a key, and
a slot that shares a key with a listed pair without being it. It requires at least one signing pair
to be in `main`'s list, so the release it signs can update an app built from `main`.
`scripts/check-update-upload.sh` requires a signature under each key of at least one listed pair.

**A pair can be added to or removed from the list at any time; the change applies to builds made
after it.** What the roles were become descriptions: an offline pair is one in the list whose
private keys are not secrets; a retired pair still in service is one left out of the list that
publication still signs with. One rule remains: an installed app keeps the list it was built
with, so to reach it, publication must sign with at least one pair in that list.

**The daily check verifies the live envelope against the whole list, and requires its payload,
less `channel`, to equal the latest final's unsigned manifest**, after checking that manifest
against `SHA512SUMS` and the release key pair's signatures over it (`check-channels-desktop.yml`,
`examples/check_update_manifest.rs`). A forgery the check misses then needs the release key pair
too, whichever update pair signed it. It replaces the check that only the current pair verified
the envelope, which needed a role.

**The CLI's update notice ([#2310](https://github.com/kubetail-org/kubetail/issues/2310)) takes
the same model**, with a list of pairs of its own: it shares the envelope and the signature
policy, and a role would mean the same rotation steps.

The procedures are in [`docs/update-keys.md`](../update-keys.md).

## Alternatives considered

- **Keep the roles and document them better.** The verifier already ignores them; the roles exist
  only in the file, the signer and a procedure whose order matters, which is where mistakes are
  made.
- **Number the secrets by the pair's place in the list.** A pair's place changes when one before
  it is removed, and a retired pair still in service has no place. A slot is independent of the
  list.
- **A signed trust root an app updates without a new build**, as TUF's root role does. It moves
  key changes off the build, at the cost of a second signed document and its rotation rules. The
  list stays frozen per build.
- **Let one pair suffice in a release.** Losing it would strand every app built with it; two is
  the floor the standby gave.

## Consequences

- Rotating is two independent changes, each safe alone: add a pair (to the list, then its
  secrets), and later remove one (from the secrets, then the list, or the other way round).
- Whoever reviews `update-keys.json` decides who can install code on every app built from it;
  CODEOWNERS still guards the file.
- Retiring a pair from signing deletes its secrets and changes no file: only a `sign` in the same
  attempt as `upload` shows which pairs are in service, as before.
- `publish-desktop-updates.yml` passes three slots. A fourth pair in service needs a line in the
  workflow.
- An app built before a pair was added does not trust it. The frozen-list rule is the only thing
  a maintainer must hold in mind before removing a pair's secrets.

## Revisit when

- Apps must change the keys they trust without a new build.
