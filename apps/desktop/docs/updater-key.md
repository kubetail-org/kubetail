# The updater keys

The desktop app on macOS and Windows installs an update only when a manifest signed by both keys
of one of its two pairs names it: the current pair or the standby. Each pair is an ML-DSA-87 key
and an ECDSA P-384 key. Why it is shaped this way is the
[ADR](adr/2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md);
this page is how to handle the keys.

## Where they live

| What | Where |
| --- | --- |
| Both pairs' public keys and their envelopes' endpoints | `current` and `standby` in `src-tauri/update-keys.json`, each key base64 of its DER |
| Current pair's private keys | the `desktop-update-signing` environment's secrets `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY` and `DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY`, and an encrypted offline copy |
| A retired pair, kept for apps two rotations behind | `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_PREVIOUS` and `DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_PREVIOUS` |
| Standby pair's private keys | offline only, never a secret, kept apart from the current pair's offline copy |

Each secret is an unencrypted PKCS#8 PEM: the environment's protection is what guards it.
`desktop-update-signing` admits jobs on `main` and `staging` and requires no reviewer, so whoever
can dispatch a workflow on `main` can sign.

A pair is named by its id, the first 8 bytes of the SHA-512 of its ML-DSA-87 key's DER, in
uppercase hex:

```sh
openssl pkey -in updater-<date>-a-ml-dsa-87.pem -pubout -outform DER | openssl dgst -sha512 -r | cut -c1-16 | tr a-f A-F
```

**Each pair has its own envelope**, `https://updates.kubetail.com/desktop/stable/latest-<id>.json`,
its `endpoint` in `update-keys.json`. The app checks the current pair's first, then the
standby's, which is absent until it is promoted.

## How an update is signed

A release writes an unsigned manifest, `kubetail-desktop-<version>-updater-manifest.json`, which
`SHA512SUMS` lists and the release key pair signs. Publishing a final dispatches
`publish-desktop-updates.yml` on `main`. Its `sign` job checks the release key pair's signatures
and the manifest's attestation, then signs the manifest with each pair in the secrets
(`scripts/sign-updater-manifest.sh`). It fails when the current pair is not the committed one,
when the standby is unset or shares a key with a pair it signs with, when only one of the previous
pair's secrets is set, or when an endpoint does not name its pair's id. Its `upload` job puts each
envelope on `updates.kubetail.com` and deletes every other one there.
`the_updater_pins_its_keys_and_manifests` holds each endpoint to its pair's id, so a pull request
that changes a key without its endpoint fails CI.

## Set up the keys

Generate both pairs:

```sh
for p in a b; do
  openssl genpkey -algorithm ML-DSA-87 -out updater-<date>-$p-ml-dsa-87.pem
  openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve \
    -out updater-<date>-$p-ecdsa-p384.pem
  for alg in ml-dsa-87 ecdsa-p384; do
    openssl pkey -in updater-<date>-$p-$alg.pem -aes-256-cbc -out updater-<date>-$p-$alg.offline.pem
    openssl pkey -in updater-<date>-$p-$alg.pem -pubout -outform DER | openssl base64 -A   # into update-keys.json
  done
done
gh secret set DESKTOP_UPDATE_MLDSA87_SIGNING_KEY --env desktop-update-signing < updater-<date>-a-ml-dsa-87.pem
gh secret set DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY --env desktop-update-signing < updater-<date>-a-ecdsa-p384.pem
```

Commit pair `a`'s public keys as `current` and pair `b`'s as `standby`, each with the endpoint
named for its id, and check the file with `bash scripts/check-update-keys.sh
apps/desktop/src-tauri/update-keys.json`. Move pair `b`'s offline copies to a different place or
maintainer than pair `a`'s, and delete every unencrypted private key from the machine. Until then
the keys are placeholders: empty keys and all-zero ids, which the host's test accepts and the
release refuses, so no release ships without both pairs.

## Rotate

The same steps whether the rotation is planned or the current pair is lost or compromised. Both
keys of a pair rotate together.

1. **Generate the new standby pair**, as above, and keep it offline.
2. **Promote the standby** in a pull request of its own: the standby becomes `current` in
   `update-keys.json`, and the new standby's public keys and endpoint go in `standby`. A changed
   key changes who can install code on every app, so review it as a security change.
3. **Move the secrets**, just before merging: the promoted pair's private keys become
   `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY` and `DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY`. A publication
   while the secrets and the commit disagree fails at `sign`; nothing is signed.
4. **Decide the old pair's fate.**
   - **Planned**: set it as the two `_PREVIOUS` secrets if apps built before the rotation before
     this one may still be installed: they trust the old pair and not the promoted one. Otherwise
     destroy it and its offline copies.
   - **Lost**: nothing to do. Apps two rotations behind trust no pair still in service and must be
     reinstalled by hand: say so in the release notes, pointing to the release page and
     `SHA512SUMS.sig`.
   - **Compromised**: never sign with it again. First compare each live envelope's signed bytes
     (`.manifest | @base64d`) with the attested unsigned manifest of the release it names, without
     the fields publication adds (`format`, `channel`, `key_id`), and check every desktop release's
     files for an unknown one: installing a forged update also takes serving its envelope, which
     means writing to `updates.kubetail.com` or breaking TLS to it.
5. **Publish as usual.** The next publication signs with the promoted pair, and the previous one
   while it is kept, and deletes every other envelope. Installed apps find the old pair's envelope
   gone, read the promoted pair's, and update to a build that trusts it and the new standby.
6. **Retire the previous pair** when you choose: delete the two `_PREVIOUS` secrets and destroy the
   keys. The next publication deletes its envelope; apps that trust only it then find no update and
   stay on their version until reinstalled.
7. **Record the rotation** in a dated note under `docs/security/`, naming the pair ids and the first
   release built with them. After a compromise, update the [security model](security-model.md)'s
   updater rows if the boundary changed.

A rerun of a publication dispatched before the rotation fails at
`scripts/check-signing-policy-current.sh`, and a rerun of its `upload` alone fails on the attempt
check: dispatch again.

## Withdraw a release

Dispatch `publish-desktop-updates.yml` from `main` with the last good final's version,
`dry_run` off and `force` on. It signs that final with the pairs `main` names and replaces every
live envelope, newer ones included, with them. Apps that installed the bad release are offered
nothing older, so publish a fixed release soon.

**A withdrawal stops the project's endpoints offering a release; it does not revoke its
signature.** A signed manifest carries no expiry. Anyone who kept the bad release's envelope and
can answer an app's request for its endpoint, by controlling `updates.kubetail.com` or breaking TLS
to it, can still offer it to an app that trusts the pair that signed it and runs an older version,
and the app installs it. For a release that must never be installed, publish the next release
soon, so apps move past its version and refuse it as not newer.

## Replace a lost standby

Generate a new standby pair and commit it as `standby` in `update-keys.json`. Apps built from then
on trust it; installed apps keep the lost one as their standby until they update. Until most have,
losing the current pair too would strand them, so release soon after.
