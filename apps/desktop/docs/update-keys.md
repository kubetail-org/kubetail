# The update keys

The desktop app installs an update only when both keys of one pair in its list have signed the
manifest that names it. Each pair is an ML-DSA-87 key and an ECDSA P-384 key. Each build keeps the
list it was built with. Why it is shaped this way is in the ADRs
([pairs](adr/2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md),
[a list](adr/2026-12-13-the-updater-trusts-a-list-of-update-key-pairs.md)); this page is how to
handle the keys.

## Where they live

| What | Where |
| --- | --- |
| The pairs a build trusts | `pairs` in `src-tauri/update-keys.json`, each key base64 of its DER |
| The private keys of each pair that signs | the `desktop-update-signing` environment's secrets `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_<n>` and `DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_<n>`, one slot `<n>` per pair, and an encrypted offline copy |
| The private keys of an offline pair | offline only, never a secret, kept apart from the other pairs' offline copies |

Each secret is an unencrypted PKCS#8 PEM: the environment's protection is what guards it.
`desktop-update-signing` admits jobs on `main` and `staging` and requires no reviewer, so whoever
can dispatch a workflow on `main` can sign. `publish-desktop-updates.yml` passes slots 1 to 3; a
fourth needs its two secrets added there. A slot's number says nothing of the pair's place in the
list.

A key is named by its id, the SHA-256 of its DER in lowercase hex:

```sh
openssl pkey -in update-<date>-ml-dsa-87.pem -pubout -outform DER | openssl dgst -sha256 -r | cut -c1-64
```

**Every app reads one envelope**, `https://updates.kubetail.com/desktop/stable/latest.json`, which
carries the two signatures of each pair that signs, each under its key's id. An app accepts it when
both keys of a pair in its list have signed it.

## The CLI's keys

The `kubetail` CLI trusts a list of pairs of its own, handled as the app's are under other names.
It installs nothing: its manifest names only a version, for a notice. A CLI that no package
manager owns reads the envelope about twice a day and prints that version on stderr.

Publishing a CLI final dispatches `publish-cli-updates.yml` on `main`, which signs as the app's
does. Its manifest names no release file, so `sign` checks only that the release key pair signed
`SHA512SUMS` for the tag, and writes the manifest from the version. `verify` checks the envelope
with the CLI's own code (`cli/internal/updatecheck/cmd/verify-update-envelope`).
`check-channels-cli.yml` checks the live envelope daily: a listed pair must verify it, and it must
offer the latest final, whose `SHA512SUMS` the release key pair signed. Withdraw a CLI release as
the app's, by dispatching `publish-cli-updates.yml` with `force`.

After a compromise, tell a forged CLI envelope from a publication or a withdrawal by its bytes:
compare its SHA-256 with that of the `envelope` artifact of the last `publish-cli-updates.yml` run
that uploaded, a forced withdrawal included. A stolen pair can sign a new envelope for a published
final, so its signatures and its version show only that it is consistent with a publication. Check
the signatures with
`go run ./internal/updatecheck/cmd/verify-update-envelope <envelope> internal/updatecheck/update-keys.json <version>`
in `cli/`. A forged envelope can only name a version for the notice; it installs nothing.

| What | The app's | The CLI's |
| --- | --- | --- |
| The pairs a build trusts | `src-tauri/update-keys.json` | `cli/internal/updatecheck/update-keys.json` |
| Envelope | `desktop/stable/latest.json` | `cli/stable/latest.json` |
| Payload type | `application/vnd.kubetail.desktop-update.v1+json` | `application/vnd.kubetail.cli-update.v1+json` |
| Environment | `desktop-update-signing` | `cli-update-signing` |
| Publication | `publish-desktop-updates.yml` | `publish-cli-updates.yml` |
| Secrets | `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_<n>`, `DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_<n>` | `CLI_UPDATE_MLDSA87_SIGNING_KEY_<n>`, `CLI_UPDATE_ECDSAP384_SIGNING_KEY_<n>` |
| Refuses placeholders | `release-desktop.yml` | `release-cli.yml` |

Make, add and remove the CLI's pairs with the steps below and these names; *The one rule* holds
for an installed CLI. Make every key new: nothing compares the CLI's keys with the app's or the
release key pair's.

## The one rule

**An installed app keeps the list it was built with.** To reach it, publication must sign with at
least one pair in that list. Before you delete a pair's secrets, make sure every app you still
want to update was built with another pair that signs.

## How an update is signed

A release writes an unsigned manifest, `kubetail-desktop-<version>-update-manifest.json`, which
`SHA512SUMS` lists and the release key pair signs. Publishing a final dispatches
`publish-desktop-updates.yml` on `main`. Its `sign` job checks the release key pair's signatures
and the manifest's attestation, then signs the manifest with each slot whose two secrets are set
(`scripts/sign-update-manifest.sh`). It fails on a slot with one secret, on two slots sharing a
key, on a slot holding one key of a listed pair but not the other, and when no signing pair is in
`main`'s list. Its `verify` job checks the envelope with the app's own code
(`examples/verify_update_envelope.rs`): a listed pair must verify it, and it must offer the
version. Its `upload` job then puts the envelope on `updates.kubetail.com`.

`check-channels-desktop.yml` checks the live envelope daily: a listed pair must verify it, and its
payload, less `channel`, must be the latest final's unsigned manifest, which the release key pair
vouches for.

