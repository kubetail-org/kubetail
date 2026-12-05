#!/usr/bin/env bash
# Builds a component's image as release-docker.yml does, without pushing, and
# starts it.
#
#   bash scripts/build-docker-image.sh <component>
#
# For the final and final-alpine targets, it builds the image for the runner's
# arch with an SBOM, as the release does, then loads it and starts it with
# --help. Its buildx builder must export OCI, as a docker-container one does.
# VERSION, when set, is the build argument cli/Dockerfile reads.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
targets=(final final-alpine)

# Each Dockerfile sits in its component's folder.
dockerfile() {
  case "$1" in
    cli | dashboard) echo "$root/$1/Dockerfile" ;;
    cluster-api) echo "$root/cluster/api/Dockerfile" ;;
    cluster-agent) echo "$root/cluster/agent/Dockerfile" ;;
    *)
      echo "unknown component: $1" >&2
      return 1
      ;;
  esac
}

if [ $# -ne 1 ]; then
  echo "usage: $0 <component>" >&2
  exit 2
fi
component="$1"
file="$(dockerfile "$component")"
args=(--file "$file")
if [ -n "${VERSION:-}" ]; then
  args+=(--build-arg "VERSION=$VERSION")
fi
out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT

for target in "${targets[@]}"; do
  docker buildx build "${args[@]}" --target "$target" --sbom=true \
    --output "type=oci,dest=$out/$target,tar=false" "$root"
  # From the builder's cache. The classic image store loads no attestation.
  docker buildx build "${args[@]}" --target "$target" --provenance=false \
    --load --tag "kubetail-$component:$target" "$root"
  # The runner has no emulator, so a binary built for another arch fails here.
  docker run --rm "kubetail-$component:$target" --help
done
