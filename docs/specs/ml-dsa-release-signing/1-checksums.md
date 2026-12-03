# Step 1: the ML-DSA-87 tooling, and the checksums signed with the release key

Status: Planned

Needs: nothing.

## Goal

After this step, every CLI and desktop release publishes `SHA512SUMS` and `SHA512SUMS.sig`, an
ML-DSA-87 signature by the release key, and no GPG signature. A user checks a download against the
committed public key and its published fingerprint. The shared tooling and the CI leg that steps 2a
and 2b build on are in place.

The keys, the OpenSSL choice and which runs use fixture keys are in the [README](README.md).

## What it builds

**Task 1, by a maintainer: the key.** Generate it, keep an encrypted copy offline, set the two
secrets and commit the public half. Done before this step's workflow change reaches `main`, since
a real release fails without it.

```sh
openssl genpkey -algorithm ML-DSA-87 -aes-256-cbc -out kubetail-release-<date>.pem
openssl pkey -in kubetail-release-<date>.pem -pubout -out kubetail-release.pub.pem
gh secret set KUBETAIL_RELEASE_SIGNING_KEY --env production < kubetail-release-<date>.pem
gh secret set KUBETAIL_RELEASE_SIGNING_KEY_PASSWORD --env production
```

**`scripts/lib/ml-dsa.sh`**, sourced by every signing script, with `scripts/lib/ml-dsa.bats`:

- `ml_dsa_require_openssl`: fails unless `openssl version` is 3.5 or later.
- `ml_dsa_key_id <public key PEM>` and `ml_dsa_fingerprint <public key PEM>`: the id and the
  fingerprint the README defines.
- `ml_dsa_require_ml_dsa_87 <public key PEM>`: fails unless the key's SubjectPublicKeyInfo names
  ML-DSA-87 (OID `2.16.840.1.101.3.4.3.19`). `pkeyutl` takes its algorithm from the key, so without
  this a matching ML-DSA-65 pair would sign and verify.
- `ml_dsa_sign <key file> <password variable> <file> <public key PEM>`: requires ML-DSA-87 of the
  pinned public key and of the private key's public half, signs `<file>` to `<file>.sig` with
  `openssl pkeyutl -sign -rawin`, then verifies the signature against the public key and removes
  the `.sig` if it fails.
- The bats helper `ml_dsa_skip_unless_supported` skips a test where OpenSSL lacks ML-DSA, and fails
  it when `REQUIRE_ML_DSA=1`.

**`ci-repo.yml`**: *Test · Shell*'s Linux leg runs on `ubuntu-26.04` with `REQUIRE_ML_DSA=1`.

**`scripts/sign-release.sh <file>…`**, with `scripts/sign-release.bats`:

- Reads the key from `KUBETAIL_RELEASE_SIGNING_KEY` and its password from
  `KUBETAIL_RELEASE_SIGNING_KEY_PASSWORD`, and writes the key to a `mktemp` file it removes on exit.
- Checks against `KUBETAIL_RELEASE_PUBKEY`, by default `kubetail-release.pub.pem`. It fails when
  the key's public half is not that key, compared as DER, so a release cut while the secret and
  the commit disagree ships nothing.
- Signs each file with `ml_dsa_sign`.

**`release-cli.yml`'s and `release-desktop.yml`'s `release` jobs**:

- Run on `ubuntu-26.04`.
- `release-cli.yml`'s job checks out `refs/tags/cli/v<version>` (`persist-credentials: false`)
  before it downloads the assets, for the script and the public key. `release-desktop.yml`'s
  already checks out its tag.
- Write and sign the checksums with **`scripts/write-release-checksums.sh <dir>`**, with its bats
  file:

  ```sh
  sha256sum -- * > SHA256SUMS
  sha512sum -- * > SHA512SUMS
  scripts/sign-release.sh SHA512SUMS
  ```

  `SHA512SUMS` lists `SHA256SUMS`, so the signature covers both.
- **A real release signs with the release key; a dry run with a throwaway key** the step generates,
  passed as the key and as `KUBETAIL_RELEASE_PUBKEY`. A dry run has no access to `KUBETAIL_RELEASE_SIGNING_KEY*`.
- The GPG import, sign and cleanup steps go, and with them the jobs' use of
  `KUBETAIL_BOT_GPG_SIGNING_KEY`, its password and its fingerprint variable.
- `release-desktop.yml`'s *Check the release's files* moves into
  **`scripts/check-desktop-release-files.sh <version> <dir> [<manifest>…]`**, with its bats file. It
  expects `SHA256SUMS`, `SHA512SUMS` and `SHA512SUMS.sig`, and no `SHA256SUMS.asc`. Both *Debug*
  steps print `SHA512SUMS`.
