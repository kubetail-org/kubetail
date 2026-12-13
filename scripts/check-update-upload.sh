#!/usr/bin/env bash
# Checks an updater publication before the upload: <envelope dir> holds
# latest.json alone, an envelope no larger than the app reads, of the desktop's
# payload type, that names <version> and carries a signature under each key id
# of at least one pair <update-keys.json> lists, and, unless <force> is true,
# <version> is no older than the version the live envelope in <live dir>
# offers. A live envelope whose version is not a desktop final needs <force>
# too.
#
# It verifies no signature, so it needs no ML-DSA support: sign made them, and
# this catches an envelope no app would accept before it replaces the live one.
#
#   bash scripts/check-update-upload.sh <update-keys.json> <live dir> <envelope dir> <version> <force>
set -euo pipefail

if [ $# -ne 5 ]; then
  echo "usage: check-update-upload.sh <update-keys.json> <live dir> <envelope dir> <version> <force>" >&2
  exit 2
fi
keys=$1 live=$2 envelopes=$3 version=$4 force=$5
payload_type=application/vnd.kubetail.desktop-update.v1+json
# manifest::MAX_ENVELOPE: the app refuses a larger envelope.
max_envelope=65536
# A final as the app's semver parses one: no leading zeros.
final='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
case "$force" in true | false) ;; *)
  echo "force is true or false, not $force" >&2
  exit 2
  ;;
esac
if [[ ! "$version" =~ $final ]]; then
  echo "not a desktop final: $version" >&2
  exit 1
fi

# An envelope's payload, decoded from either base64 alphabet, as the app does.
payload='.payload | gsub("-"; "+") | gsub("_"; "/") | @base64d | fromjson'

# key_id <base64 DER>: a key's id, the SHA-256 of its DER.
key_id() {
  printf '%s' "$1" | openssl base64 -d -A | openssl dgst -sha256 -r | cut -c1-64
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
  echo "latest.json is $size bytes, over the $max_envelope the app reads" >&2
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
  if jq -e --arg ml "$(key_id "$ml")" --arg ec "$(key_id "$ec")" '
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
    echo "the live envelope names no desktop final (${got:-none}); dispatch with force to replace it" >&2
    exit 1
  fi
elif [ "$(printf '%s\n' "$got" "$version" | sort -V | tail -1)" != "$version" ]; then
  if [ "$force" != true ]; then
    echo "$got is live, newer than $version; dispatch with force to replace it" >&2
    exit 1
  fi
  echo "replacing live $got with $version" >&2
fi
