# Security record — the updater keys become ML-DSA-87 and ECDSA P-384 pairs, 6 December 2026

**Subject:** the in-app updater (`src-tauri/src/updater/`) trusts two pairs of keys, each an
ML-DSA-87 and an ECDSA P-384 key, in place of two minisign keys, and a manifest that publication
signs from `main` (`publish-desktop-updates.yml`, `scripts/sign-updater-manifest.sh`). The
decision is
[the updater trusts ML-DSA-87 and ECDSA P-384 pairs](../adr/2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md);
the first record is [the in-app updater](2026-11-08-in-app-updater.md); the living model is
[supply-chain.md](../security-model/supply-chain.md).

## What narrows

- **A quantum attacker cannot forge an update** without breaking ML-DSA-87 too, and a flaw in
  ML-DSA-87 or `aws-lc-rs` cannot forge one without breaking ECDSA P-384 too: a manifest needs both
  signatures of one pair (`update_refuses_signatures_from_two_pairs`,
  `update_refuses_manifest_missing_either_signature`).
- **The manifest is signed.** It names the bundle's size and SHA-512, the `stable` channel, the
  format and the pair's id, so neither the host nor TLS can send the app another file, version or
  channel (`update_refuses_bundle_whose_hash_differs_from_signed_manifest`,
  `update_refuses_a_prerelease_or_another_channel`,
  `update_refuses_manifest_signed_for_another_key`).
- **No prerelease, draft or dry run carries an updater signature.** The release writes the manifest
  unsigned; only publication of a final signs it.
- **No updater key sits in a job the tag's code runs.** The `sign` job runs `main`'s code and key
  policy, in `desktop-update-signing`, which holds no AWS role, and a rerun under a policy `main`
  has since changed fails.
- **The release key pair vouches for what the updater pairs sign**: publication signs a manifest
  only after the release key pair's ML-DSA-87 and ECDSA P-384 signatures over `SHA512SUMS` for its
  tag verify.
- **A withdrawal reaches apps built when a retired pair was current**: the upload deletes every
  envelope but those it signed.

## What widens

- **New secrets.** `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY` and `DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY`,
  and a retired pair's when one is kept, in `desktop-update-signing`, which also admits `staging`,
  by decision.
- **The `updates` role can delete** under the stable prefix.
- **The host parses what it fetches itself**, with `reqwest` and `aws-lc-rs`, on every platform;
  it reads at most 64 KiB of an envelope and nothing of it before both signatures verify
  (`update_reads_nothing_before_the_signature_verifies`).

## What it does not hold

- **A signed manifest carries no expiry.** Whoever can answer for `updates.kubetail.com` can replay
  a withdrawn release's envelope to an older app that trusts its pair.
- **The minisign check the plugin runs is no defence**: its key is a throwaway whose public half the
  manifest names.
- **The keys are placeholders** until a maintainer provisions them; the release refuses them
  (`scripts/check-update-keys.sh`), so no release ships until then.
- **No test exercises a real update.** The manual check in the first record still waits on the
  real keys.