## Make a pair

```sh
openssl genpkey -algorithm ML-DSA-87 -out update-<date>-ml-dsa-87.pem
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve \
  -out update-<date>-ecdsa-p384.pem
for alg in ml-dsa-87 ecdsa-p384; do
  openssl pkey -in update-<date>-$alg.pem -aes-256-cbc -out update-<date>-$alg.offline.pem
  openssl pkey -in update-<date>-$alg.pem -pubout -outform DER | openssl base64 -A   # into update-keys.json
done
```

To make it sign, set its private keys as a free slot's secrets:

```sh
gh secret set DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_<n> --env desktop-update-signing < update-<date>-ml-dsa-87.pem
gh secret set DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_<n> --env desktop-update-signing < update-<date>-ecdsa-p384.pem
```

Keep each pair's offline copies in a different place or with a different maintainer than the
other pairs', and delete every unencrypted private key from the machine.

## Set up

Make two pairs. Set one as slot 1's secrets and keep the other offline. List both in
`update-keys.json` and check the file with
`bash scripts/check-update-keys.sh apps/desktop/src-tauri/update-keys.json`. A release refuses a
list of fewer than two pairs, a placeholder (an empty key) and a key in two pairs.

## Add a pair

1. **Make the pair**, as above.
2. **List it** in `update-keys.json`, in a pull request of its own. Apps built from then on trust
   it: a listed pair decides who can install code on them, so review it as a security change.
3. **Set its secrets**, if it is to sign. A pair that signs but is not yet listed reaches only apps
   that list it, so set the secrets once the list is merged, or keep another listed pair signing.

## Remove a pair

1. **Delete its secrets**, if it signs. The next publication carries none of its signatures; apps
   whose list holds no other signing pair then find no update and stay on their version until
   reinstalled.
2. **Drop it from `update-keys.json`.** Builds from then on stop trusting it. Apps built before
   still trust it, so keep its secrets set while they matter (*The one rule*). Destroy its keys and
   offline copies once both steps are done.

The two steps are independent: a pair still signing but no longer listed serves apps built before
it was dropped.

Record each addition and removal in a dated note under `docs/security/`, naming the key ids and the
first release built with the new list.

A rerun of a publication dispatched before a change to the list fails at
`scripts/check-signing-policy-current.sh`, and a rerun of its `upload` alone fails on the attempt
check: dispatch again.

## Recover a lost or compromised pair

**When an offline pair is lost**, or its offline copies may have leaked, keep the signing pair in
service and replace the lost pair: [*Add a pair*](#add-a-pair), then
[*Remove a pair*](#remove-a-pair). No release needs to go out first.

**When the signing pair is lost or compromised**, a listed offline pair takes over: apps whose list
holds it update once it signs.

1. **Clear the pair's slot**: delete both of its secrets, even when only one is gone. The signer
   refuses a slot with one of its two secrets set.
2. **Keep the live envelope**, before anything is published over it:
   `curl -fsS https://updates.kubetail.com/desktop/stable/latest.json -o latest-<date>.json`.
   After a compromise, compare its payload (`.payload | @base64d`) with the attested unsigned
   manifest of the release it names, without `channel`, as the daily check does, and check every
   desktop release's files for an unknown one. Keep the envelope with the record under
   `docs/security/`. Installing a forged update also takes serving its envelope, which means
   writing to `updates.kubetail.com` or breaking TLS to it.
3. **Bring an offline pair into service**: set the private keys of a pair still in the list,
   decrypted from its offline copy, as a free slot's secrets.
4. **Replace the pair in the list**, in one pull request: drop it from `update-keys.json` and list
   a new pair ([*Make a pair*](#make-a-pair)), kept offline, so the list still holds two.
5. **Publish a release.** The pair now in service signs it.
6. **Name the builds that must be reinstalled** in the release notes, pointing to the release page
   and `SHA512SUMS.sig`. An install a package manager owns checks for no update and is left out. A
   build takes the release only if it reads `latest.json` as a DSSE envelope, which
   `desktop/v0.1.0` and `desktop/v0.1.1` do not, and its list holds the pair now signing: its list
   is `git show desktop/v<version>:apps/desktop/src-tauri/update-keys.json`, to compare with the
   key ids of the pairs set as secrets.

**If a forged bundle may have been installed**, tell every user whose app updates itself to
reinstall from the release page, whatever its list holds: a forged install controls the app, and
no update can be trusted to repair it.

Update the [security model](security-model.md)'s updater rows if the boundary changed.

## Withdraw a release

Dispatch `publish-desktop-updates.yml` from `main` with the last good final's version,
`dry_run` off and `force` on. It signs that final with the pairs set as secrets and replaces the
live envelope, a newer one included. Apps that installed the bad release are offered nothing
older, so publish a fixed release soon.

**A withdrawal stops the project's endpoint offering a release; it does not revoke its
signature.** A signed manifest carries no expiry. Anyone who kept the bad release's envelope and
can answer an app's request for the endpoint, by controlling `updates.kubetail.com` or breaking TLS
to it, can still offer it to an app that lists the pair that signed it and runs an older version,
and the app installs it. For a release that must never be installed, publish the next release
soon, so apps move past its version and refuse it as not newer.
