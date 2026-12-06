# Step 1: the ML-DSA-87 tooling, and the checksums signed with the release key pair

Status: Built in #2072; tasks 1 to 3 wait on a maintainer.

Needs: nothing.

## Goal

After this step, every CLI and desktop release publishes two checksum lists, `SHA256SUMS` and
`SHA512SUMS`, each with three signatures:

- `<list>.sig` and `<list>.p384.sig`, by the release key pair over the list, its name and the
  release's tag: an ML-DSA-87 signature, CNSA 2.0's, and an ECDSA P-384 signature over SHA-384,
  CNSA 1.0's. A verifier that holds to either suite has a signature it can check.
- `<list>.asc`, a detached GPG signature by `KUBETAIL_BOT_GPG_SIGNING_KEY` over the list, as
  `SHA256SUMS.asc` is today.

A user checks a download against the release they asked for and the release key pair, whose
fingerprints are published in places a GitHub compromise alone cannot change. A user or tool that checks GPG today keeps working. The shared tooling and
the CI leg that steps 2a and 2b build on are in place.

The keys, the OpenSSL choice and which runs use fixture keys are in the [README](README.md).

## The signed statement

Every release names its files alike (`kubetail-linux-amd64` in each CLI release), so a signature
over a list alone would let an older release's genuine files pass for a newer one. Each release key
signs a statement that names the tag and the list:

```text
kubetail-release-checksums/1
<tag>
<SHA256SUMS or SHA512SUMS>
<the list, byte for byte>
```

`<list>.sig` and `<list>.p384.sig` are the signatures over those bytes; the statement itself is not
published. **A
verifier never reads the tag or the list's name from a file.** It builds the statement from the tag
it asked for, the list it means to check and the bytes it downloaded, and verifies the signature
over that. Naming the list keeps one list's signature from passing for the other's.

**The GPG signatures bind neither.** A `.asc` from an older release verifies over that release's
list, as `SHA256SUMS.asc` does today. They are kept for the users and tools that check GPG, and
they fall to a quantum attacker; the `.sig` is the check that holds.

## What it builds

**Task 1, by a maintainer: the keys.** Generate the current pair, keep an encrypted copy of each key
offline, set both secrets and commit both public halves to `release-keys.json`. Done before this
step's workflow change reaches `main`, since a real release fails without it. Both secrets are set;
the public halves are still to do.

The pull request that commits them prints both fingerprints in `SECURITY.md`. The keys page and
the DNS records go up with it.

