# Step 1: the ML-DSA-87 tooling, and the checksums signed with the release key

Status: Planned

Needs: nothing.

## Goal

After this step, every CLI and desktop release publishes two checksum lists, `SHA256SUMS` and
`SHA512SUMS`, each with two signatures:

- `<list>.sig`, an ML-DSA-87 signature by the release key over the list, its name and the
  release's tag.
- `<list>.asc`, a detached GPG signature by `KUBETAIL_BOT_GPG_SIGNING_KEY` over the list, as
  `SHA256SUMS.asc` is today.

A user checks a download against the release they asked for and the release key, whose
fingerprint is published in places a GitHub compromise alone cannot change. A user or tool that checks GPG today keeps working. The shared tooling and
the CI leg that steps 2a and 2b build on are in place.

The keys, the OpenSSL choice and which runs use fixture keys are in the [README](README.md).

## The signed statement

Every release names its files alike (`kubetail-linux-amd64` in each CLI release), so a signature
over a list alone would let an older release's genuine files pass for a newer one. The release key
signs a statement that names the tag and the list:

```text
kubetail-release-checksums/1
<tag>
<SHA256SUMS or SHA512SUMS>
<the list, byte for byte>
```

`<list>.sig` is the signature over those bytes; the statement itself is not published. **A
verifier never reads the tag or the list's name from a file.** It builds the statement from the tag
it asked for, the list it means to check and the bytes it downloaded, and verifies the signature
over that. Naming the list keeps one list's signature from passing for the other's.

**The GPG signatures bind neither.** A `.asc` from an older release verifies over that release's
list, as `SHA256SUMS.asc` does today. They are kept for the users and tools that check GPG, and
they fall to a quantum attacker; the `.sig` is the check that holds.

## What it builds

**Task 1, by a maintainer: the keys.** Generate the current key and a standby, keep an encrypted
copy of each offline, set the current key's secret and commit both public halves to
`release-keys.json`. Done before this step's workflow change reaches `main`, since a real release
fails without it. The current key's secret is set; the standby and the public halves are still to
do.

```sh
for slot in current standby; do
  openssl genpkey -algorithm ML-DSA-87 -out release-<date>-$slot.pem
  openssl pkey -in release-<date>-$slot.pem -aes-256-cbc -out release-<date>-$slot.offline.pem
  openssl pkey -in release-<date>-$slot.pem -pubout -outform DER | base64 -w0   # into release-keys.json
done
gh secret set RELEASE_MLDSA87_SIGNING_KEY --env release-signing < release-<date>-current.pem
```

Then delete both unencrypted files. The two offline copies are kept apart.

**`release-keys.json`**, at the repo root, holds the release keys' public halves as base64 of their
DER, one line each, as `updater-keys.json` holds the updater's:

```json
{
  "current": "<base64 DER>",
  "standby": "<base64 DER>",
  "previous": "<base64 DER>"
}
```

