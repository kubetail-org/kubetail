# Security Policy

## Supported Versions

Use this section to tell people about which versions of your project are
currently being supported with security updates.

| Version | Supported          |
| ------- | ------------------ |
| ALL     | :white_check_mark: |

## Reporting a Vulnerability

If you find a security vulnerability please report it privately through
GitHub's [private vulnerability reporting](https://github.com/kubetail-org/kubetail/security/advisories/new),
or send us an email (hello@kubetail.com), and we will respond to you ASAP.
Please don't open a public issue for a suspected vulnerability.

Useful in a report: the version or commit, the platform, what an attacker has
to already hold (a local account, a kubeconfig you can write, a cluster you
control), and the steps that show the behaviour. A proof of concept helps but
isn't required.

## Kubetail Desktop

The desktop app's boundaries, and which protections a test actually pins, are
in [`apps/desktop/docs/security-model.md`](apps/desktop/docs/security-model.md).
Dated review records are in [`apps/desktop/docs/security/`](apps/desktop/docs/security/)
and the open findings are tracked in
[`apps/desktop/docs/TODO.md`](apps/desktop/docs/TODO.md#security).

Some properties are known and recorded rather than unnoticed, so a report
about one tells us nothing new. The main ones:

- **A kubeconfig is a trust decision.** Enabled contexts are connected
  automatically and their `exec` credential plugins run local programs, so
  importing a file an attacker controls is code execution. Use trusted
  kubeconfigs only.
- **The cache is plaintext on disk.** It holds full object bodies, may carry
  credentials outside the redaction table, and survives cloud sign-out. It is
  protected by file mode and ACL, not encryption:
  [by decision](apps/desktop/docs/adr/2026-09-02-the-cache-is-ordinary-application-data.md).
- **Code running in the webview holds the full cluster surface**, because the
  host forwards GraphQL operations unexamined:
  [by decision](apps/desktop/docs/adr/2026-09-03-no-graphql-operation-allowlist.md).
- **Anyone with your OS account inherits the app's access.** The controls here
  do not isolate the app from a compromised user account or host process.

A finding that defeats one of these *as designed*, such as a way to read the
cache from another account or to reach the IPC socket without the user's
privileges, is very much in scope.

## Verifying a Release

Every CLI download, every image and every desktop release file carries a
build provenance attestation, signed through Sigstore for the GitHub Actions
run that built it. Verify one with the [GitHub CLI](https://cli.github.com/),
naming the release's tag and the workflow that published it.

A CLI download, here from `cli/v0.18.0`:

```sh
gh attestation verify kubetail-linux-amd64 \
  -R kubetail-org/kubetail \
  --source-ref refs/tags/cli/v0.18.0 \
  --signer-workflow kubetail-org/kubetail/.github/workflows/release-cli.yml
```

An image, here the Dashboard from `dashboard/v0.17.0`, on Docker Hub or
`ghcr.io/kubetail-org`:

```sh
gh attestation verify oci://kubetail/kubetail-dashboard:0.17.0 \
  -R kubetail-org/kubetail \
  --source-ref refs/tags/dashboard/v0.17.0 \
  --signer-workflow kubetail-org/kubetail/.github/workflows/release-docker.yml
```

The other images are `kubetail-cluster-api`, `kubetail-cluster-agent` and
`kubetail-cli`, each from its own component's tag. An `-alpine` tag is attested
the same way.

A Kubetail Desktop release file, here from `desktop/v0.1.0`:

```sh
gh attestation verify kubetail-desktop-0.1.0-darwin-universal.dmg \
  -R kubetail-org/kubetail \
  --source-ref refs/tags/desktop/v0.1.0 \
  --signer-workflow kubetail-org/kubetail/.github/workflows/release-desktop.yml
```

### Checking a download against its checksums

Each CLI and desktop release publishes `SHA256SUMS` and `SHA512SUMS`. Each
list is signed three times:

- `SHA256SUMS.sig` and `SHA512SUMS.sig`: ML-DSA-87 signatures by the release
  key pair, which a quantum computer cannot forge, and which meet CNSA 2.0.
- `SHA256SUMS.p384.sig` and `SHA512SUMS.p384.sig`: ECDSA P-384 signatures over
  SHA-384 by the same pair, which meet CNSA 1.0.

  Each of these signs the list, its name and the release's tag, so an older
  release's files cannot pass for a newer one's.
- `SHA256SUMS.asc` and `SHA512SUMS.asc`: GPG signatures by the Kubetail bot's
  key, whose fingerprint the release notes also print. They show the list is
  the bot's, not which release it belongs to. The key is Ed25519, so they hold
  against a conventional attacker but not a quantum one: the `.sig` is the
  check that holds. Once GnuPG verifies post-quantum signatures, the bot's
  release key will change to a post-quantum OpenPGP key, announced a release
  ahead, and the `.asc` files will keep their names.

Download the keys that signed the release from
[www.kubetail.com/security/release-keys](https://www.kubetail.com/security/release-keys)
as `key.pem` (ML-DSA-87) and `key.p384.pem` (ECDSA P-384). Compare their
fingerprints with the ones the release notes print and with the DNS records,
which nothing on GitHub can change:

```sh
openssl pkey -pubin -in key.pem -outform DER | openssl dgst -sha512 -r
openssl pkey -pubin -in key.p384.pem -outform DER | openssl dgst -sha512 -r
dig +short TXT _release-keys.kubetail.com
```

Then name the tag you meant to download and check the file. It needs OpenSSL
3.5 or later; macOS's LibreSSL cannot check ML-DSA (`brew install openssl@3`).
Each command runs only if the one before it succeeded. A verifier held to one
suite can drop the other suite's `pkeyutl` check:

```sh
tag=cli/v0.10.0 file=kubetail-linux-amd64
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
  [ "$(openssl dgst -sha512 -r < "$file" | cut -c1-128)" = "$want" ] &&
  echo "$file: OK"
```

`SHA256SUMS` checks the same way: `SHA256SUMS` in the statement and in place of
`SHA512SUMS`, `SHA256SUMS.sig` and `SHA256SUMS.p384.sig`, `-sha256`, and 64
hex digits in place of 128.
From a clone, `scripts/verify-release-checksums.sh <tag> <dir> <file>` runs
the same check against the committed `release-keys.json`.

To check the GPG signature, download the bot's public key from the same page
as `kubetail-bot.asc` and put it alone in a keyring of its own. Check its
fingerprint against the one the release notes print, then verify against that
keyring alone, so no other key you hold can pass:

```sh
gpg --no-default-keyring --keyring ./kubetail-bot.gpg --import kubetail-bot.asc
gpg --no-default-keyring --keyring ./kubetail-bot.gpg --fingerprint
gpgv --keyring ./kubetail-bot.gpg SHA256SUMS.asc SHA256SUMS
```
