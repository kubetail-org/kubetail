# Step 2a: the updater trusts ML-DSA-87 and ECDSA P-384 key pairs and a manifest signed at publication

Status: Built in #2080; task 1 and the rehearsal wait on a maintainer.

Needs: step 1.

## Goal

After this step, the desktop app installs an update only when a manifest signed by both keys of one
of its two pairs for the `stable` channel names a final version newer than the installed one, and
the size and SHA-512 of the bundle it downloads. Each pair is an ML-DSA-87 key and an ECDSA P-384
key, the signatures of CNSA 2.0 and CNSA 1.0, so a pair meets either suite.
Only publication signs that manifest, so no prerelease, draft or dry run can become a stable
update. TLS to `updates.kubetail.com` and to GitHub is not trusted. No long-lived minisign key is
left.

The two-key scheme stays as the
[ADR](../../../apps/desktop/docs/adr/2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md)
sets it, with a pair in place of each key: a current pair, an offline standby, a manifest per pair,
and rotation by promotion.

## The manifests

**The release writes an unsigned manifest**, `kubetail-desktop-<version>-updater-manifest.json`,
named like every other release file and attested with them:

```json
{
  "version": "0.2.0",
  "minisign_pubkey": "<the release's throwaway minisign public key, as tauri writes it>",
  "platforms": {
    "darwin-aarch64":  { "url": "…app.tar.gz", "size": 123456789, "sha512": "<128 hex>", "minisign_signature": "…" },
    "darwin-x86_64":   { "url": "…app.tar.gz", "size": …, "sha512": "…", "minisign_signature": "…" },
    "windows-x86_64":  { "url": "…amd64.msi",  "size": …, "sha512": "…", "minisign_signature": "…" },
    "windows-aarch64": { "url": "…arm64.msi",  "size": …, "sha512": "…", "minisign_signature": "…" }
  }
}
```

**Publication signs it**, once per updater pair, adding three fields to the signed bytes:
`"format": "kubetail-desktop-update/1"`, `"channel": "stable"` and `"key_id": "<16 hex>"`, the
pair's id. Both keys of the pair sign the same bytes. Each pair's envelope goes to
`https://updates.kubetail.com/desktop/stable/latest-<key id>.json`, the same URL as today:

```json
{
  "manifest": "<base64 of the signed bytes>",
  "ml_dsa_87_signature": "<base64>",
  "ecdsa_p384_signature": "<base64>"
}
```

- The platform keys are the plugin's `{{target}}` values, as today.
- `format`, `channel` and `key_id` are checked, so a manifest signed for one purpose, channel or pair
  cannot stand in for another.
- **Both signatures must verify against the same pair.** An ML-DSA-87 signature from one pair and an
  ECDSA P-384 signature from the other are refused.
- The envelope's three fields are all the app reads before the signatures are checked.
- The app reads at most 64 KiB of an envelope.

## The throwaway minisign key

`Update::install(bytes)` verifies a minisign signature against its `Updater`'s `pubkey`, and only
`Updater::check` or `Updater::restore_update` makes an `Update`. So:

- The release generates a minisign key with the pinned `cargo-tauri signer generate`, signs each
  bundle with it (`--app-version`, as today), writes its public key and signatures into the
  unsigned manifest, and deletes the private key.
- At install, the host builds an `Updater` with `.pubkey(minisign_pubkey)` and
  `.endpoints(vec![<the pair's pinned endpoint>])`: `UpdaterBuilder::build` returns `EmptyEndpoints`
  without one, and `restore_update` never fetches it. It hands `restore_update` the plugin's
  manifest shape made from the verified manifest's version, URL and minisign signature for its
  target.
- **The minisign check is not part of the trust.** A quantum attacker could derive the throwaway
  private key from its public half. What binds the bytes is the SHA-512 in the signed manifest,
  checked before `install` is called. A comment at the call says so.
- **The throwaway key is not the pair's ECDSA P-384 key.** Tauri's minisign format and the plugin's
  signing step would need the long-lived key in the release build, which holds no updater key.

## What it builds

