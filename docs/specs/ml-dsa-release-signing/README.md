# Sign releases with ML-DSA-87

Answers [#1950](https://github.com/kubetail-org/kubetail/issues/1950).

## Goal

Every signature a release publishes uses classical cryptography: minisign's Ed25519 for the
desktop updater, GPG for `SHA256SUMS`, and keyless cosign's ECDSA for images. A quantum
computer that breaks elliptic curves or RSA forges each of them.

After this sequence, each of those is backed by an **ML-DSA-87** signature (FIPS 204, category 5,
the parameter set CNSA 2.0 requires):

- The desktop updater trusts only ML-DSA-87 keys. It installs a bundle only when a manifest signed
  by one of them for the stable channel names its version and the bundle's size and SHA-512.
- CLI and desktop releases publish `SHA512SUMS` and `SHA512SUMS.sig`, signed by a release key.
- Each image release attaches an ML-DSA-87 signature over its name and digest to the image.

No desktop release has shipped an updater key yet (`plugins.updater.pubkey` is empty, #1603), so no
installed app needs to migrate.

## Steps

| Step | Builds | Needs |
| --- | --- | --- |
| [1](1-checksums.md) | The shared ML-DSA-87 tooling and its CI leg, the release key, and `SHA512SUMS` with its signature in the CLI and desktop releases | nothing |
| [2a](2a-updater.md) | The updater's ML-DSA-87 keys, the manifest signed at publication, and the host's verification | 1 |
| [2b](2b-images.md) | A signed statement for each image name and digest, attached to the image | 1 |

2a and 2b touch different files and can be built at once.

## What differs from the issue

Reading the code changed six of the issue's steps.

1. **`Update::install(bytes)` checks the minisign signature.** In `tauri-plugin-updater` 2.14.1,
   `install` calls `Update::verify` (`updater.rs:921`), and `Update` has private fields, so only
   `Updater::check` or `Updater::restore_update` makes one. Step 2a keeps the plugin and signs each
   release with a **throwaway minisign key** whose public half is in the ML-DSA-87 signed manifest.
   Trust rests on the ML-DSA-87 signature and the SHA-512; the minisign check is plumbing the
   plugin demands.
2. **ML-DSA is stable in `aws-lc-rs`.** Since 1.18 it is `aws_lc_rs::signature::ML_DSA_87`. Its
   FIPS validation covers only the `fips` feature, which the app does not use; it is chosen as the
   maintained implementation, not for the certificate.
3. **`ubuntu-24.04` ships OpenSSL 3.0**, which cannot sign ML-DSA (see [*OpenSSL*](#openssl)).
4. **`SHA256SUMS` stays.** `scripts/install.sh` and the krew, AUR, winget, Chocolatey and OBS
   publish workflows read it, and those formats take SHA-256 alone. It is listed in `SHA512SUMS`,
   so the ML-DSA-87 signature covers it. Only `SHA256SUMS.asc` goes.
5. **The GPG secrets stay.** `KUBETAIL_BOT_GPG_SIGNING_KEY` also signs the Launchpad upload and the
   winget and MacPorts commits. Step 1 removes it from the two release workflows only.
6. **Only the CLI has GitHub releases**, so an image's signature is attached to the image as an
   OCI referrer.

The issue's `verify_signed_version` is the plugin's `requireSignedVersion`.

## Keys

| Key | Signs | Private half | Public half |
| --- | --- | --- | --- |
| Release key | `SHA512SUMS`; image statements | `KUBETAIL_RELEASE_SIGNING_KEY` and `_PASSWORD`, `production` environment; an offline copy | `kubetail-release.pub.pem` at the repo root; fingerprint in `README.md` |
| Updater current key | Stable update manifests, at publication | `UPDATER_SIGNING_KEY` and `_PASSWORD`, `production` environment; an offline copy | `src-tauri/updater-keys.json`, `current` |
| Updater standby key | Nothing until promoted | Offline only, apart from the current key's copy | `src-tauri/updater-keys.json`, `standby` |
| Updater previous key | Manifests for apps two rotations behind, while kept | `UPDATER_SIGNING_KEY_PREVIOUS` and `_PREVIOUS_PASSWORD` | None committed |

- **Every key is ML-DSA-87**, a PKCS#8 PEM encrypted with its own password
  (`openssl genpkey -algorithm ML-DSA-87 -aes-256-cbc`). Signing passes the password with
  `-passin env:…`, never on the command line.
- **The release key is apart from the updater keys.** Every installed app trusts the updater keys
  without asking, so a leak of the release key must not hand them over.
- **A key's id is the first 8 bytes of the SHA-512 of its DER SubjectPublicKeyInfo**, as 16
  uppercase hex digits, which keeps today's `latest-<16 hex>.json` names. An id names a file; trust
  comes from the pinned key.
- **The release key's fingerprint is the whole SHA-512** of the same DER.
- **The updater keys are base64 of their DER in `updater-keys.json`**, one line each.
- **Signatures are pure ML-DSA with an empty context**, what `openssl pkeyutl -sign -rawin` makes and
  `aws-lc-rs`'s `verify_sig` checks. A signature is 4,627 bytes, a public key 2,614 as DER.
- **The release key has no standby.** A rotation publishes a new key and fingerprint
  ([step 1](1-checksums.md#rotation)).

## When a key signs

The two kinds of key say different things, so they sign at different times.

- **An updater key authorizes an install.** It signs a stable update manifest only at publication,
  in `publish-desktop-updates.yml`, after its check that the release is a published final. No
  prerelease, draft or dry run carries an updater signature: `release-desktop.yml` holds no updater
  key and writes the manifest unsigned, attested like every release file. The signed bytes name the
  `stable` channel.
- **The release key says what a release built.** It signs `SHA512SUMS` and image statements in a
  real release's own job, before the draft release exists, prereleases included, as GPG and cosign
  sign today. Nothing installs from it automatically: a user checks a file they chose.
- **Dry runs sign with a throwaway key** generated in the job, so the steps run and no production
  key is read.
- **Every signing script refuses a key that is not ML-DSA-87**, by the algorithm of its public half,
  so a matching key pair of another parameter set cannot sign.

## Fixture keys and real keys

| Runs with | What |
| --- | --- |
| A throwaway key the test generates | Every bats test; every dry run |
| The throwaway key in `src-tauri/src/updater/testdata/` | The host's tests. It is a test fixture and signs nothing else. |
| The real keys | A real CLI or desktop release, image release and desktop publication |

The scripts refuse placeholder public keys and a key that is not the committed one, so the first
real release after a step lands fails until a maintainer has provisioned its keys. Each step's
first task is that provisioning.

## OpenSSL

**Every job that signs or verifies ML-DSA runs on `ubuntu-26.04`**, whose OpenSSL is 3.5.5: the
signing jobs of the release and publish workflows, and the Linux leg of `ci-repo.yml`'s
*Test · Shell*. Step 1 moves that leg. The scripts check `openssl version` and fail below 3.5.

On the macOS and Windows legs, whose OpenSSL may predate 3.5, an ML-DSA bats test skips with its
reason. With `REQUIRE_ML_DSA=1`, which the Linux leg sets, it fails instead, so CI cannot pass with
the tests skipped.

## What goes

- `SHA256SUMS.asc` and the GPG steps in `release-cli.yml` and `release-desktop.yml`.
- The minisign keys and `TAURI_SIGNING_PRIVATE_KEY*`.
- `src-tauri/updater-standby.json`, replaced by `updater-keys.json`.
- `apps/desktop/scripts/sign-updater.sh`, replaced by two scripts in `scripts/`.
- The tauri-shaped `latest-<id>.json`, replaced by the signed envelope.

Keyless cosign and the GitHub build provenance attestations stay: they record which run built what.

## Not in scope

- **The first download.** Installers reach users over TLS, and macOS notarization and Windows
  Authenticode are RSA or ECDSA.
- **LMS and XMSS** (NIST SP 800-208). They are stateful, and a reused state lets the key be forged.
- **SLH-DSA.** Its signatures are 17 to 50 KB, and nothing here needs it over ML-DSA.
- **Post-quantum TLS** to `updates.kubetail.com` and GitHub. The signed manifest makes the transport
  untrusted.
- **Freeze and replay**: the manifests carry no expiry. A host that serves an old signed manifest
  withholds updates, which the existing ADR accepts. One that serves a withdrawn release's
  manifest can still offer it to an older app that trusts its key ([step 2a](2a-updater.md)).

## Things to watch

- Never paste a private key or a password into a chat, an issue or a pull request.
- The two updater private keys are never kept together, nor the release key with either.
- A change to the security boundary ships with a test named for the property.

## Open questions

1. **Whether Docker Hub keeps an OCI referrer** attached by `oras attach`. GHCR does. If Docker Hub
   drops it, step 2b attaches the signature on GHCR alone and the docs say so.
