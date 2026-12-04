#!/usr/bin/env bash
# Builds kubetail-org/kubetail-nix's flake from a vendored source archive and
# checks `kubetail --version`. It renders default.nix with kubetail-nix's
# scripts/render-default-nix.sh, the script its release.yml publishes with, so
# it builds what a release would publish. check-builds-cli.yml runs it on
# main's archive.
#
# No release serves the archive. fetchurl's output is fixed by its name and
# hash, so Nix takes the archive added to the store here and downloads nothing.
#
# Usage: cli/scripts/check-nix-package.sh <version> <archive> <kubetail-nix>
#   (needs nix and what render-default-nix.sh needs; overwrites
#   <kubetail-nix>/default.nix)
set -euo pipefail

usage="usage: check-nix-package.sh <version> <archive> <kubetail-nix>"
version="${1:?$usage}"
archive="${2:?$usage}"
flake="$(cd "${3:?$usage}" && pwd)"
bash "$flake/scripts/render-default-nix.sh" "$version" "$archive" >"$flake/default.nix"
cat "$flake/default.nix"

nix-store --add-fixed sha256 "$archive"
out="$(mktemp -d)/result"
nix build "path:$flake" -L --no-write-lock-file --out-link "$out"

expected="kubetail version $version"
actual="$("$out/bin/kubetail" --version)"
echo "$actual"
if [ "$actual" != "$expected" ]; then
  echo "::error::expected \"$expected\" but got \"$actual\""
  exit 1
fi
