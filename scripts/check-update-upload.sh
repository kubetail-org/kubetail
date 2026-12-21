#!/usr/bin/env bash
# Checks a product's update publication before the upload: <envelope dir>
# holds latest.json alone, an envelope no larger than the product reads, of its
# payload type, that names <version> and carries a signature under each key id
# of at least one pair <update-keys.json> lists, and, unless <force> is true,
# <version> is no older than the version the live envelope in <live dir>
# offers. A live envelope whose version is not a final needs <force> too.
#
# It verifies no signature, so it needs no ML-DSA support: sign made them, and
# this catches an envelope no build would accept before it replaces the live
# one.
#
#   bash scripts/check-update-upload.sh <cli|desktop> <update-keys.json> <live dir> <envelope dir> <version> <force>
set -euo pipefail

if [ $# -ne 6 ]; then
  echo "usage: check-update-upload.sh <cli|desktop> <update-keys.json> <live dir> <envelope dir> <version> <force>" >&2
  exit 2
fi
product=$1 keys=$2 live=$3 envelopes=$4 version=$5 force=$6
case "$product" in cli | desktop) ;; *)
  echo "not a product with update manifests: $product" >&2
  exit 2
  ;;
esac
payload_type=application/vnd.kubetail.$product-update.v1+json
# The most of an envelope either product reads: updatecheck.MaxEnvelope and
# manifest::MAX_ENVELOPE.
max_envelope=65536
# A final as each product's semver parses one: no leading zeros.
final='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
case "$force" in true | false) ;; *)
  echo "force is true or false, not $force" >&2
  exit 2
  ;;
esac
if [[ ! "$version" =~ $final ]]; then
  echo "not a $product final: $version" >&2
  exit 1
fi

# An envelope's payload, decoded from either base64 alphabet, as both
# products do.
payload='.payload | gsub("-"; "+") | gsub("_"; "/") | @base64d | fromjson'

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# key_id <base64 DER>: a key's id, the SHA-256 of its DER. openssl decodes the
# base64 from a file: Git Bash's printf writes an ML-DSA-87 key's 3,488
# characters to a pipe 1 KiB at a time, and a native Windows openssl reading
# the pipe can decode the first part alone. Each step is chained: errexit is
# off in a command substitution, and a failed decode would leave the last
# key's DER to be hashed again.
key_id() {
  printf '%s' "$1" >"$tmp/key.b64" &&
    openssl base64 -d -A -in "$tmp/key.b64" -out "$tmp/key.der" &&
    openssl dgst -sha256 -r <"$tmp/key.der" | cut -c1-64
}

# The version an envelope's payload names, or nothing.
signed_version() {
  jq -r "$payload | .version | strings" "$1" 2>/dev/null || true
}

held=$(cd "$envelopes" && LC_ALL=C ls -A)
if [ "$held" != latest.json ]; then
  held=${held//$'\n'/ }
  echo "$envelopes holds ${held:-nothing}, not latest.json alone" >&2
  exit 1
fi
# BSD wc pads the count with spaces.
size=$(wc -c <"$envelopes/latest.json" | tr -d " ")
if [ "$size" -gt "$max_envelope" ]; then
  echo "latest.json is $size bytes, over the $max_envelope the $product reads" >&2
  exit 1
fi
# Compared in jq: $(...) would drop a trailing newline the payload keeps.
if ! jq -e --arg version "$version" "$payload | .version == \$version" \
  "$envelopes/latest.json" >/dev/null 2>&1; then
  got=$(jq -c "$payload | .version" "$envelopes/latest.json" 2>/dev/null || true)
  echo "latest.json is version ${got:-unreadable}, not $version" >&2
  exit 1
fi
got=$(jq -r '.payloadType | strings' "$envelopes/latest.json")
if [ "$got" != "$payload_type" ]; then
  echo "latest.json is of type ${got:-none}, not $payload_type" >&2
  exit 1
fi
# The keys of each listed pair, one pair to a line.
pairs=$(jq -r '.pairs[] | [.ml_dsa_87, .ecdsa_p384] | map(strings) | join(" ")' "$keys")
signed=false
while read -r ml ec; do
  if ! ml_id=$(key_id "$ml") || ! ec_id=$(key_id "$ec"); then
    echo "cannot hash a key $keys lists" >&2
    exit 1
  fi
  if jq -e --arg ml "$ml_id" --arg ec "$ec_id" '
    . as $envelope | [$ml, $ec] | all(. as $id | any($envelope.signatures[]; .keyid == $id and (.sig | length > 0)))' \
    "$envelopes/latest.json" >/dev/null; then
    signed=true
    break
  fi
done <<<"$pairs"
if [ "$signed" != true ]; then
  echo "latest.json carries no signature by both keys of a pair $keys lists" >&2
  exit 1
fi

[ -e "$live/latest.json" ] || exit 0
got=$(signed_version "$live/latest.json")
if [[ ! "$got" =~ $final ]]; then
  if [ "$force" != true ]; then
    echo "the live envelope names no $product final (${got:-none}); dispatch with force to replace it" >&2
    exit 1
  fi
elif [ "$(printf '%s\n' "$got" "$version" | sort -V | tail -1)" != "$version" ]; then
  if [ "$force" != true ]; then
    echo "$got is live, newer than $version; dispatch with force to replace it" >&2
    exit 1
  fi
  echo "replacing live $got with $version" >&2
fi