**The desktop SBOM is generated in a job of its own** (#2075), as the CLI's is, so no third-party
action runs in the job that signs before the keys reach the signing script.

```sh
openssl genpkey -algorithm ML-DSA-87 -out release-<date>-ml-dsa-87.pem
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve \
  -out release-<date>-ecdsa-p384.pem
for key in ml-dsa-87 ecdsa-p384; do
  openssl pkey -in release-<date>-$key.pem -aes-256-cbc -out release-<date>-$key.offline.pem
  openssl pkey -in release-<date>-$key.pem -pubout -outform DER | base64 -w0   # into release-keys.json
done
gh secret set RELEASE_MLDSA87_SIGNING_KEY --env release-signing < release-<date>-ml-dsa-87.pem
gh secret set RELEASE_ECDSA_P384_SIGNING_KEY --env release-signing < release-<date>-ecdsa-p384.pem
```

Then delete both unencrypted files.

**`release-keys.json`**, at the repo root, pins the keys that sign a release's checksums. Each slot
holds the pair, one key per algorithm, as base64 of its DER, as `update-keys.json` holds the
updater's:

```json
{
  "current": { "ml_dsa_87": "<base64 DER>", "ecdsa_p384": "<base64 DER>" },
  "previous": { "ml_dsa_87": "<base64 DER>", "ecdsa_p384": "<base64 DER>" },
  "gpg": "<the bot's GPG primary key fingerprint>"
}
```

- `current` signs every release. Its secrets are `RELEASE_MLDSA87_SIGNING_KEY` and
  `RELEASE_ECDSA_P384_SIGNING_KEY`.
- `previous` is present only for a while after a planned rotation ([*Rotation*](#rotation)). Step
  2a's publisher accepts it; nothing signs with it.
- There is no standby. A user checks the release keys against the keys page and DNS at download
  time, so a new pair published there is trusted as a standby would be. The updater's pairs need
  one because installed apps check against keys built into them.
- `gpg` has no slots: an OpenPGP key rotates its signing subkeys under its primary, which
  stays offline. A new primary is a reviewed change to `gpg`.

Until tasks 1 and 2, every value is a placeholder, empty, which `check-release-keys.sh` and
`sign-release-gpg.sh` refuse.

**`scripts/lib/ml-dsa.sh`**, sourced by every signing script, with `scripts/lib/ml-dsa.bats`:

- `ml_dsa_require_openssl`: fails unless `openssl version` is 3.5 or later.
- `ml_dsa_key_id <public key PEM>` and `ml_dsa_fingerprint <public key PEM>`: the id and the
  fingerprint the README defines.
- `ml_dsa_require_ml_dsa_87 <public key PEM>`: fails unless the key's SubjectPublicKeyInfo names
  ML-DSA-87 (OID `2.16.840.1.101.3.4.3.19`). `pkeyutl` takes its algorithm from the key, so without
  this a matching ML-DSA-65 pair would sign and verify.
- `ml_dsa_verify <public key PEM> <file> <signature>`: fails unless the signature is the key's
  over `<file>`.
- `ml_dsa_sign <key file> <file> <public key PEM>`: requires ML-DSA-87 of the
  pinned public key and of the private key's public half, signs `<file>` to `<file>.sig` with
  `openssl pkeyutl -sign -rawin -passin pass:`, then verifies the signature against the public key
  and removes the `.sig` if it fails. The empty `-passin` makes an encrypted key fail rather than
  prompt.
- The bats helper `ml_dsa_skip_unless_supported`, in `scripts/lib/ml-dsa-testing.bash` with the
  helpers that make throwaway keys, skips a test where OpenSSL lacks ML-DSA, and fails it when
  `REQUIRE_ML_DSA=1`.

**`scripts/lib/ecdsa.sh`**, with `scripts/lib/ecdsa.bats`, the same shape for ECDSA P-384:
`ecdsa_require_p384`, which fails unless the key's SubjectPublicKeyInfo is an EC key on P-384
(OID `1.3.132.0.34`), so a key on another curve cannot sign; `ecdsa_verify`; and `ecdsa_sign`, which
signs `<file>` to `<file>.p384.sig` with `openssl pkeyutl -sign -rawin -digest sha384`. Step 2a's
updater pairs use it too.

**`scripts/lib/release-keys.sh`**, with its bats file: `release_key <release-keys.json> <slot>
<algorithm> <out PEM>` writes a slot's key of the algorithm as a PEM, and fails when it is absent
or empty, is not of the algorithm, or is not exactly one key's DER.

**`scripts/lib/release-checksums.sh`**, with its bats file, holds the statement and the tag check
that `write-release-checksums.sh` and `verify-release-checksums.sh` share.

**`ci-repo.yml`**: *Test · Shell*'s Linux leg runs on `ubuntu-26.04` with `REQUIRE_ML_DSA=1`, from a `repo` set of its own in `runners.json`.

**`scripts/check-release-keys.sh <release-keys.json>`**, with its bats file, checks the public
configuration alone: `current` holds a pair, `previous` may, each key is of its field's algorithm,
and no key is in both slots.

**`scripts/sign-release.sh <file>…`**, with `scripts/sign-release.bats`:

- Reads the keys from `KUBETAIL_RELEASE_KEYS`, by default `release-keys.json`, and runs
  `check-release-keys.sh` on it.
- Reads the private keys from `RELEASE_MLDSA87_SIGNING_KEY` and `RELEASE_ECDSA_P384_SIGNING_KEY`
  and writes them to `mktemp` files it removes on exit.
- Fails when either private key's public half is not its algorithm's `current` key, compared as
  DER, so a release cut while a secret and the commit disagree ships nothing. A previous key is
  refused.
- Signs each file with `ml_dsa_sign` and `ecdsa_sign`.

**Task 2, by a maintainer: the GPG secrets in `release-signing`.** Copy
`KUBETAIL_BOT_GPG_SIGNING_KEY` and `KUBETAIL_BOT_GPG_PASSWORD` into `release-signing`'s secrets, and
`KUBETAIL_BOT_GPG_SIGNING_KEY_FINGERPRINT`, the signing subkey's, into its variables. Commit the
bot's primary key fingerprint as `gpg` in `release-keys.json`. `production` keeps its own, which
the Launchpad upload and the winget and MacPorts commits read. Done with task 1.

**Task 3, by an admin: a second person for signing and for the trust files.** Done before this
step's workflow change reaches `main`.

- `release-signing` and `desktop-update-signing` require a reviewer for every job that enters them,
  with *Prevent self-review* on, so one stolen account or token cannot sign.
- `.github/CODEOWNERS` names the maintainers for the trust files, and a ruleset on `main` requires
  a code owner's review for them: `release-keys.json`, `apps/desktop/src-tauri/update-keys.json`,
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
  `sign-release.sh` and saves the signatures as `<list>.sig` and `<list>.p384.sig`.
- **Then GPG signs each list** to `<list>.asc` with **`scripts/sign-release-gpg.sh <file>…`**,
  with its bats file, in place of each workflow's import, sign and cleanup steps and the CLI's
  `crazy-max/ghaction-import-gpg`. It imports the key into a GNUPGHOME of its own and refuses a
  `GPG_FINGERPRINT` that is not a signing key of the primary `gpg` names, so a swapped secret
  signs nothing. It signs with `--local-user "<fingerprint>!"`, so both workflows sign with
  exactly that key, and removes the home and its agent when it ends, before any third-party action
  runs.
- **A real release signs with the release key and the bot's GPG key; a dry run with throwaway
  keys**: `write-release-checksums.sh --throwaway-keys` makes a pair, as `current` of a throwaway
  `release-keys.json`, and signs with it;
  `sign-release-gpg.sh --throwaway-key` makes a passphrase-less GPG key. A dry run has no access to
  `release-signing`, so the desktop dry run no longer reads `production`'s GPG key, as it does
  today.
- `release-desktop.yml`'s *Check the release's files* moves into
  **`scripts/check-desktop-release-files.sh <version> <dir> [<manifest>…]`**, with its bats file. It
  expects `SHA256SUMS` and `SHA512SUMS`, each with its `.sig`, `.p384.sig` and `.asc`. Both *Debug* steps print
  both lists.
- **The desktop workflow's dry run cannot pass in this step**: its `sign-updater` job refuses the
  empty committed minisign key, and step 2a replaces that job. Step 1 tests the desktop's checksum
  and file checks on fixture assets instead, and 2a runs the full dry run.

**`scripts/verify-release-checksums.sh <tag> <dir> <file>`**, with its bats file, runs the
commands below: it builds the statement for `SHA512SUMS`, verifies `SHA512SUMS.sig` and
`SHA512SUMS.p384.sig` against the pair of one slot, `current` or, when present, `previous`, of
`KUBETAIL_RELEASE_KEYS` (by default `release-keys.json`), then checks `<file>`'s digest. Two
signatures from different slots fail.
Step 2a's publisher calls it; a user with a clone may. It reads `SHA512SUMS` alone: `SHA256SUMS`
and its `.sig` are for tools that take SHA-256 alone.

**The fingerprints.** A user compares each key they downloaded with at least two of these places,
one of them off GitHub:

- **The keys page, `https://www.kubetail.com/security/release-keys`**: every release key pair the
  project has had, each key with its fingerprint and its PEM (`kubetail-release-<id>.pub.pem` and
  `kubetail-release-<id>.p384.pub.pem`, the id the ML-DSA-87 key's), the pair's first and last release, and whether it was revoked, and
  the bot's GPG public key as `kubetail-bot.asc`, which `SECURITY.md`'s GPG check reads. A
  maintainer updates it by hand in `kubetail-website`, in a pull request of its own. There is no
  standard place for an ML-DSA release key: keyservers, WKD and `OPENPGPKEY` records hold OpenPGP
  keys only.
- **DNS**: one TXT record per key of the current pair at `_release-keys.kubetail.com`,
  `ml_dsa_87 <fingerprint>` and `ecdsa_p384 <fingerprint>`, set at the DNS provider, not from
  GitHub.
  `dig +short TXT _release-keys.kubetail.com` prints them.
- `SECURITY.md`'s *Checking a download against its checksums*, with the commands below, linked
  from `README.md`'s installation section: the current pair's, added with task 1.
- The release notes: `tools/releasenotes` reads `release-keys.json` **at the tag whose notes it
  renders** (`git show <tag>:release-keys.json`), not from the working tree, so notes rendered
  after a rotation name the keys that signed that release: `current` at the tag. Its checksums line
  names both lists and every kind of signature, the fingerprints, and the keys page.

**Verification**, in `SECURITY.md` and linked from `README.md`. It needs OpenSSL 3.5 or later;
macOS's LibreSSL cannot check ML-DSA (`brew install openssl@3`).

The user names the tag they meant to download, and downloads the keys that signed it from the keys
page as `key.pem` (ML-DSA-87) and `key.p384.pem`. Each command runs only if the one before it
succeeded. A verifier that holds to one suite checks that suite's signature alone.

```sh
tag=cli/v0.10.0 file=kubetail-linux-amd64
openssl pkey -pubin -in key.pem -outform DER | sha512sum        # compare by eye
openssl pkey -pubin -in key.p384.pem -outform DER | sha512sum   # compare by eye
{ printf 'kubetail-release-checksums/1\n%s\nSHA512SUMS\n' "$tag"; cat SHA512SUMS; } > statement &&
  openssl pkeyutl -verify -pubin -inkey key.pem -rawin \
    -in statement -sigfile SHA512SUMS.sig &&
  openssl pkeyutl -verify -pubin -inkey key.p384.pem -rawin -digest sha384 \
    -in statement -sigfile SHA512SUMS.p384.sig &&
  want=$(tail -n +4 statement | f=$file awk '
      substr($0, 1, 128) !~ /[^0-9a-f]/ && substr($0, 129, 2) == "  " &&
      substr($0, 131) == ENVIRON["f"] { n++; h = substr($0, 1, 128) }
      END { if (n == 1) print h }') &&
  [ -n "$want" ] &&
  [ "$(sha512sum < "$file" | cut -c1-128)" = "$want" ] &&
  echo "$file: OK"
```

- **The file's line is matched literally**, by the whole name after the digest and its two spaces,
  so no name is read as a pattern. Exactly one line must match: none, or two, fail.
- **The digest is computed over the file the user names** and compared with that line's, so a file
  of another name never stands in.
- The digest is read from the statement that verified, not from `SHA512SUMS` again, which could
  change between the two reads.
- Another release's `SHA512SUMS` and signatures fail the `pkeyutl` checks, since they were signed
  for another tag.

**`SHA256SUMS` checks the same way**: `SHA256SUMS` in the statement and in place of `SHA512SUMS`,
`SHA256SUMS.sig` and `SHA256SUMS.p384.sig`, `sha256sum`, and 64 hex digits in place of 128.

**GPG checks against the bot's key alone**: `SECURITY.md` imports the key from the keys page into a
keyring of its own, checks its fingerprint, and verifies with `gpgv --keyring`, so no other key the
user holds can pass. It shows the list is the bot's, not which release it belongs to.

## Rotation

A rotation replaces the current pair with a new one. A user trusts the new pair as they trust any
release key: by its fingerprints on the keys page and in DNS, which a GitHub compromise alone cannot
change.

1. **Generate a new pair**, keep its encrypted copies offline, and open one pull request, reviewed
   as a security change, that changes `release-keys.json`:
   - The new pair becomes `current`.
   - **In a planned rotation**, the old `current` becomes `previous`, so step 2a's publisher still
     accepts the finals it signed. `previous` is removed once **two desktop finals** signed by the
     new pair are published: until then, a withdrawal of the first may need to republish a final
     the old pair signed. CLI releases do not count.
   - **After a leak**, the old `current` is dropped, not kept: finals it signed can no longer be
     published as updates, and a new release replaces them.
2. **Publish the new fingerprints on the keys page and in DNS**, before the pull request merges, so
   the first release the new pair signs can be checked.
3. **Set `RELEASE_MLDSA87_SIGNING_KEY` and `RELEASE_ECDSA_P384_SIGNING_KEY`** from the new pair just
   before merging. A release cut while they disagree fails in `sign-release.sh`.
4. **Sign the rotation statement** with the new pair and, in a planned rotation, the old one, from
   their offline copies with `ml_dsa_sign` and `ecdsa_sign`, and with the bot's GPG key:

   ```text
   kubetail-release-key-rotation/1
   <date, YYYY-MM-DD>
   previous <ML-DSA-87 fingerprint> <ECDSA P-384 fingerprint>
   current <ML-DSA-87 fingerprint> <ECDSA P-384 fingerprint>
   ```

   The old pair's signatures show a planned rotation. After a leak the old pair signs nothing, since
   its thief could too, and `previous` names the revoked pair. The statement and its signatures go
   in the dated note under `docs/security/` and on the keys page.
5. **Mark the old pair on the keys page** retired or revoked, with its last release.
6. After a leak, say in the next release's notes which releases the old pair signed, and check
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
- `sign_release_signs_what_the_public_keys_verify`: both signatures, each with its key.
- `verify_release_checksums_refuses_another_release_of_the_same_file`: two releases signed with
  the same key, each with a `kubetail-linux-amd64` of different bytes. The older release's
  `SHA512SUMS`, signature and binary fail when checked as the newer tag, and pass as their own.
- `write_release_checksums_refuses_a_tag_that_is_not_a_release_tag`, and one with a newline.
- `verify_release_checksums_matches_the_file_name_literally`: with
  `kubetail-desktop-1.2.3-updater-manifest.json` missing and
  `kubetail-desktop-1x2x3-updater-manifestXjson` listed and present, it fails. A `SHA512SUMS`
  listing the requested name twice fails, and so does a requested file whose bytes differ from its
  line.
- `sign_release_refuses_a_key_that_is_not_the_committed_one`, for each algorithm: no signature of
  it is written.
- `sign_release_refuses_the_previous_keys`, each in turn.
- `check_release_keys_refuses_placeholders`, `check_release_keys_refuses_half_a_pair`,
  `check_release_keys_refuses_a_key_in_the_wrong_slot` (ML-DSA-65 or P-384 as `ml_dsa_87`, P-256 or
  ML-DSA-87 as `ecdsa_p384`), a key in both slots and a `standby` slot; it accepts a file with and
  without `previous`.
- `verify_release_checksums_accepts_previous_and_refuses_an_unpinned_pair`,
  `verify_release_checksums_refuses_signatures_from_two_slots` (one signature by `current`, the
  other by `previous`) and `verify_release_checksums_refuses_a_missing_signature`.
- `ecdsa_require_p384` refuses a P-256, a P-521 and an Ed25519 key.
- `ml_dsa_sign_refuses_a_matching_pair_that_is_not_ml_dsa_87`: an ML-DSA-65 key with its own public
  half as the pinned key is refused, and no `.sig` is written.
- A missing key and an encrypted key each fail the script without prompting, and no `.sig` is
  written.
- `write_release_checksums_signs_each_list`, over fixture assets named as a desktop release names
  them: `verify-release-checksums.sh` accepts each file for that tag, and both of `SHA256SUMS`'s
  signatures verify over its statement. Neither list names the other or a signature.
- `release_checksums_signature_names_its_list`: each signature of `SHA256SUMS` fails over the
  statement naming `SHA512SUMS` with the same tag and bytes, and the reverse.
- `check_desktop_release_files_accepts_a_full_release` and refuses one with a file missing, such as
  `SHA512SUMS.asc`, or an extra file.

Elsewhere:

- `releasekeys_test.go` and `collect_test.go`: the notes carry the fingerprints of `current`'s pair
  and the `gpg` fingerprint in `release-keys.json` at the rendered tag, with others at `HEAD`;
  `render_test.go` prints them. A tag with no `release-keys.json`, or a placeholder, keeps today's `SHA256SUMS.asc`
  line.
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

- New ADR `docs/adr/<date>-sign-releases-with-ml-dsa-87.md`: an ML-DSA-87 and ECDSA P-384 pair for
  the checksums, CNSA 2.0 and CNSA 1.0, enforced by each key's algorithm; the statement binding the
  tag; the release key apart from the updater keys; no standby, since users check the keys at
  download time, and fingerprints published off GitHub, since a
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