- `current` signs every release. Its secret is `RELEASE_MLDSA87_SIGNING_KEY`.
- `standby` signs nothing until a rotation promotes it. Its private half is offline only.
- `previous` is present only for a while after a planned rotation ([*Rotation*](#rotation)). Step
  2a's publisher accepts it; nothing signs with it.

Until task 1, `current` and `standby` are placeholders, empty, which `check-release-keys.sh`
refuses.

**`scripts/lib/ml-dsa.sh`**, sourced by every signing script, with `scripts/lib/ml-dsa.bats`:

- `ml_dsa_require_openssl`: fails unless `openssl version` is 3.5 or later.
- `ml_dsa_key_id <public key PEM>` and `ml_dsa_fingerprint <public key PEM>`: the id and the
  fingerprint the README defines.
- `ml_dsa_require_ml_dsa_87 <public key PEM>`: fails unless the key's SubjectPublicKeyInfo names
  ML-DSA-87 (OID `2.16.840.1.101.3.4.3.19`). `pkeyutl` takes its algorithm from the key, so without
  this a matching ML-DSA-65 pair would sign and verify.
- `ml_dsa_release_key <release-keys.json> <slot> <out PEM>`: writes the slot's key as a PEM, and
  fails when the slot is absent or empty.
- `ml_dsa_sign <key file> <file> <public key PEM>`: requires ML-DSA-87 of the
  pinned public key and of the private key's public half, signs `<file>` to `<file>.sig` with
  `openssl pkeyutl -sign -rawin -passin pass:`, then verifies the signature against the public key
  and removes the `.sig` if it fails. The empty `-passin` makes an encrypted key fail rather than
  prompt.
- The bats helper `ml_dsa_skip_unless_supported` skips a test where OpenSSL lacks ML-DSA, and fails
  it when `REQUIRE_ML_DSA=1`.

**`ci-repo.yml`**: *Test · Shell*'s Linux leg runs on `ubuntu-26.04` with `REQUIRE_ML_DSA=1`.

**`scripts/check-release-keys.sh <release-keys.json>`**, with its bats file, checks the public
configuration alone: `current` and `standby` are set, every key present is ML-DSA-87, and no two
slots hold the same key.

**`scripts/sign-release.sh <file>…`**, with `scripts/sign-release.bats`:

- Reads the keys from `KUBETAIL_RELEASE_KEYS`, by default `release-keys.json`, and runs
  `check-release-keys.sh` on it.
- Reads the private key from `RELEASE_MLDSA87_SIGNING_KEY` and writes it to a `mktemp` file it
  removes on exit.
- Fails when the private key's public half is not `current`, compared as DER, so a release cut
  while the secret and the commit disagree ships nothing. A standby or previous key is refused.
- Signs each file with `ml_dsa_sign`.

**Task 2, by a maintainer: the GPG secrets in `release-signing`.** Copy
`KUBETAIL_BOT_GPG_SIGNING_KEY` and `KUBETAIL_BOT_GPG_PASSWORD` into `release-signing`'s secrets, and
`KUBETAIL_BOT_GPG_SIGNING_KEY_FINGERPRINT` into its variables. `production` keeps its own, which
the Launchpad upload and the winget and MacPorts commits read. Done with task 1.

**Task 3, by an admin: a second person for signing and for the trust files.** Done before this
step's workflow change reaches `main`.

- `release-signing` and `desktop-update-signing` require a reviewer for every job that enters them,
  with *Prevent self-review* on, so one stolen account or token cannot sign.
- `.github/CODEOWNERS` names the maintainers for the trust files, and a ruleset on `main` requires
  a code owner's review for them: `release-keys.json`, `apps/desktop/src-tauri/updater-keys.json`,
  `scripts/sign-*.sh`, `scripts/check-*-keys.sh`, `scripts/verify-release-checksums.sh`,
  `scripts/lib/`, `release-cli.yml`, `release-desktop.yml`, `publish-desktop-updates.yml` and
  `CODEOWNERS` itself. Step 2a's publisher trusts what `main` holds, so these are the paths it
  reads.

**`release-cli.yml`'s and `release-desktop.yml`'s `release` jobs**:

- Run on `ubuntu-26.04`, in `release-signing` instead of `production`, and only for a real release.
  GPG was all they read from `production`, and `release-signing` now holds it.
- `release-cli.yml`'s job checks out `refs/tags/cli/v<version>` (`persist-credentials: false`)
  before it downloads the assets, for the script and the public key. `release-desktop.yml`'s
  already checks out its tag.
- Write and sign the checksums with **`scripts/write-release-checksums.sh <tag> <dir>`**, with its
  bats file. It refuses a tag that is not `cli/v<semver>` or `desktop/v<semver>`, then writes
  `SHA256SUMS` and `SHA512SUMS` over the release's files, so neither list names the other or a
  signature. For each list it writes the statement to a `mktemp` file, signs it with
  `sign-release.sh` and saves the signature as `<list>.sig`.
- **Then GPG signs each list** to `<list>.asc`, with the import, sign and cleanup steps each
  workflow has today, run after `write-release-checksums.sh` and before any third-party action.
  `release-cli.yml` adopts `release-desktop.yml`'s `--local-user "<fingerprint>!"`, so both sign
  with exactly that key.
- **A real release signs with the release key and the bot's GPG key; a dry run with throwaway
  keys** the steps generate: two ML-DSA-87 keys, written as `current` and `standby` of a throwaway
  `release-keys.json` passed as `KUBETAIL_RELEASE_KEYS`, with `current`'s private half as the key,
  and a passphrase-less GPG key (`gpg --batch --quick-gen-key`). A dry run has no access to
  `release-signing`, so the desktop dry run no longer reads `production`'s GPG key, as it does
  today.
- `release-desktop.yml`'s *Check the release's files* moves into
  **`scripts/check-desktop-release-files.sh <version> <dir> [<manifest>…]`**, with its bats file. It
  expects `SHA256SUMS` and `SHA512SUMS`, each with its `.sig` and `.asc`. Both *Debug* steps print
  both lists.
- **The desktop workflow's dry run cannot pass in this step**: its `sign-updater` job refuses the
  empty committed minisign key, and step 2a replaces that job. Step 1 tests the desktop's checksum
  and file checks on fixture assets instead, and 2a runs the full dry run.

**`scripts/verify-release-checksums.sh <tag> <dir> <file>`**, with its bats file, runs the
commands below: it builds the statement for `SHA512SUMS`, verifies `SHA512SUMS.sig` against
`current` or, when present, `previous` of `KUBETAIL_RELEASE_KEYS` (by default
`release-keys.json`), then checks `<file>`'s digest. It never accepts `standby`.
Step 2a's publisher calls it; a user with a clone may. It reads `SHA512SUMS` alone: `SHA256SUMS`
and its `.sig` are for tools that take SHA-256 alone.

**The fingerprints.** A user compares the key they downloaded with at least two of these places,
one of them off GitHub:

- **The keys page, `https://www.kubetail.com/security/release-keys`**: every release key the
  project has had, current and standby included, each with its fingerprint, its PEM
  (`kubetail-release-<id>.pub.pem`), its first and last release, and whether it was revoked. A
  maintainer updates it by hand in `kubetail-website`, in a pull request of its own. There is no
  standard place for an ML-DSA release key: keyservers, WKD and `OPENPGPKEY` records hold OpenPGP
  keys only.
- **DNS**: one TXT record per slot at `_release-keys.kubetail.com`, `current <fingerprint>` and
  `standby <fingerprint>`, set at the DNS provider, not from GitHub.
  `dig +short TXT _release-keys.kubetail.com` prints them.
- `README.md`, in a *Verify a download* section with the commands below, and `SECURITY.md`'s
  *Verifying a Release*: `current` and `standby`.
- The release notes: `tools/releasenotes` reads `release-keys.json` **at the tag whose notes it
  renders** (`git show <tag>:release-keys.json`), not from the working tree, so notes rendered
  after a rotation name the key that signed that release: `current` at the tag. Its checksums line
  names both lists and both kinds of signature, the fingerprint, and the keys page.

**Verification**, in `SECURITY.md` and linked from `README.md`. It needs OpenSSL 3.5 or later;
macOS's LibreSSL cannot check ML-DSA (`brew install openssl@3`).

The user names the tag they meant to download, and downloads the key that signed it from the keys
page as `key.pem`. Each command runs only if the one before it succeeded.

```sh
tag=cli/v0.10.0 file=kubetail-linux-amd64
openssl pkey -pubin -in key.pem -outform DER | sha512sum   # compare by eye
{ printf 'kubetail-release-checksums/1\n%s\nSHA512SUMS\n' "$tag"; cat SHA512SUMS; } > statement &&
  openssl pkeyutl -verify -pubin -inkey key.pem -rawin \
    -in statement -sigfile SHA512SUMS.sig &&
  want=$(f=$file awk '
      substr($0, 1, 128) !~ /[^0-9a-f]/ && substr($0, 129, 2) == "  " &&
      substr($0, 131) == ENVIRON["f"] { n++; h = substr($0, 1, 128) }
      END { if (n == 1) print h }' SHA512SUMS) &&
  [ -n "$want" ] &&
  [ "$(sha512sum < "$file" | cut -c1-128)" = "$want" ] &&
  echo "$file: OK"
```

- **The file's line is matched literally**, by the whole name after the digest and its two spaces,
  so no name is read as a pattern. Exactly one line must match: none, or two, fail.
- **The digest is computed over the file the user names** and compared with that line's, so a file
  of another name never stands in.
- Another release's `SHA512SUMS` and signature fail the `pkeyutl` check, since they were signed for
  another tag.

**`SHA256SUMS` checks the same way**: `SHA256SUMS` in the statement and in place of `SHA512SUMS`,
`SHA256SUMS.sig`, `sha256sum`, and 64 hex digits in place of 128.

**GPG checks as today**, against the bot's published key: `gpg --verify SHA256SUMS.asc SHA256SUMS`,
or the same for `SHA512SUMS`. It shows the list is the bot's, not which release it belongs to.

## Rotation

A rotation promotes the standby, whose fingerprint has been on the keys page, in DNS and in the
repo since it was made. A user trusts the new key by having checked the standby, not by an
announcement made in a hurry.

1. **Generate a new standby**, keep its encrypted copy offline, and open one pull request, reviewed
   as a security change, that changes `release-keys.json`:
   - `standby` becomes `current`, and the new key `standby`.
   - **In a planned rotation**, the old `current` becomes `previous`, so step 2a's publisher still
     accepts the finals it signed. `previous` is removed once **two desktop finals** signed by the
     new key are published: until then, a withdrawal of the first may need to republish a final
     the old key signed. CLI releases do not count.
   - **After a leak**, the old `current` is dropped, not kept: finals it signed can no longer be
     published as updates, and a new release replaces them.
2. **Set `RELEASE_MLDSA87_SIGNING_KEY`** from the promoted key's offline copy just before merging. A
   release cut while they disagree fails in `sign-release.sh`.
3. **Sign the rotation statement** with the new `current` and, in a planned rotation, the old one,
   from their offline copies with `ml_dsa_sign`, and with the bot's GPG key:

   ```text
   kubetail-release-key-rotation/1
   <date, YYYY-MM-DD>
   previous <fingerprint>
   current <fingerprint>
   standby <fingerprint>
   ```

   The new `current`'s signature shows the holder of the published standby made the change; the
   old key's shows a planned rotation. After a leak the old key signs nothing, since its thief
   could too, and `previous` names the revoked key. The statement and its signatures go in the
   dated note under `docs/security/` and on the keys page.
4. **Update the keys page and the DNS records**: the old key marked retired or revoked, with its
   last release, the new standby added.
5. After a leak, say in the next release's notes which releases the old key signed, and check
   their files against their build provenance attestations.

## What it leaves alone

- `SHA256SUMS`, which `scripts/install.sh` and the publish workflows keep reading.
- `SHA256SUMS.asc`, and the bot's GPG key in `production`.
- The publish workflows' GPG steps.
- Build provenance attestations.

## Acceptance cases

Bats tests, run on the Linux leg of *Test · Shell* with `REQUIRE_ML_DSA=1`:

- `ml_dsa_key_id_is_the_sha512_prefix_of_the_der`, against a value computed by hand for a fixture
  key.
- `ml_dsa_require_openssl_refuses_openssl_without_ml_dsa`, with a stub `openssl` on `PATH` that
  prints `OpenSSL 3.0.13`.
- `sign_release_signs_what_the_public_key_verifies`.
- `verify_release_checksums_refuses_another_release_of_the_same_file`: two releases signed with
  the same key, each with a `kubetail-linux-amd64` of different bytes. The older release's
  `SHA512SUMS`, signature and binary fail when checked as the newer tag, and pass as their own.
- `write_release_checksums_refuses_a_tag_that_is_not_a_release_tag`, and one with a newline.
- `verify_release_checksums_matches_the_file_name_literally`: with
  `kubetail-desktop-1.2.3-updater-manifest.json` missing and
  `kubetail-desktop-1x2x3-updater-manifestXjson` listed and present, it fails. A `SHA512SUMS`
  listing the requested name twice fails, and so does a requested file whose bytes differ from its
  line.
- `sign_release_refuses_a_key_that_is_not_the_committed_one`: no `.sig` is written.
- `sign_release_refuses_the_standby_and_previous_keys`: with the private half of `standby`, and
  then of `previous`, no `.sig` is written.
- `check_release_keys_refuses_placeholders`, a missing standby, a key that is not ML-DSA-87 and a
  key in two slots; it accepts a file with and without `previous`.
- `verify_release_checksums_accepts_previous_and_refuses_standby`: checksums signed by `previous`
  pass, and checksums signed by `standby` fail.
- `ml_dsa_sign_refuses_a_matching_pair_that_is_not_ml_dsa_87`: an ML-DSA-65 key with its own public
  half as the pinned key is refused, and no `.sig` is written.
- A missing key and an encrypted key each fail the script without prompting, and no `.sig` is
  written.
- `write_release_checksums_signs_each_list`, over fixture assets named as a desktop release names
  them: `verify-release-checksums.sh` accepts each file for that tag, and `SHA256SUMS.sig` verifies
  over the `SHA256SUMS` statement. Neither list names the other or a signature.
- `release_checksums_signature_names_its_list`: `SHA256SUMS.sig` fails over the `SHA512SUMS`
  statement of the same tag, and `SHA512SUMS.sig` over the `SHA256SUMS` one.
- `check_desktop_release_files_accepts_a_full_release` and refuses one with a file missing, such as
  `SHA512SUMS.asc`, or an extra file.

Elsewhere:

- `render_test.go`: the notes carry the fingerprint of `current` in `release-keys.json` at the
  rendered tag, with a different `current` at `HEAD`.
- A dry run of `release-cli.yml` passes without access to `release-signing`, and its *Debug* step
  lists both `.asc` files, made by the throwaway GPG key.
- The first real release after this step verifies with `gpg --verify` for both lists, against the
  bot's published key.

## Checks

```sh
make lint-repo-sh test-repo
make lint-repo-yaml
make lint-tools vet-tools test-tools
make lint-repo-md
```

## When it lands

- New ADR `docs/adr/<date>-sign-releases-with-ml-dsa-87.md`: ML-DSA-87 for the checksums, enforced
  by the key's algorithm; the statement binding the tag; the release key apart from the updater
  keys; a published standby promoted on rotation, and fingerprints published off GitHub, since a
  GitHub compromise reaches the repo, the releases and the website's repo alike; a reviewer for
  every signing job and a code owner's review for the trust files; both lists kept, each signed with ML-DSA-87 and GPG, and the GPG signatures kept for
  their users while the ML-DSA-87 ones are what holds; the release key and a copy of the GPG key
  signing in a real release's own job, before its draft exists, in an environment of its own; and
  `ubuntu-26.04` for every job that signs. It records why not SLH-DSA, LMS or XMSS, and why GPG
  cannot replace them.
- `.github/CLAUDE.md`: jobs that sign or test ML-DSA run on `ubuntu-26.04`.
- The root `CLAUDE.md`: the `main` ruleset also requires a code owner's review for the trust
  files.
- `apps/desktop/src-tauri/CLAUDE.md`: the release ships both lists, each with its ML-DSA-87 and
  GPG signatures.
- `apps/desktop/docs/updater-key.md`: a lost key's notes point to `SHA512SUMS.sig`.
- `apps/desktop/docs/TODO.md`: the verify-a-download entry names the release key beside GPG.
- `apps/desktop/docs/security-model/supply-chain.md`: a row that only the `release` jobs read the
  release key and the release-time copy of the GPG key, from `release-signing`, and that dry runs
  read neither.
