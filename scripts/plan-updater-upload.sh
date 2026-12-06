#!/usr/bin/env bash
# Plans an updater publication: prints `upload <name>` for each envelope in
# <envelope dir> and `delete <name>` for every live envelope in <live dir>
# that is not among them, so the bucket holds exactly the envelopes signed for
# the pairs in service. It prints nothing and fails when:
#   - <envelope dir> holds other names than <expected names>, a
#     space-separated list, or they lack the current pair's envelope, by
#     <update-keys.json>;
#   - an envelope's signed bytes are not <version>;
#   - <force> is not true and <version> is older than the highest version a
#     live envelope offers, or a live envelope's version cannot be read.
#
# It needs no ML-DSA support: a pair's id is the SHA-512 of its key's DER.
#
#   bash scripts/plan-updater-upload.sh <update-keys.json> <live dir> <envelope dir> <expected names> <version> <force>
set -euo pipefail

if [ $# -ne 6 ]; then
  echo "usage: plan-updater-upload.sh <update-keys.json> <live dir> <envelope dir> <expected names> <version> <force>" >&2
  exit 2
fi
keys=$1 live=$2 envelopes=$3 expected=$4 version=$5 force=$6
case "$force" in true | false) ;; *)
  echo "force is true or false, not $force" >&2
  exit 2
  ;;
esac
if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "not a desktop final: $version" >&2
  exit 1
fi

# The version an envelope's signed bytes name, or nothing.
signed_version() {
  jq -r '.manifest | @base64d | fromjson | .version | strings' "$1" 2>/dev/null || true
}

current_id=$(jq -r '.current.ml_dsa_87 // "" | strings' "$keys" | openssl base64 -d -A |
  openssl dgst -sha512 -r | cut -c1-16 | tr a-f A-F)
read -ra want <<<"$expected"
held=()
while IFS= read -r name; do
  held+=("$name")
done < <(cd "$envelopes" && LC_ALL=C ls -A)
if [ "$(printf '%s\n' "${want[@]}" | LC_ALL=C sort)" != "$(printf '%s\n' "${held[@]}" | LC_ALL=C sort)" ]; then
  echo "$envelopes holds ${held[*]:-nothing}; sign wrote ${want[*]:-nothing}" >&2
  exit 1
fi
if ! printf '%s\n' "${want[@]}" | grep -qxF "latest-$current_id.json"; then
  echo "no envelope for the current pair, latest-$current_id.json" >&2
  exit 1
fi
for name in "${want[@]}"; do
  if [[ ! "$name" =~ ^latest-[0-9A-F]{16}\.json$ ]]; then
    echo "not an envelope name: $name" >&2
    exit 1
  fi
  got=$(signed_version "$envelopes/$name")
  if [ "$got" != "$version" ]; then
    echo "$name is version ${got:-unreadable}, not $version" >&2
    exit 1
  fi
done

highest=''
for path in "$live"/latest-*.json; do
  [ -e "$path" ] || continue
  name=$(basename "$path")
  got=$(signed_version "$path")
  if [ -z "$got" ]; then
    if [ "$force" != true ]; then
      echo "live $name names no version; dispatch with force to replace it" >&2
      exit 1
    fi
    continue
  fi
  echo "live $name: $got" >&2
  highest=$(printf '%s\n' "$highest" "$got" | sed '/^$/d' | sort -V | tail -1)
done
if [ -n "$highest" ] && [ "$(printf '%s\n' "$highest" "$version" | sort -V | tail -1)" != "$version" ]; then
  if [ "$force" != true ]; then
    echo "$highest is live, newer than $version; dispatch with force to replace it" >&2
    exit 1
  fi
  echo "replacing live $highest with $version" >&2
fi

for name in "${want[@]}"; do
  echo "upload $name"
done
for path in "$live"/latest-*.json; do
  [ -e "$path" ] || continue
  name=$(basename "$path")
  if ! printf '%s\n' "${want[@]}" | grep -qxF "$name"; then
    echo "delete $name"
  fi
done
