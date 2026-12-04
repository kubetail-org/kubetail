# Step 2a: the updater trusts ML-DSA-87 keys and a manifest signed at publication

Status: Planned

Needs: step 1.

## Goal

After this step, the desktop app installs an update only when a manifest signed by one of its two
ML-DSA-87 keys for the `stable` channel names a final version newer than the installed one, and
the size and SHA-512 of the bundle it downloads. Only publication signs that manifest, so no
prerelease, draft or dry run can become a stable update. TLS to `updates.kubetail.com` and to
GitHub is not trusted. No long-lived Ed25519 key is left.

The two-key scheme stays as the
[ADR](../../../apps/desktop/docs/adr/2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md)
sets it: a current key, an offline standby, a manifest per key, and rotation by promotion.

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

**Publication signs it**, once per updater key, adding three fields to the signed bytes:
`"format": "kubetail-desktop-update/1"`, `"channel": "stable"` and `"key_id": "<16 hex>"`. Each
key's envelope goes to `https://updates.kubetail.com/desktop/stable/latest-<key id>.json`, the same
URL as today:

```json
{ "manifest": "<base64 of the signed bytes>", "signature": "<base64 ML-DSA-87 signature>" }
```

- The platform keys are the plugin's `{{target}}` values, as today.
- `format`, `channel` and `key_id` are checked, so a manifest signed for one purpose, channel or key
  cannot stand in for another.
- The envelope's two fields are all the app reads before the signature is checked.
- The app reads at most 64 KiB of an envelope.

## The throwaway minisign key

`Update::install(bytes)` verifies a minisign signature against its `Updater`'s `pubkey`, and only
`Updater::check` or `Updater::restore_update` makes an `Update`. So:

- The release generates a minisign key with the pinned `cargo-tauri signer generate`, signs each
  bundle with it (`--app-version`, as today), writes its public key and signatures into the
  unsigned manifest, and deletes the private key.
- At install, the host builds an `Updater` with `.pubkey(minisign_pubkey)` and
  `.endpoints(vec![<the key's pinned endpoint>])`: `UpdaterBuilder::build` returns `EmptyEndpoints`
  without one, and `restore_update` never fetches it. It hands `restore_update` the plugin's
  manifest shape made from the verified manifest's version, URL and minisign signature for its
  target.
- **The minisign check is not part of the trust.** A quantum attacker could derive the throwaway
  private key from its public half. What binds the bytes is the SHA-512 in the ML-DSA-87 signed
  manifest, checked before `install` is called. A comment at the call says so.

## What it builds

