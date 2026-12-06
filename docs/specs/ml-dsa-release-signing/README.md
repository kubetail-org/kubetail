# Sign releases with ML-DSA-87

Answers [#1950](https://github.com/kubetail-org/kubetail/issues/1950).

## Goal

Every signature a release publishes uses classical cryptography: minisign's Ed25519 for the
desktop updater, GPG for `SHA256SUMS`, and keyless cosign's ECDSA for images. A quantum
computer that breaks elliptic curves or RSA forges each of them.

After this sequence, the desktop updater and the release checksums are backed by an **ML-DSA-87**
signature (FIPS 204, category 5, CNSA 2.0's general-purpose signature at the level it requires):

- The desktop updater trusts pairs of keys, one ML-DSA-87 and one ECDSA P-384, the signatures of
  CNSA 2.0 and CNSA 1.0, so a pair meets either suite. It installs a bundle only
  when a manifest signed by both keys of one pair for the stable channel names its version and the
  bundle's size and SHA-512.
- CLI and desktop releases publish `SHA256SUMS` and `SHA512SUMS`, each signed by a release key
  pair, one ML-DSA-87 and one ECDSA P-384 key, in `.sig` and `.p384.sig`, and by the GPG key that
  signs `SHA256SUMS` today, in `.asc`.

Images keep keyless cosign until step 2b is built.

No desktop release has shipped an updater key yet (`plugins.updater.pubkey` is empty, #1603), so no
installed app needs to migrate.

## Steps

| Step | Builds | Needs |
| --- | --- | --- |
| [1](1-checksums.md) | The shared ML-DSA-87 and ECDSA P-384 tooling and its CI leg, the release key pair, and both checksum lists with their ML-DSA-87, ECDSA P-384 and GPG signatures in the CLI and desktop releases | nothing |
| [2a](2a-updater.md) | The updater's key pairs, the manifest signed at publication, and the host's verification | 1 |
| [2b](2b-images.md) | Deferred: a signed statement for each image name and digest, attached to the image | 1 |

2a and 2b touch different files and could be built at once. 2b waits until the cluster images'
signing changes.

## What differs from the issue

Reading the code changed six of the issue's steps.

1. **`Update::install(bytes)` checks the minisign signature.** In `tauri-plugin-updater` 2.14.1,
   `install` calls `Update::verify` (`updater.rs:921`), and `Update` has private fields, so only
   `Updater::check` or `Updater::restore_update` makes one. Step 2a keeps the plugin and signs each
   release with a **throwaway minisign key** whose public half is in the signed manifest.
   Trust rests on the manifest's two signatures and the SHA-512; the minisign check is plumbing the
   plugin demands.
2. **ML-DSA is stable in `aws-lc-rs`.** Since 1.18 it is `aws_lc_rs::signature::ML_DSA_87`. Its
   FIPS validation covers only the `fips` feature, which the app does not use; it is chosen as the
   maintained implementation, not for the certificate.
3. **`ubuntu-24.04` ships OpenSSL 3.0**, which cannot sign ML-DSA (see [*OpenSSL*](#openssl)).
4. **`SHA256SUMS` stays, with its own ML-DSA-87 signature.** `scripts/install.sh` and the krew,
   AUR, winget, Chocolatey and OBS publish workflows read it, and those formats take SHA-256 alone,
   so a tool that checks it needs no `SHA512SUMS`.
5. **GPG stays beside ML-DSA-87.** Each list keeps a `.asc`, so users and tools that check GPG
   today keep working. The release jobs read a copy of `KUBETAIL_BOT_GPG_SIGNING_KEY` from
   `release-signing`; `production` keeps its own for the Launchpad upload and the winget and
   MacPorts commits.
6. **Only the CLI has GitHub releases**, so an image's signature is attached to the image as an
   OCI referrer.

The issue's `verify_signed_version` is the plugin's `requireSignedVersion`.

## Keys

| Key | Signs | Private half | Public half |
| --- | --- | --- | --- |
| Release key pair, current, ML-DSA-87 and ECDSA P-384 | `SHA256SUMS` and `SHA512SUMS` | `RELEASE_MLDSA87_SIGNING_KEY` and `RELEASE_ECDSA_P384_SIGNING_KEY`, `release-signing` environment; an offline copy | `release-keys.json` at the repo root, `current`; fingerprints on the keys page, in DNS and in `SECURITY.md` |
| Release key pair, previous | Nothing; publication accepts finals it signed, while kept | Its offline copy | `release-keys.json`, `previous` |
| Updater current pair, ML-DSA-87 and ECDSA P-384 | Stable update manifests, at publication | `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY` and `DESKTOP_UPDATE_ECDSA_P384_SIGNING_KEY`, `desktop-update-signing` environment; an offline copy | `src-tauri/update-keys.json`, `current` |
| Updater standby pair | Nothing until promoted | Offline only, apart from the current pair's copy | `src-tauri/update-keys.json`, `standby` |
| Updater previous pair | Manifests for apps two rotations behind, while kept | `DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_PREVIOUS` and `DESKTOP_UPDATE_ECDSA_P384_SIGNING_KEY_PREVIOUS` | None committed |

- **Each secret is an unencrypted PKCS#8 PEM** (`openssl genpkey -algorithm ML-DSA-87`, or
  `-algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve`). The environment's protection is what guards it. Each offline copy is
  encrypted (`openssl pkey -aes-256-cbc`).
- **An updater pair is one ML-DSA-87 key and one ECDSA P-384 key, and a manifest needs both
  signatures.** A forgery then needs a break of ML-DSA-87 or of its implementation *and* of
  ECDSA P-384. The keys of a pair rotate together.
- **Each pair is one ML-DSA-87 key and one ECDSA P-384 key**, the signatures of CNSA 2.0 and CNSA
  1.0, so a pair meets either suite.
- **The release key pair is apart from the updater keys.** Every installed app trusts the updater
  keys without asking, so a leak of a release key must not hand them over.
- **A key's id is the first 8 bytes of the SHA-512 of its DER SubjectPublicKeyInfo**, as 16
  uppercase hex digits, which keeps today's `latest-<16 hex>.json` names. A pair's id is its
  ML-DSA-87 key's. An id names a file; trust comes from the pinned keys.
- **A release key's fingerprint is the whole SHA-512** of the same DER.
- **The updater keys are base64 of their DER in `update-keys.json`**, one line each.
- **Signatures are over the whole message**: ML-DSA pure, with an empty context, and ECDSA P-384
  over the message's SHA-384 (FIPS 186-5), DER-encoded. `openssl pkeyutl -sign -rawin` makes both,
  with `-digest sha384` for ECDSA, and `aws-lc-rs`'s `ML_DSA_87` and `ECDSA_P384_SHA384_ASN1` check
  them. An ML-DSA-87 signature is 4,627 bytes and its public key 2,614 as DER; an ECDSA P-384
  signature is at most 104 bytes and its public key 120.
- **Only the updater has standby pairs.** Installed apps check updates against keys built into
  them, so a rotation must promote a pair they already trust. A user checks the release keys
  against the keys page and DNS at download time, so a release key rotation publishes a new pair
  there instead. A planned one keeps the old pair as `previous` until two desktop finals signed by
  the new pair are published, so publication can still withdraw to a final the old pair signed
  ([step 1](1-checksums.md#rotation)).
- **Fingerprints are published off GitHub too**: on the keys page and in DNS. A GitHub compromise
  reaches the repo and the releases alike, so the repo cannot be a user's only anchor.

## Environments

| Environment | Holds | Runs from |
| --- | --- | --- |
| `release-signing` | The release key, and a copy of the GPG secrets | Tags `cli/v*` and `desktop/v*` |
| `desktop-update-signing` | The updater pairs' secrets | `main` and `staging` |
| `updates` | `UPDATES_AWS_ROLE_ARN` and `UPDATES_BUCKET`, no secrets | `main` |
| `production` | The Apple, SignPath, GPG and package-manager secrets, as today | As today |

- **A reviewer approves every job that enters `release-signing` or `desktop-update-signing`**, with
  self-review prevented, so one stolen account or token cannot sign. The keys live in GitHub, so
  this, not where a fingerprint is published, is what stops a GitHub compromise from signing.
- **No job reads two of them.** The job that signs an update holds no AWS role, and the job that
  uploads holds no key.
- **The AWS role trusts the `updates` environment alone**, by its OIDC subject
  `repo:kubetail-org/kubetail:environment:updates`. The subject names no branch, so the
  environment's `main` rule is what keeps old code off the role.
- **`staging` can reach the updater keys.** `publish-desktop-updates.yml` refuses to start from any
  ref but `main`, but the environment, not the workflow, is the boundary: any workflow on
  `staging` may enter `desktop-update-signing`. This is accepted because only admins can push to
  `staging`. Restricting the environment to `main` closes it.
- **A dry run enters none of them.** Its job names an environment only when it is not a dry run.
- `cli-update-signing` holds keys for CLI updates, which this sequence does not build.

## When a key signs

The two kinds of key say different things, so they sign at different times.

- **An updater pair authorizes an install.** It signs a stable update manifest only at publication,
  in `publish-desktop-updates.yml`, after its check that the release is a published final. No
  prerelease, draft or dry run carries an updater signature: `release-desktop.yml` holds no updater
  key and writes the manifest unsigned, listed in `SHA512SUMS` and attested like every release
  file. Publication signs it only after the release key pair's signatures over `SHA512SUMS` and the
  tag verify, so GitHub's classical attestation is not all that stands behind what an updater pair
  signs. The signed bytes name the `stable` channel.
- **The release key pair says what a release built.** It signs each checksum list, its name and the
  tag in a real release's own job, before the draft release exists, prereleases included. GPG signs
  each list in the same job, as it signs `SHA256SUMS` today.
  Nothing installs from it directly: a user checks a file they chose, and publication checks the
  updater manifest.
- **Dry runs sign with throwaway keys** generated in the job, so the steps run and no production
  key is read.
- **Every signing script refuses a key of another algorithm than its slot's**, ML-DSA-87 or ECDSA
  P-384, by the algorithm and curve of its public half, so a matching key pair of another
  algorithm, parameter set or curve cannot sign.

## Fixture keys and real keys

| Runs with | What |
| --- | --- |
| A throwaway key the test or job generates | Every bats test; every dry run, GPG included |
| The throwaway pairs in `src-tauri/src/updater/testdata/` | The host's tests. They are test fixtures and sign nothing else. |
| The real keys | A real CLI or desktop release, and a desktop publication |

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

- The long-lived minisign keys and `TAURI_SIGNING_PRIVATE_KEY*`.
- The `production` environment in the release jobs' and the updater's signing, and the desktop
  dry run's use of the GPG key.
- `src-tauri/updater-standby.json`, replaced by `update-keys.json`.
- `apps/desktop/scripts/sign-updater.sh`, replaced by two scripts in `scripts/`.
- The tauri-shaped `latest-<id>.json`, replaced by the signed envelope.

Keyless cosign and the GitHub build provenance attestations stay: they record which run built what.

## Not in scope

- **CLI updates.** The CLI only tells the user a newer version exists. The keys in
  `cli-update-signing` wait for a spec of their own.
- **Image signatures**, until step 2b is built.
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
- An updater pair and its standby are never kept together, nor a release key with an updater key.
- A change to the security boundary ships with a test named for the property.

## Open questions

1. **Whether Docker Hub keeps an OCI referrer** attached by `oras attach`. GHCR does. If Docker Hub
   drops it, step 2b attaches the signature on GHCR alone and the docs say so. Settled when 2b is
   built.
