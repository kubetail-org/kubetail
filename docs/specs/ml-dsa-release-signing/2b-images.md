# Step 2b: sign each image's name and digest with the release key

Status: Deferred until cosign signs and verifies ML-DSA
([sigstore-go#696](https://github.com/sigstore/sigstore-go/issues/696)). Images keep keyless
cosign. `push-image-index.sh`, and the manifest job's use of the digest it pushed, are built.

Needs: step 1.

## Goal

After this step, each image index `release-docker.yml` publishes, on Docker Hub and GHCR, carries an
ML-DSA-87 signature by the release key as an OCI referrer, beside its keyless cosign signature and
build provenance. A user checks that the image they asked for, by repository, version tag and
digest, is the one the release key signed.

## The statement

What is signed is a statement, not the bare digest. Two tags or repositories can share an index
digest, so the statement names the one it was issued for:

```text
kubetail-image-signature/1
<repository>:<tag>
<digest>
```

One per repository and version tag the job pushes: `kubetail/<image>` and
`ghcr.io/kubetail-org/<image>`, each plain and `-alpine`. `latest` is not signed; a user verifies a
version tag.

**A verifier never reads the statement for its fields.** It builds the expected statement from the
repository and tag it asked for and the digest that tag resolves to, and compares the whole signed
statement with it, byte for byte.

## What it builds

- **`scripts/write-image-statement.sh <repository> <tag> <digest>`** prints the statement. It
  refuses a digest that is not `sha256:<64 hex>` and a repository or tag with a newline.
- **`scripts/verify-image-statement.sh <repository> <tag> <digest> <statement> <signature>`** builds
  the expected statement with `write-image-statement.sh`, refuses a statement that differs from it
  in any byte, then verifies the signature against `current` or `previous` of `release-keys.json`. It reads nothing
  from a registry: the docs show how to fetch the three inputs.
- **`scripts/push-image-index.sh <repository>:<tag> <index file>`** pushes the index bytes with
  `oras manifest push` and prints their digest, the SHA-256 of the file. That digest names the bytes
  this run assembled, and is what it signs; `oras` computes the digest it reports from the same
  bytes, so the report confirms nothing about the registry. To confirm the registry serves them, the
  script then fetches `<repository>@<digest>` with `oras manifest fetch` and fails unless the
  returned bytes equal the file.
- **`create-and-publish-manifest`** in `release-docker.yml`:
  - Runs on `ubuntu-26.04`.
  - Checks out `needs.config.outputs.git_sha`, the commit the config job resolved the tag to and
    the build used (`persist-credentials: false`), for the scripts and the public key; the job has
    no checkout today.
  - Fetches `oras` from its GitHub release and checks it by SHA-256 before it runs.
  - **Knows each index's digest from its own push, never from reading a tag back.** For each
    repository it writes the index with `docker buildx imagetools create --dry-run` and pushes those
    bytes with `push-image-index.sh`. The digest that returns is the one this run assembled, and is
    the only digest used for that repository: by cosign, by the provenance attestation, in the
    statement and by `oras attach`. *Get image digest*, which read the Docker Hub tag back and used
    its digest for both registries, goes.
  - After the cosign signatures and before `latest` moves, writes each repository's statement,
    signs it with `sign-release.sh`, and attaches the statement and its `.sig` to that repository's
    digest with `oras attach`, artifact type `application/vnd.kubetail.image-signature.v1`.
  - Signs in a job of its own in `release-signing`, since an environment applies to a whole job
    and this one holds `production`'s Docker Hub token. `release-signing` then allows the
    `dashboard/v*`, `cluster-api/v*` and `cluster-agent/v*` tags. How the jobs split around
    `latest` is settled when this step is built.
  - A dry run pushes nothing today, so it signs nothing; it runs `write-image-statement.sh` and
    `sign-release.sh` with a throwaway key over a placeholder digest.

**Verification**, in `SECURITY.md`'s *Verifying a Release*, after `gh attestation verify`. The
example uses `verify-image-statement.sh`, which stops at the first failed check: a statement for
another name never reaches the signature check. Each referrer is pulled into a fresh directory, and
the public key, the one the script names, stays outside it, so a pulled file can never stand in for
the key. Two tags can share a digest, so it checks each referrer until one verifies, and fails when
none does. For `ghcr.io/kubetail-org/kubetail-dashboard:0.17.0`, from a clone of the repo:

```sh
repo=ghcr.io/kubetail-org/kubetail-dashboard tag=0.17.0
digest=$(oras resolve "$repo:$tag")
verified=no
for ref in $(oras discover --format json \
    --artifact-type application/vnd.kubetail.image-signature.v1 "$repo@$digest" |
    jq -r '.referrers[].digest'); do
  dir=$(mktemp -d)
  oras pull -o "$dir" "$repo@$ref"
  if scripts/verify-image-statement.sh "$repo" "$tag" "$digest" \
      "$dir/statement" "$dir/statement.sig"; then
    verified=yes
    break
  fi
done
[ "$verified" = yes ]
```

The script takes the keys from `KUBETAIL_RELEASE_KEYS`, by default the committed
`release-keys.json`. A user without a clone checks the signature with `openssl pkeyutl` and the key
from the keys page, as step 1 shows.

## What it leaves alone

- Keyless cosign and the build provenance attestations.
- The per-arch builds and their digests.

## Acceptance cases

Bats, on the Linux leg of *Test · Shell*, with a throwaway key:

- `write_image_statement_names_the_repository_tag_and_digest`, byte for byte.
- `write_image_statement_refuses_a_digest_that_is_not_sha256` and a newline in a name.
- `verify_image_statement_accepts_the_statement_signed_for_the_name`.
- `verify_image_statement_refuses_a_statement_for_another_tag_of_the_same_digest`: a statement
  signed for `kubetail/x:1.0.0-alpine` is refused for `kubetail/x:1.0.0` at the same digest, though
  its signature is valid.
- `verify_image_statement_refuses_a_statement_for_another_repository_of_the_same_digest`: the GHCR
  statement is refused for Docker Hub.
- `verify_image_statement_refuses_a_bad_signature`.
- `verify_image_statement_refuses_a_tag_moved_to_another_index`: a statement signed for
  `kubetail/x:1.0.0` at digest A is refused when the tag now resolves to digest B.
- `push_image_index_refuses_a_registry_that_serves_other_bytes`, with a stub `oras` whose
  `manifest fetch` returns bytes other than the file's; with the same bytes, it prints the file's
  SHA-256.

Elsewhere:

- A dry run of `release-docker.yml` passes without access to `release-signing`.
- After the first real release: `oras manifest fetch` of each signed digest returns the index the
  run pushed, and among the referrers of the new type `oras discover` lists on it, at least one
  is accepted by `verify-image-statement.sh` for the repository, tag and digest. Two version tags
  can share an index digest, each with its own statement, so more than one referrer is valid. If Docker Hub lists none, the
  [open question](README.md#open-questions) is settled as GHCR alone, and the docs say so.

## Checks

```sh
make lint-repo-sh test-repo
make lint-repo-yaml
make lint-repo-md
```

## When it lands

- New ADR `docs/adr/<date>-sign-each-image-name-and-digest-with-the-release-key.md`: the statement,
  the whole-statement comparison and the OCI referrer, and why not a GitHub release: image tags have
  none.
- `docs/adr/2026-11-10-attest-build-provenance-in-the-release-jobs.md` is unchanged.
- `SECURITY.md` and `README.md`: image verification beside the checksums.
- `apps/desktop/docs/security-model/supply-chain.md`'s release-key row names `release-docker.yml`.
