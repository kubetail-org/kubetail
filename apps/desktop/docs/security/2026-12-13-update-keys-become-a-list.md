# Security record — the update keys become a list, 13 December 2026

**Subject:** the in-app updater (`src-tauri/src/updater/`) trusts the list of pairs in
`update-keys.json`, as it was at the build, in place of a `current` and a `standby` pair, and
publication signs with each numbered slot of secrets that is set, in place of the current pair and
a `_PREVIOUS` one. The decision is
[the updater trusts a list of update key pairs](../adr/2026-12-13-the-updater-trusts-a-list-of-update-key-pairs.md);
the earlier record is [the updater keys become ML-DSA-87 and ECDSA P-384 pairs](2026-12-06-updater-keys-become-ml-dsa-87-and-ecdsa-p384-pairs.md);
the living model is [supply-chain.md](../security-model/supply-chain.md).

## What does not change

- **What an app accepts.** `manifest::verify` took a list before and takes the same list now: an
  envelope both keys of one listed pair signed (`an_envelope_any_listed_pair_signed_verifies`,
  `update_refuses_signatures_from_two_pairs`).
- **Who can sign.** The keys stay in `desktop-update-signing`, read only by `sign`, with `main`'s
  code and key policy.

## What narrows

- **The daily check needs the release key pair too.** It verified the live envelope against the
  current pair alone; it now verifies it against the whole list and requires the payload, less
  `channel`, to be the latest final's unsigned manifest, after the release key pair's signatures
  over `SHA512SUMS` verify. An envelope a stolen update pair forged for that version fails it.
- **A release refuses a list of one pair** and a key in two pairs
  (`check_update_keys_refuses_a_key_shared_between_pairs`).
- **Publication refuses a slot holding one key of a listed pair but not the other**, and two slots
  sharing a key (`sign_update_manifest_refuses_a_slot_holding_one_key_of_a_listed_pair`,
  `sign_update_manifest_refuses_two_slots_sharing_a_key`).

## What widens

- **Any number of pairs can sign**, where at most two could: each set slot adds a key that can
  install code on the apps that list it. The workflow passes three slots.
- **An unlisted pair can sign.** Publication requires only one signing pair to be in `main`'s list
  (`sign_update_manifest_refuses_when_no_signing_pair_is_listed`); a pair left out of the list still
  reaches the apps built when it was in it, as a `_PREVIOUS` pair did.

## What it does not hold

- **An installed app's list is frozen.** A pair removed from the list after a compromise is still
  trusted by every app built before; only deleting its secrets and moving apps to a later build
  closes it, as a rotation did.
- **The daily check compares one version**, the latest final. A forged envelope for another
  version fails only on its version.