- **The desktop workflow's dry run cannot pass in this step**: its `sign-updater` job refuses the
  empty committed updater keys, and step 2a replaces that job. Step 1 tests the desktop's checksum
  and file checks on fixture assets instead, and 2a runs the full dry run.

**The fingerprint**, printed in:

- `README.md`, in a *Verify a download* section, with the commands below.
- The release notes: `tools/releasenotes/render.go` reads `kubetail-release.pub.pem`, hashes the
  DER from its PEM block and writes the fingerprint in place of today's `SHA256SUMS.asc` line.
- `SECURITY.md`'s *Verifying a Release*.

**Verification**, in `SECURITY.md` and linked from `README.md`. It needs OpenSSL 3.5 or later;
macOS's LibreSSL cannot check ML-DSA (`brew install openssl@3`).

Each command runs only if the one before it succeeded, and the last checks the one file the user
downloaded: it fails when `SHA512SUMS` has no line for it, where `--ignore-missing` would pass.

```sh
file=kubetail-linux-amd64
openssl pkey -pubin -in kubetail-release.pub.pem -outform DER | sha512sum   # compare by eye
openssl pkeyutl -verify -pubin -inkey kubetail-release.pub.pem -rawin \
    -in SHA512SUMS -sigfile SHA512SUMS.sig &&
  grep -E "^[0-9a-f]{128}  $file\$" SHA512SUMS | sha512sum -c -
```

The last line prints `kubetail-linux-amd64: OK`, and exits non-zero on a missing line or a
mismatch.

## Rotation

The release key has no standby. To rotate it, planned or after a leak:

1. Generate a new key and commit its public half in one pull request, reviewed as a security
   change.
2. Move the secrets just before merging. A release cut while they disagree fails in
   `sign-release.sh`.
3. After a leak, say in the next release's notes which releases the old key signed, and check
   their files against their build provenance attestations.
4. Record the rotation in a dated note under `docs/security/`.

## What it leaves alone

- `SHA256SUMS`, which `scripts/install.sh` and the publish workflows keep reading.
- The publish workflows' GPG steps.
- Build provenance attestations.

## Acceptance cases

Bats tests, run on the Linux leg of *Test · Shell* with `REQUIRE_ML_DSA=1`:

- `ml_dsa_key_id_is_the_sha512_prefix_of_the_der`, against a value computed by hand for a fixture
  key.
- `ml_dsa_require_openssl_refuses_openssl_without_ml_dsa`, with a stub `openssl` on `PATH` that
  prints `OpenSSL 3.0.13`.
- `sign_release_signs_what_the_public_key_verifies`.
- `sign_release_refuses_a_key_that_is_not_the_committed_one`: no `.sig` is written.
- `ml_dsa_sign_refuses_a_matching_pair_that_is_not_ml_dsa_87`: an ML-DSA-65 key with its own public
  half as the pinned key is refused, and no `.sig` is written.
- A wrong password and a missing key each fail the script, and no `.sig` is written.
- `write_release_checksums_signs_sha512sums_listing_sha256sums`, over fixture assets named as a
  desktop release names them.
- `check_desktop_release_files_accepts_a_full_release` and refuses one with a file missing, an extra
  file, or `SHA256SUMS.asc`.

Elsewhere:

- `render_test.go`: the notes carry the fingerprint of a test key file.
- A dry run of `release-cli.yml` passes without access to `KUBETAIL_RELEASE_SIGNING_KEY*`.

## Checks

```sh
make lint-repo-sh test-repo
make lint-repo-yaml
make lint-tools vet-tools test-tools
make lint-repo-md
```

## When it lands

- New ADR `docs/adr/<date>-sign-releases-with-ml-dsa-87.md`: ML-DSA-87 for the checksums, enforced
  by the key's algorithm; the release key apart from the updater keys; `SHA256SUMS` kept inside
  `SHA512SUMS`; the release key signing in a real release's own job, before its draft exists; and
  `ubuntu-26.04` for every job that signs. It records why not SLH-DSA, LMS or XMSS, and why GPG
  cannot.
- `.github/CLAUDE.md`: jobs that sign or test ML-DSA run on `ubuntu-26.04`.
- `apps/desktop/src-tauri/CLAUDE.md`: the release ships `SHA512SUMS` and its ML-DSA-87 signature.
- `apps/desktop/docs/updater-key.md`: a lost key's notes point to `SHA512SUMS.sig`.
- `apps/desktop/docs/TODO.md`: the verify-a-download entry names the release key, not GPG.
- `apps/desktop/docs/security-model/supply-chain.md`: a row that only the `release` jobs read the
  release key, and that dry runs read none.
