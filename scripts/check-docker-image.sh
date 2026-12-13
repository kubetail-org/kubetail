#!/usr/bin/env bash
# Checks a component's published image, as release-docker.yml publishes it,
# at its latest final release and that release's -alpine tag:
#
# - Docker Hub and GHCR name one index by the version tag and by latest (or
#   latest-alpine), and the index holds linux/amd64 and linux/arm64;
# - the image pulls from each registry and starts with --help on the
#   runner's arch;
# - cosign and `gh attestation verify` verify the index from each registry,
#   for the release's tag, as SECURITY.md says.
#
#   bash scripts/check-docker-image.sh <component>
#
# Prints the version it checked; the rest goes to stderr. Needs cosign, and
# GH_TOKEN for gh.
set -euo pipefail

repo=kubetail-org/kubetail
workflow="$repo/.github/workflows/release-docker.yml"
component="$1"

# The highest version of a final release tag, as release-docker.yml picks the
# one latest names.
version="$(gh api --paginate "repos/$repo/tags?per_page=100" --jq '.[].name' |
  sed -nE "s|^$component/v([0-9]+\.[0-9]+\.[0-9]+)\$|\1|p" |
  sort -t . -k 1,1n -k 2,2n -k 3,3n | tail -n 1)"
if [ -z "$version" ]; then
  echo "::error::no final release tag for $component" >&2
  exit 1
fi
tag="$component/v$version"
echo "checking kubetail-$component $version, released by $tag" >&2

for variant in "" -alpine; do
  digest=""
  for image in "docker.io/kubetail/kubetail-$component" "ghcr.io/kubetail-org/kubetail-$component"; do
    for t in "$version$variant" "latest$variant"; do
      d="$(docker buildx imagetools inspect "$image:$t" --format '{{.Manifest.Digest}}')"
      echo "$image:$t is $d" >&2
      digest="${digest:-$d}"
      if [ "$d" != "$digest" ]; then
        echo "::error::$image:$t is $d, not $digest" >&2
        exit 1
      fi
    done
  done

  for image in "docker.io/kubetail/kubetail-$component" "ghcr.io/kubetail-org/kubetail-$component"; do
    ref="$image@$digest"
    arches="$(docker buildx imagetools inspect --raw "$ref" |
      jq -r '[.manifests[].platform | select(.os == "linux") | .architecture] | sort | join(" ")')"
    if [ "$arches" != "amd64 arm64" ]; then
      echo "::error::$ref holds linux/{$arches}, not linux/{amd64 arm64}" >&2
      exit 1
    fi
    docker run --rm --pull always "$ref" --help >&2
    cosign verify "$ref" \
      --certificate-identity "https://github.com/$workflow@refs/tags/$tag" \
      --certificate-oidc-issuer https://token.actions.githubusercontent.com >/dev/null
    gh attestation verify "oci://$ref" -R "$repo" \
      --source-ref "refs/tags/$tag" --signer-workflow "$workflow" >&2
    echo "$ref: ok" >&2
  done
done

echo "$version"