**Task 1, by a maintainer: the keys**, as the rewritten `apps/desktop/docs/updater-key.md` says
(this is #1603): two pairs, the current pair's secrets set in `desktop-update-signing`, the standby
pair offline, all four public halves in `update-keys.json`. The current pair's ML-DSA-87 secret is
set; its ECDSA P-384 secret, the standby pair and the public halves are still to do, and the
`DESKTOP_UPDATE_ED25519_SIGNING_KEY` secret is deleted.

```sh
openssl genpkey -algorithm ML-DSA-87 -out updater-<date>-ml-dsa-87.pem
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve \
  -out updater-<date>-ecdsa-p384.pem
gh secret set DESKTOP_UPDATE_MLDSA87_SIGNING_KEY --env desktop-update-signing < updater-<date>-ml-dsa-87.pem
gh secret set DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY --env desktop-update-signing < updater-<date>-ecdsa-p384.pem
```

**`src-tauri/update-keys.json`** replaces `updater-standby.json`:

```json
{
  "current": {
    "ml_dsa_87": "<base64 DER>",
    "ecdsa_p384": "<base64 DER>",
    "endpoint": "https://updates.kubetail.com/desktop/stable/latest-<id>.json"
  },
  "standby": { "ml_dsa_87": "…", "ecdsa_p384": "…", "endpoint": "…latest-<id>.json" }
}
```

`plugins.updater` in `tauri.conf.json` keeps `windows.installMode` and an empty `pubkey`, which the
plugin's config requires; its `endpoints` and `requireSignedVersion` go. Until task 1, both pairs
are placeholders, empty with all-zero ids, which the host's test accepts and
`check-update-keys.sh` refuses.

**The host** (`src-tauri/src/updater/`). Every file but `platform.rs` and `install.rs` builds and is
tested on every platform.

- **`manifest.rs`**: `verify(envelope, pair) -> Result<Manifest, Refused>` decodes the envelope,
  checks the ML-DSA-87 signature with `aws_lc_rs::signature::ML_DSA_87` and the ECDSA P-384
  signature with `aws_lc_rs::signature::ECDSA_P384_SHA384_ASN1`, each against its key of the pair, and refuses unless both
  verify. Only then does it parse the signed bytes and check `format`, `channel` and `key_id`, and
  that the version has no prerelease part.
  `Manifest::update_for(target, installed)` returns the target's entry only when the version is
  newer, by semver.
- **`download.rs`**: `download(client, entry)` streams the bundle with `reqwest`, refuses it once
  more than `size` bytes arrive and when fewer do, whatever `Content-Length` says, and refuses a
  SHA-512 (`aws_lc_rs::digest::SHA512`) other than the entry's. It allocates at most `size`.
- **`install.rs`** (macOS and Windows): `prepare(app, pair, manifest, entry) -> Update` builds the
  `Updater` and calls `restore_update` as above; a `None` is refused. It is out of
  `.github/codecov.yml`'s `ignore`, so its tests count.
- **The check** fetches each pair's envelope, current pair first, and offers the update it
  verifies. A manifest that fails to verify fails that pair's check like a network error, and
  `check_each` lets the next pair's update through.
- **The install** downloads, then calls `prepare` and `install(bytes)`. A refused download puts the
  offer back, as a failed one does today.
- **`platform.rs`** keeps the wiring: the schedule, the tray offer, `stop_for_install` and the
  restart. The HTTP client keeps `CHECK_TIMEOUT`, `DOWNLOAD_STALL` and the User-Agent.

**Dependencies**, in `src-tauri/Cargo.toml`:

- `aws-lc-rs = "1.19"`, default features, for ML-DSA-87, ECDSA P-384 and SHA-512. It builds AWS-LC from C: check
  the macOS universal and the Windows arm64 builds, and enable `prebuilt-nasm` if the Windows x86_64
  runner has no NASM.
- `reqwest`, on every platform, at the version the plugin resolves; `base64` from dev to normal.

**The scripts**, in the repo's `scripts/`, so `make test-repo` runs their bats files. They replace
`apps/desktop/scripts/sign-updater.sh` and source `scripts/lib/ml-dsa.sh`.

- They source step 1's **`scripts/lib/ecdsa.sh`** too, for the pair's ECDSA P-384 key:
  `ecdsa_require_p384` refuses a key on another curve, and `ecdsa_sign` signs with SHA-384.

- **`check-update-keys.sh <update-keys.json>`** checks the public configuration alone, with no
  private key: both pairs are set, each `ml_dsa_87` is ML-DSA-87 and each `ecdsa_p384` is ECDSA P-384
  by its SubjectPublicKeyInfo, the four keys are distinct, and each endpoint is the stable prefix's
  `latest-<id>.json` for its pair's id.
- **`write-updater-manifest.sh <version> <dir>`** writes the unsigned manifest: the throwaway
  minisign key, the signatures, each bundle's size and SHA-512. It fetches `cargo-tauri` by
  SHA-256 as today; the bats tests pass a stub through `CARGO_TAURI`.
- **`sign-updater-manifest.sh <manifest> <version> <out dir>`** signs it. It refuses a version with a
  prerelease part or other than `<version>`, and an unsigned manifest that is not exactly the shape
  above: that shape is the contract between every past release and today's signer. It runs
  `check-update-keys.sh`, then checks that the current pair's secrets are the committed `current`
  and that no pair it signs with shares a key with the standby. It signs with
  `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY` and `DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY` and, when both are
  set, the two `_PREVIOUS` secrets. One previous secret without the other fails, and so does a
  previous pair that shares either key with the current pair or names the same envelope: two
  envelopes of one name would overwrite each other. All of this is checked before any envelope is
  written. It verifies each signature, writes the envelopes and prints their names.

**`release-desktop.yml`**: the `sign-updater` job becomes `write-updater-manifest`. It reads no
secret and runs in no environment. `check-desktop-release-files.sh` (step 1) expects the unsigned
manifest and no `latest-*.json`. **The `release` job runs `check-update-keys.sh` on the tag's
`update-keys.json` before it creates the draft**, dry runs included, so no build that embeds
placeholder or malformed keys becomes a release: such an app could never verify its next update.

**Publication runs from `main`, never from the release's tag.** A `release` event runs a workflow as
the tag's commit has it, with `github.ref` the tag, so a workflow it triggers would sign with
historical code. Two workflows split it:

- **`desktop-released.yml`**, new, on `release: released` for a `desktop/v*` tag: holds no secret
  and checks nothing. It runs `gh workflow run publish-desktop-updates.yml --ref main -f
  version=<version> -f dry_run=false` with the job's token (`actions: write`), passing the version
  as data.
- **`publish-desktop-updates.yml`** loses its `release` trigger and runs only by dispatch. It
  refuses to start unless `github.ref` is `refs/heads/main`. It has three jobs:

1. **`check`**: today's config and published-final check, for a dispatch.
2. **`sign`**, in `desktop-update-signing` on `ubuntu-26.04`, after `check`. **Its code and key
   policy are `main`'s**: it checks out `github.sha` (`persist-credentials: false`) for
   `sign-updater-manifest.sh`, `scripts/lib/ml-dsa.sh`, `scripts/lib/ecdsa.sh`,
   `update-keys.json` and `release-keys.json`. So republishing an older final after a rotation signs it with the keys in
   service, and no code from an old tag runs beside today's keys.

   **The release gives only its unsigned manifest, and the release key pair vouches for it.** `sign`
   downloads the manifest, `SHA512SUMS`, `SHA512SUMS.sig` and `SHA512SUMS.p384.sig` from the release
   and, before it reads a key, requires both:

   - `verify-release-checksums.sh desktop/v<version> <dir>
     kubetail-desktop-<version>-updater-manifest.json` (step 1) passes against `current` or, while
     it is kept, `previous` of `main`'s `release-keys.json`, both signatures by one pair. The
     ML-DSA-87 signature is the check that holds against a quantum attacker: the release key signed
     this exact file for this exact tag.
   - The manifest's attestation names `release-desktop.yml` at `refs/tags/desktop/v<version>`, as
     today. It records which run built the file, and is classical.

   Which historical release keys still count is `main`'s choice, by the files it keeps: a leaked
   key's half is deleted, so the finals it signed are never signed as updates again
   ([step 1's rotation](1-checksums.md#rotation)).

   `sign` writes the envelope names as a job output, `envelopes`, apart from the artifact, and its
   `github.run_attempt` as `run_attempt`.

   **A rerun signs or uploads nothing under a policy `main` has since changed.** A rerun keeps
   its run's `github.sha`, so it would check out the release keys and updater pairs `main` trusted
   when the run was dispatched, even after a key was revoked. Before it reads a key, `sign` runs
   **`scripts/check-signing-policy-current.sh <sha>`**: it fetches `main` and fails when any
   signing-policy path differs between `<sha>` and `main`'s head: `release-keys.json`,
   `src-tauri/update-keys.json`, the signing and planning
   scripts, `scripts/lib/` and `publish-desktop-updates.yml`. `upload` runs it before it plans, so
   a retried upload cannot republish an artifact signed under the old policy. Either failure needs
   a fresh dispatch.

   **A real `upload` touches S3 only when `sign` ran in the same attempt**: its `run_attempt`
   output equals `upload`'s own `github.run_attempt`. Retiring the previous pair deletes its
   secrets and changes no committed file, so the policy check cannot see it; rerunning only a
   failed `upload` would otherwise replay envelopes, and the expected names, for the retired pair.
   A rerun of all jobs signs again with the secrets set now.

   **A dry run** enters no environment. It signs with throwaway pairs, against a throwaway
   `update-keys.json`, release key and signed `SHA512SUMS` the step generates, and uploads that
   `update-keys.json` with the envelopes.
3. **`upload`**, in `updates`, with the envelopes from `sign` and its `envelopes` output:
   - Reads each version from the signed bytes (`.manifest | @base64d | fromjson | .version`), both
     where it checks the incoming version and where it compares with the live ones.
   - **Refuses a rollback across every live manifest, not file by file.** Without `force`, it fails
     before any upload or delete when the version is older than the highest version any live
     `latest-*.json` offers. After a rotation the incoming pair's file may not be live yet while a
     retired pair's newer one is, so a per-file comparison would pass and the delete below would
     move the channel backward.
   - **Leaves the prefix holding exactly the envelopes `sign` wrote.** It uploads each, and deletes
     every other live `latest-*.json`: a retired pair's manifest, signed by a pair no longer in
     service, would otherwise stay live and be read first by an app built when that pair was
     current.
     A delete only withholds an offer, so it needs no key and no `force`. The `updates` role gains
     `s3:DeleteObject` on the prefix, by hand.
   - `scripts/plan-updater-upload.sh <update-keys.json> <live dir> <envelope dir> <expected
     names> <version> <force>` takes the live envelopes and the new ones, and prints the uploads
     and deletes; the step runs them. A real run lists the live envelopes from the bucket, as
     today, and plans with `main`'s `update-keys.json`, checked out from `github.sha`, never the
     artifact's.
   - **A dry run plans against fixtures** and touches neither the bucket nor the role: the
     artifact's throwaway `update-keys.json`, and a live directory the step writes with a lower
     version under the throwaway current pair's name and a retired throwaway pair's envelope, so
     the plan shows an upload and a delete.
   - **The planner fails, printing no operation, before anything else**, keeping today's guard
     against an empty handoff: when the envelope directory holds other names than `<expected
     names>`, one missing or one extra, when those names lack the current pair's envelope
     (`latest-<current id>.json`, by `update-keys.json`), or when an envelope is not the version
     being published. Only then does it apply the rollback check. An incomplete artifact therefore
     never deletes a live manifest, the previous pair's included.

The `updates` environment holds no secrets, and no job holds both an updater key and the AWS role.

**Withdrawing a bad release** is a dispatch from `main` with `force`, republishing the last good
final. `sign` signs it with the pairs `main` names: `latest-<current id>.json` and, while a previous
pair is kept, `latest-<previous id>.json`. `upload` replaces those, newer live ones included, and
deletes every other manifest, a retired pair's included; the standby's endpoint stays absent. An
app checks its pairs in order and takes the first offer:

| The app trusts | Its endpoints after withdrawal | It is offered |
| --- | --- | --- |
| A, then standby B; A retired, B now current | A: deleted; B: the good final | The good final, if newer than it |
| B, then standby C | B: the good final; C: absent | The good final, if newer than it |

Apps that installed the bad release are offered nothing older, so a fixed release follows.

**Withdrawal stops the project's endpoints offering a release; it does not revoke the signature.**
A signed manifest carries no expiry. Anyone who kept the bad release's envelope and can answer an
app's request for its endpoint, by controlling `updates.kubetail.com` or breaking TLS to it, can
still offer it to an app that trusts the pair that signed it and runs an older version, and the app
installs it. `updater-key.md` says so in the withdrawal procedure. For a release that must never be
installed, the next release goes out soon, so apps move past its version and refuse it as not
newer.

**`apps/desktop/docs/updater-key.md`** is rewritten for the pairs, `update-keys.json`, the
`desktop-update-signing` secrets, signing at publication and withdrawal. Its rotation steps stay,
and retiring the previous pair now also removes its manifest at the next publication; after a
compromise, the check compares each live envelope's signed bytes with the release's attested
unsigned manifest.

## What it leaves alone

- The schedule, the tray offer, `check_each`, `stop_for_install` and the restart.
- Linux, which applies no update.
- `updates.kubetail.com` and its bucket. Its role gains only `s3:DeleteObject` on the prefix.

## Acceptance cases

Each is a test, named for what it holds. The host's fixtures are envelopes signed by
`openssl pkeyutl` with the throwaway pairs in `src-tauri/src/updater/testdata/`, so the tests prove
OpenSSL's ML-DSA-87 and ECDSA P-384 signatures verify in `aws-lc-rs`.

On every platform (`make test-desktop-host`):

- `update_refuses_bundle_whose_hash_differs_from_signed_manifest`.
- `update_refuses_version_not_newer_than_installed`: the installed version and an older one.
- `update_refuses_a_prerelease_or_another_channel`: a manifest signed by a pinned key for
  `0.3.0-rc.1`, and one whose channel is not `stable`, offer nothing.
- `update_refuses_manifest_not_signed_by_a_pinned_key`: a third pair, a signature cut by a byte, and
  signed bytes changed after signing.
- `update_refuses_manifest_signed_for_another_key`: signed by the standby, naming the current pair's
  id.
- `update_refuses_manifest_missing_either_signature`: each signature alone, valid, with the other
  absent, empty or cut by a byte, offers nothing.
- `update_refuses_signatures_from_two_pairs`: the current pair's ML-DSA-87 signature with the
  standby's ECDSA P-384 signature, and the reverse.
- `update_refuses_manifest_of_another_format`.
- `update_reads_nothing_before_the_signature_verifies`: signed bytes that are not JSON fail on the
  signature, not the parse.
- `update_refuses_manifest_over_the_size_limit`.
- `update_offers_nothing_for_a_target_the_manifest_lacks`.
- `download_refuses_more_bytes_than_the_signed_size`: a local server that answers with a chunked
  body, no `Content-Length`, longer than `size`; the download fails once `size` is passed, without
  reading the rest.
- `download_refuses_fewer_bytes_than_the_signed_size`: a local server whose declared and sent body
  is shorter than `size`.
- `the_updater_pins_its_keys_and_manifests` replaces
  `the_updater_pins_its_keys_manifests_and_signed_version`.
- `a_key_id_is_the_sha512_prefix_of_its_der` replaces `a_key_id_is_the_one_minisign_prints`.
- `a_retired_keys_withdrawn_manifest_lets_the_next_key_offer`: a client trusting A then B, against a
  local server where A's endpoint is 404 and B's holds a good final signed by B, offers the good
  final. With A's endpoint still holding a bad release signed by A, it offers the bad one: the
  case the delete exists for.

On macOS and Windows, the legs of `ci-desktop.yml`'s *Build and Test · Rust* that build the plugin:

- `a_verified_manifest_builds_restores_and_verifies_an_update`: `prepare` with a fixture manifest,
  minisign key and bundle returns an `Update` whose `verify` accepts the bundle, with no network.
- `prepare_refuses_a_release_not_newer_than_the_app`: `restore_update`'s `None` is refused.

Bats, on the Linux leg of *Test · Shell*:

- `write_updater_manifest_names_each_bundles_size_and_sha512`, and leaves no minisign private key.
- `sign_updater_manifest_refuses_a_prerelease` and `…_refuses_a_version_other_than_the_tag`.
- `sign_updater_manifest_writes_envelopes_openssl_verifies`, both signatures of each, each naming
  `stable` and its pair's id.
- It refuses an unset standby, a standby sharing a key with a pair it signs with, a current pair
  either of whose keys is not the committed one, and an endpoint that does not name its pair's id.
- `sign_updater_manifest_refuses_a_key_in_the_wrong_slot`: an ECDSA P-384 key as the ML-DSA-87
  secret, an ML-DSA-87 key as the ECDSA P-384 secret, and a P-256 key, each with its own public half
  pinned.
- `sign_updater_manifest_refuses_half_a_previous_pair`.
- `sign_updater_manifest_refuses_another_shape`: a missing `size`, an extra field, a missing target.
- `sign_updater_manifest_withdraws_across_a_rotation`: an unsigned manifest written while pair A was
  current, signed with today's `update-keys.json` (current B, standby C), yields
  `latest-<B>.json`, and `latest-<A>.json` too when A is kept as the previous pair, each verifying
  against its pair, and nothing for C.
- `plan_updater_upload_deletes_a_retired_keys_manifest`: live A and B, envelopes for B alone,
  plans an upload of B and a delete of A. With envelopes for A and B, it deletes nothing; it never
  plans a delete of a name it uploads.
- `plan_updater_upload_refuses_a_rollback_across_a_rotation`: A's live manifest offers 1.2.0, B has
  none live, and the envelope is B's for 1.1.0. Without `force` the plan fails and names no upload
  or delete, so the bucket is unchanged. With `force` it uploads B and deletes A.
- The same version as the highest live one is no rollback: it plans the upload without `force`.
- `plan_updater_upload_refuses_an_incomplete_handoff`: with live A and B, an empty envelope
  directory, one holding only the previous pair's envelope, one holding only the current pair's
  when `sign` named both, and one whose envelope names another version each fail with no
  operation printed.
- `sign_updater_manifest_refuses_a_previous_pair_sharing_a_key_with_the_current`: the same
  ML-DSA-87 key with another ECDSA P-384 key, and the reverse, each fail before any envelope is
  written.
- **A retried upload after the previous pair is retired**: `sign` writes envelopes for current B
  and previous A, `upload` fails, A's secrets are deleted, and only `upload` is rerun. It fails on
  the attempt check before touching S3, and A's endpoint stays deleted. Rerunning all jobs
  signs B alone and deletes A's endpoint. Checked in the rehearsal: the comparison is one `[ ]`
  test in the workflow.
- `check_signing_policy_current_refuses_a_revoked_release_key`: a run's commit still holds a
  `previous` release key, and `main` has since removed it. The check fails, as `sign`
  and a retried `upload` run it. A later commit to `main` that touches no policy path passes.
- `check_update_keys_refuses_placeholders`, a missing standby, an ECDSA P-384 key in an
  `ml_dsa_87` slot, a P-256 key in an `ecdsa_p384` slot, a key shared by both pairs and an endpoint naming another id; it accepts a well-formed
  file.
- `sign_updater_manifest_refuses_a_manifest_the_release_key_did_not_sign_for_the_tag`: a manifest
  changed after signing, a `SHA512SUMS.sig` signed for another tag, and one signed by a key `main`
  no longer keeps each fail before a key is read; one signed by `previous` passes, and one signed by
  a pair `main` never pinned fails.

Workflows:

- A dry run of `release-desktop.yml` passes without access to `desktop-update-signing` or
  `release-signing`. It could not before this step: the `sign-updater` job refused the
  placeholder keys. Its Apple and SignPath steps keep the credentials they use today.
- A dispatch of `publish-desktop-updates.yml` from a branch other than `main` fails before `sign`
  reads a key; a dry run from `main` passes without entering `desktop-update-signing` or
  `updates`, and its plan names an upload and a delete.
- A dry run of `release-desktop.yml` from a commit whose `update-keys.json` holds placeholders
  fails at `check-update-keys.sh`, before the draft.
- **From a release event**: publishing a draft `desktop/v*` final, with the keys provisioned, runs
  `desktop-released.yml`, which dispatches `publish-desktop-updates.yml` on `main` with that version
  and `dry_run=false`; its `sign` job checks out `main`'s commit, and the envelopes reach the
  bucket. Publishing a prerelease runs neither. Checked on the first final after this step lands,
  and before it in the rehearsal below.

**The rehearsal** runs the chain from release event to bucket on a fork, with nothing in the shipped
workflows to enable it. Everything it needs lives on a throwaway branch of the fork, merged into the
fork's `main` for the run and never proposed upstream:

- The two `github.repository == 'kubetail-org/kubetail'` guards name the fork.
- `release-desktop.yml` is replaced by a stand-in of the same name that runs
  `write-updater-manifest.sh` over fixture bundles with a stub `cargo-tauri`, writes and signs
  both checksum lists with `write-release-checksums.sh`, attests its files and creates a draft release. The attestation names `release-desktop.yml` at the tag, which is what
  `sign` checks, so the publisher runs unchanged; no Apple or SignPath credential is needed.
- `update-keys.json` holds throwaway pairs, and `release-keys.json` throwaway release keys. The
  fork's `desktop-update-signing` and `release-signing` environments hold their private
  halves, and its `updates` environment its own bucket and role.

The run: tag `desktop/v0.0.1`, let the stand-in make the draft, publish it, and check that
`publish-desktop-updates.yml` ran on the fork's `main`, signed with the throwaway keys and wrote the
envelopes to the fork's bucket. Then publish `0.0.2`, rotate the fork's keys, and dispatch `0.0.1`
from the fork's `main` with `dry_run=false` both times, since a dispatch defaults to a dry run:
without `force` it is refused and the bucket is unchanged; with `force` the retired pair's manifest
is gone from the bucket and the new current pair's holds `0.0.1`.

Then rotate the fork's release key pair as a planned rotation, publish `0.0.3` signed by the new
pair, and withdraw it by dispatching `0.0.2` with `force`: `sign` accepts
`0.0.2`'s checksums through `previous`. Rerun that dispatch after removing `previous` from the
fork's `main`: it fails at `check-signing-policy-current.sh`.

Last, with a previous pair kept, make the fork's `upload` fail once (a bucket policy denying the
put), delete the previous pair's secrets, and rerun only the failed `upload`: it fails on the
attempt check and the bucket is unchanged.

By hand, before the first release with the keys: on macOS and Windows, against a manifest served
locally, an update installs and restarts, and a bundle changed by one byte is refused and offered
again.

## Checks

```sh
make lint-desktop vet-desktop test-desktop
make cover-desktop
make lint-repo-sh test-repo lint-repo-yaml lint-repo-md
```

`aws-lc-rs` and `reqwest` change `Cargo.lock` and `licenses/THIRD_PARTY_NOTICES.md`.

## When it lands

- New desktop ADR `apps/desktop/docs/adr/<date>-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md`,
  superseding `2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md`: the two-key scheme
  carried over with pairs, ML-DSA-87 and ECDSA P-384 both required and why, CNSA 2.0 and CNSA 1.0, signing at publication
  with `main`'s code and keys in an environment apart from the AWS role, dispatched on
  `main` by the release event, the release key vouching for the manifest at publication, the
  bucket holding only the keys in service, withdrawal across a
  rotation, the throwaway minisign key, and why not a fork of
  the plugin or our own installers. Flip the old one's status and repoint every link:
  `src-tauri/src/updater/CLAUDE.md`, `mod.rs`'s module comment, the workflows, `updater-key.md` and
  `docs/security-model/supply-chain.md`.
- `apps/desktop/docs/adr/2026-11-08-release-files-are-named-kubetail-product-version-os-arch.md`:
  its exception for `latest-<id>.json` goes, since the release no longer carries them. A new ADR
  supersedes it without the exception, and its links move.
- `src-tauri/src/updater/CLAUDE.md`: *The check*, *The install* and *The keys* describe the
  manifest, its verification, the size and SHA-512, and signing at publication. *Publishing* names
  `desktop-released.yml`'s dispatch on `main` and the upload's deletes.
- `docs/security-model/supply-chain.md`: the updater rows (SUPPLY-21, SUPPLY-34 and those citing
  the renamed tests) cite the new tests. Among `main`'s workflows only `publish-desktop-updates.yml`'s
  `sign` job enters `desktop-update-signing`, but the environment also admits any workflow on
  `staging`, which only admins can push: the security model states that boundary as accepted, and
  that restricting the environment to `main` closes it. Only `upload` enters `updates`.
- A dated note under `apps/desktop/docs/security/` for the change of key type.
