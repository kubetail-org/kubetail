# shellcheck shell=bash
# Sourced by cli/scripts/render-*-manifest.sh: what each renderer checks and
# reads before it fills in its templates.

# check_version <version>: fails unless <version> is SemVer without build
# metadata, as the cli/v<semver> tag names a release.
check_version() {
  if [[ ! "$1" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
    echo "not a version without build metadata: $1" >&2
    return 1
  fi
}

# release_url <version>: prints $RELEASE_URL, or the release's download URL
# when it is unset. A check sets it to where its own binaries are served.
release_url() {
  printf '%s\n' "${RELEASE_URL:-https://github.com/kubetail-org/kubetail/releases/download/cli%2Fv$1}"
}

# sha256_of <SHA256SUMS> <asset>: prints the asset's SHA-256 from the release's
# SHA256SUMS, or fails when it has none.
sha256_of() {
  local sum
  sum="$(tr -d '\r' <"$1" | awk -v name="$2" '$2 == name || $2 == "*" name {print $1}')"
  if [[ ! "$sum" =~ ^[0-9a-f]{64}$ ]]; then
    echo "no SHA-256 of $2 in $1" >&2
    return 1
  fi
  printf '%s\n' "$sum"
}