**Task 1, by a maintainer: the keys**, as the rewritten `apps/desktop/docs/updater-key.md` says
(this is #1603): two ML-DSA-87 keys, the current one's secrets set, the standby offline, both
public halves in `updater-keys.json`.

**`src-tauri/updater-keys.json`** replaces `updater-standby.json`:

```json
{
  "current": { "pubkey": "<base64 DER>", "endpoint": "https://updates.kubetail.com/desktop/stable/latest-<id>.json" },
  "standby": { "pubkey": "<base64 DER>", "endpoint": "…latest-<id>.json" }
}
```

`plugins.updater` in `tauri.conf.json` keeps `windows.installMode` and an empty `pubkey`, which the
plugin's config requires; its `endpoints` and `requireSignedVersion` go. Until task 1, both keys are
placeholders, empty with all-zero ids, which the test accepts and the signer refuses.

**The host** (`src-tauri/src/updater/`). Every file but `platform.rs` and `install.rs` builds and is
tested on every platform.

- **`manifest.rs`**: `verify(envelope, key) -> Result<Manifest, Refused>` decodes the envelope,
  checks the ML-DSA-87 signature with `aws_lc_rs::signature::ML_DSA_87`, then parses the signed
  bytes and checks `format`, `channel` and `key_id`, and that the version has no prerelease part.
  `Manifest::update_for(target, installed)` returns the target's entry only when the version is
  newer, by semver.
- **`download.rs`**: `download(client, entry)` streams the bundle with `reqwest`, refuses it once
  more than `size` bytes arrive and when fewer do, whatever `Content-Length` says, and refuses a
  SHA-512 (`aws_lc_rs::digest::SHA512`) other than the entry's. It allocates at most `size`.
- **`install.rs`** (macOS and Windows): `prepare(app, key, manifest, entry) -> Update` builds the
  `Updater` and calls `restore_update` as above; a `None` is refused. It is out of
  `.github/codecov.yml`'s `ignore`, so its tests count.
- **The check** fetches each key's envelope, current key first, and offers the update it verifies.
  A manifest that fails to verify fails that key's check like a network error, and `check_each`
  lets the next key's update through.
- **The install** downloads, then calls `prepare` and `install(bytes)`. A refused download puts the
  offer back, as a failed one does today.
- **`platform.rs`** keeps the wiring: the schedule, the tray offer, `stop_for_install` and the
  restart. The HTTP client keeps `CHECK_TIMEOUT`, `DOWNLOAD_STALL` and the User-Agent.

**Dependencies**, in `src-tauri/Cargo.toml`:

- `aws-lc-rs = "1.19"`, default features, for ML-DSA-87 and SHA-512. It builds AWS-LC from C: check
  the macOS universal and the Windows arm64 builds, and enable `prebuilt-nasm` if the Windows x86_64
  runner has no NASM.
- `reqwest`, on every platform, at the version the plugin resolves; `base64` from dev to normal.

**The scripts**, in the repo's `scripts/`, so `make test-repo` runs their bats files. They replace
`apps/desktop/scripts/sign-updater.sh` and source `scripts/lib/ml-dsa.sh`.

- **`write-updater-manifest.sh <version> <dir>`** writes the unsigned manifest: the throwaway
  minisign key, the signatures, each bundle's size and SHA-512. It fetches `cargo-tauri` by
  SHA-256 as today; the bats tests pass a stub through `CARGO_TAURI`.
- **`sign-updater-manifest.sh <manifest> <version> <out dir>`** signs it. It refuses a version with a
  prerelease part or other than `<version>`, and an unsigned manifest that is not exactly the shape
  above: that shape is the contract between every past release and today's signer. It keeps today's checks: the current key is the
  committed `current`, the standby is set and is no key it signs with, each endpoint names its key's
  id. It signs with `UPDATER_SIGNING_KEY` and, when set, `UPDATER_SIGNING_KEY_PREVIOUS`, verifies
  each signature, and writes the envelopes.

**`release-desktop.yml`**: the `sign-updater` job becomes `write-updater-manifest`. It reads no
secret and runs in no environment. `check-desktop-release-files.sh` (step 1) expects the unsigned
manifest and no `latest-*.json`.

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
2. **`sign`**, in `production` on `ubuntu-26.04`, after `check`. **Its code and key policy are
   `main`'s**: it checks out `github.sha` (`persist-credentials: false`) for
   `sign-updater-manifest.sh`, `scripts/lib/ml-dsa.sh` and `updater-keys.json`. **The release gives
   only its unsigned manifest**, downloaded from it and verified against its attestation by
   `release-desktop.yml` at `refs/tags/desktop/v<version>`. So republishing an older final after a
   rotation signs it with the keys in service, and no code from an old tag runs beside today's key.
   A dry run signs with throwaway keys and a throwaway `updater-keys.json` the step generates, and
   reads neither ML-DSA secret.
3. **`upload`**, in `updates`, with the envelopes from `sign`:
   - Reads each version from the signed bytes (`.manifest | @base64d | fromjson | .version`), both
     where it checks the incoming version and where it compares with the live ones.
   - **Refuses a rollback across every live manifest, not file by file.** Without `force`, it fails
     before any upload or delete when the version is older than the highest version any live
     `latest-*.json` offers. After a rotation the incoming key's file may not be live yet while a
     retired key's newer one is, so a per-file comparison would pass and the delete below would
     move the channel backward.
   - **Leaves the prefix holding exactly the envelopes `sign` wrote.** It uploads each, and deletes
     every other live `latest-*.json`: a retired key's manifest, signed by a key no longer in
     service, would otherwise stay live and be read first by an app built when that key was current.
     A delete only withholds an offer, so it needs no key and no `force`. The `updates` role gains
     `s3:DeleteObject` on the prefix, by hand.
   - `scripts/plan-updater-upload.sh <updater-keys.json> <live dir> <envelope dir> <version>
     <force>` takes the live envelopes and the new ones, and prints the uploads and deletes; the
     step runs them, and a dry run prints the plan alone. The job checks out `github.sha` for it and
     for `updater-keys.json`.
   - **The planner fails, printing no operation, before anything else**, keeping today's guard
     against an empty handoff: when the envelope directory is empty, when it lacks the current
     key's envelope (`latest-<current id>.json`, by `updater-keys.json`), or when an envelope is
     not the version being published. Only then does it apply the rollback check. An incomplete
     artifact therefore never deletes a live manifest.

The `updates` environment still holds no secrets, and no job holds both the updater key and the
AWS role.

**Withdrawing a bad release** is a dispatch from `main` with `force`, republishing the last good
final. `sign` signs it with the keys `main` names: `latest-<current id>.json` and, while a previous
key is kept, `latest-<previous id>.json`. `upload` replaces those, newer live ones included, and
deletes every other manifest, a retired key's included; the standby's endpoint stays absent. An
app checks its keys in order and takes the first offer:

| The app trusts | Its endpoints after withdrawal | It is offered |
| --- | --- | --- |
| A, then standby B; A retired, B now current | A: deleted; B: the good final | The good final, if newer than it |
| B, then standby C | B: the good final; C: absent | The good final, if newer than it |

Apps that installed the bad release are offered nothing older, so a fixed release follows.

**Withdrawal stops the project's endpoints offering a release; it does not revoke the signature.**
A signed manifest carries no expiry. Anyone who kept the bad release's envelope and can answer an
app's request for its endpoint, by controlling `updates.kubetail.com` or breaking TLS to it, can
still offer it to an app that trusts the key that signed it and runs an older version, and the app
installs it. `updater-key.md` says so in the withdrawal procedure. For a release that must never be
installed, the next release goes out soon, so apps move past its version and refuse it as not
newer.

**`apps/desktop/docs/updater-key.md`** is rewritten for ML-DSA-87, `updater-keys.json`, the new
secrets, signing at publication and withdrawal. Its rotation steps stay, and retiring the previous
key now also removes its manifest at the next publication; after a compromise, the
check compares each live envelope's signed bytes with the release's attested unsigned manifest.

## What it leaves alone

- The schedule, the tray offer, `check_each`, `stop_for_install` and the restart.
- Linux, which applies no update.
- `updates.kubetail.com` and its bucket. Its role gains only `s3:DeleteObject` on the prefix.

## Acceptance cases

Each is a test, named for what it holds. The host's fixtures are envelopes signed by
`openssl pkeyutl` with the throwaway key in `src-tauri/src/updater/testdata/`, so the tests prove
OpenSSL's signatures verify in `aws-lc-rs`.

On every platform (`make test-desktop-host`):

- `update_refuses_bundle_whose_hash_differs_from_signed_manifest`.
- `update_refuses_version_not_newer_than_installed`: the installed version and an older one.
- `update_refuses_a_prerelease_or_another_channel`: a manifest signed by a pinned key for
  `0.3.0-rc.1`, and one whose channel is not `stable`, offer nothing.
- `update_refuses_manifest_not_signed_by_a_pinned_key`: a third key, a signature cut by a byte, and
  signed bytes changed after signing.
- `update_refuses_manifest_signed_for_another_key`: signed by the standby, naming the current key's
  id.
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
- `sign_updater_manifest_writes_envelopes_openssl_verifies`, each naming `stable` and its key id.
- It refuses an unset standby, a standby it signs with, a current key that is not the committed
  one, and an endpoint that does not name its key's id.
- `sign_updater_manifest_refuses_another_shape`: a missing `size`, an extra field, a missing target.
- `sign_updater_manifest_withdraws_across_a_rotation`: an unsigned manifest written while key A was
  current, signed with today's `updater-keys.json` (current B, standby C), yields
  `latest-<B>.json`, and `latest-<A>.json` too when A is kept as the previous key, each verifying
  against its key, and nothing for C.
- `plan_updater_upload_deletes_a_retired_keys_manifest`: live A and B, envelopes for B alone,
  plans an upload of B and a delete of A. With envelopes for A and B, it deletes nothing; it never
  plans a delete of a name it uploads.
- `plan_updater_upload_refuses_a_rollback_across_a_rotation`: A's live manifest offers 1.2.0, B has
  none live, and the envelope is B's for 1.1.0. Without `force` the plan fails and names no upload
  or delete, so the bucket is unchanged. With `force` it uploads B and deletes A.
- The same version as the highest live one is no rollback: it plans the upload without `force`.
- `plan_updater_upload_refuses_an_incomplete_handoff`: with live A and B, an empty envelope
  directory, one holding only the previous key's envelope, and one whose envelope names another
  version each fail with no operation printed.

Workflows:

- A dry run of `release-desktop.yml` passes without access to `UPDATER_SIGNING_KEY*` or
  `KUBETAIL_RELEASE_SIGNING_KEY*`. It could not before this step: the `sign-updater` job refused the
  placeholder keys. Its Apple and SignPath steps keep the credentials they use today.
- A dispatch of `publish-desktop-updates.yml` from a branch other than `main` fails before `sign`
  reads a key; a dry run from `main` passes without access to the ML-DSA secrets.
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
  `write-updater-manifest.sh` over fixture bundles with a stub `cargo-tauri`, attests its files and
  creates a draft release. The attestation names `release-desktop.yml` at the tag, which is what
  `sign` checks, so the publisher runs unchanged; no Apple or SignPath credential is needed.
- `updater-keys.json` holds throwaway keys. The fork's `production` environment holds their private
  halves, and its `updates` environment its own bucket and role.

The run: tag `desktop/v0.0.1`, let the stand-in make the draft, publish it, and check that
`publish-desktop-updates.yml` ran on the fork's `main`, signed with the throwaway keys and wrote the
envelopes to the fork's bucket. Then publish `0.0.2`, rotate the fork's keys, and dispatch `0.0.1`
from the fork's `main` with `dry_run=false` both times, since a dispatch defaults to a dry run:
without `force` it is refused and the bucket is unchanged; with `force` the retired key's manifest
is gone from the bucket and the new current key's holds `0.0.1`.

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

- New desktop ADR `apps/desktop/docs/adr/<date>-the-updater-trusts-ml-dsa-87-keys-and-a-manifest-signed-at-publication.md`,
  superseding `2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md`: the two-key scheme
  carried over, ML-DSA-87, signing at publication with `main`'s code and keys, dispatched on
  `main` by the release event, the bucket holding only the keys in service, withdrawal across a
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
  the renamed tests) cite the new tests; only `publish-desktop-updates.yml`'s `sign` job reads
  `UPDATER_SIGNING_KEY`.
- A dated note under `apps/desktop/docs/security/` for the change of key type.
