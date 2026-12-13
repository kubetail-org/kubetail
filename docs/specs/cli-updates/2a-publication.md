# Step 2a: Publication

Signs a CLI final's update manifest and puts it on `updates.kubetail.com`, and checks daily that what is live verifies.

Needs: step 1a, landed on `wip/cli-updates`. The manifest, the envelope, the keys and `Verify` are as `cli/CLAUDE.md` and the code there state them.

## Design

`publish-cli-updates.yml` mirrors `publish-desktop-updates.yml`, and `publish.yml` dispatches it on `main` for a `cli/v*` final, as it does the desktop's, so that it signs with `main`'s code and key policy.

- **`check`** requires `cli/v<version>` to be a published final.
- **`sign`** enters `cli-update-signing` and verifies the release before it reads a key. The release key pair signs a statement, not the list: `kubetail-release-checksums/1`, the tag, the list's name and the list (`scripts/lib/release-checksums.sh`). The job downloads `SHA512SUMS`, `SHA512SUMS.sig` and `SHA512SUMS.p384.sig` of `cli/v<version>` and requires both signatures, by one slot's pair of `release-keys.json`, over the statement it builds from the requested tag. It never reads the tag from a file. It then writes the manifest from the version and signs it with each slot whose two secrets are set, as the desktop's does, into one envelope. It fails when no signing pair is in `main`'s CLI `update-keys.json`.

  The CLI's manifest names no release file, so the job verifies the statement alone. `scripts/verify-release-checksums.sh <tag> <dir> <file>` verifies the statement and then one file's line; its statement check moves to a function in `scripts/lib/release-checksums.sh`, which it and a new `scripts/verify-release-statement.sh <tag> <dir>` both call. The file verifier's behaviour is unchanged.
- **`verify`** checks the envelope with the CLI's own `Verify`, through a small Go `main` beside it: a listed pair must verify it, and it must offer the version.
- **`upload`** enters `updates` and puts the envelope `sign` wrote in the same attempt at `cli/stable/latest.json`, moving the channel back only with `force`.

A dry run signs with throwaway keys and enters no environment.

The desktop's scripts take the product as a parameter rather than gaining CLI copies:

| Script | Change |
|---|---|
| `sign-update-manifest.sh` | The product names the payload type, the tag prefix, the secrets and the `update-keys.json`; the CLI's manifest is written from the version |
| `check-update-upload.sh` | Reads either product's `update-keys.json`, payload type and envelope limit |
| `check-desktop-release-published.sh` | Becomes `check-release-published.sh <component> <version>` |
| `check-signing-policy-current.sh` | Its paths name `check-release-published.sh` in place of the script it renames, and gain the CLI's `update-keys.json` and `publish-cli-updates.yml` |
| `download-live-update-envelope.sh` | None: it takes a prefix |
| `verify-release-checksums.sh` | Its statement check moves to `scripts/lib/release-checksums.sh`; `verify-release-statement.sh` is new, and joins the signing-policy paths |

`check-channels-cli.yml` gains an `updates` job, daily. The Go `main` beside the verifier fetches the live envelope and runs `Verify` on it against the CLI's list. It fails unless the envelope offers the latest `cli/v*` final.

**Bootstrap.** The endpoint is absent until the first signed final. While the latest final is `cli/v0.18.3`, named in the job, a 404 or 403 for the envelope passes. The public origin answers a missing object and a refused one alike, so the job's summary says that the envelope is absent or unreadable and that public reads are untested until the first publication. An envelope that is served must still verify. From any later final on, the envelope is required, and a 404 or 403 fails. A maintainer removes the condition after the first publication.

## Tasks

1. The scripts' product parameter, with their bats files.
2. `publish-cli-updates.yml`, the dispatch job in `publish.yml`, and the workflow's entry in `tools/cicallers`.
3. The live-envelope checker and the `updates` job.
4. `.github/ci-config/path-filters.yml`: the new workflow's and scripts' paths.

## Acceptance

- A dry run for a published final writes one envelope, which the CLI's `Verify` accepts against the throwaway list.
- `sign` refuses a version whose release is a draft or a pre-release, and one whose `SHA512SUMS` statement does not verify.
- `sign` refuses a release whose `SHA512SUMS` carries valid signatures made for another tag.
- `sign` refuses a release with no `SHA512SUMS`, as `cli/v0.18.3` has none.
- A change on `main` to `check-release-published.sh` alone fails a dispatch from an older commit.
- `verify-release-statement.sh` passes for a signed final with no file named, and `verify-release-checksums.sh` passes and fails as it did.
- The daily check passes on a 404 and on a 403 while the latest final is `cli/v0.18.3`, saying public reads are untested, and fails on either once a later final exists.
- The daily check fails on an envelope that is served and does not verify, during bootstrap as after it.
- After its statement check moves, the file verifier checks the signatures and looks up the file's line in the same copy of `SHA512SUMS`.
- `sign` refuses to sign when no signing pair is in the CLI's `update-keys.json`.
- `check-update-upload.sh` refuses an older version without `force`, for the CLI as for the desktop.
- The desktop's publication is unchanged: its bats files pass as they did.
- The `updates` job fails on an envelope that does not verify, and on one that offers an older final.

## When it lands

- **`.github/CLAUDE.md`**: `publish-cli-updates.yml` beside the desktop's dispatch.
- **`apps/desktop/src-tauri/src/updater/CLAUDE.md`**: the scripts it owns serve both products, under their new names.
- **`cli/CLAUDE.md`**: who signs a manifest and what checks the live one.
- **`apps/desktop/docs/update-keys.md`**: the CLI's publication, its withdrawal with `force`, and how to tell a forged CLI envelope from a publication or a withdrawal after a compromise: verify its signatures with the CLI's verifier, then compare its version with what was published.
- Delete this spec and its row in the README.
