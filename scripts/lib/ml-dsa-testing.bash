# shellcheck shell=bash
# Loaded by the bats files of the scripts that sign or verify with ML-DSA-87
# (`load lib/ml-dsa-testing` from scripts/). Every key it makes is a throwaway.

# ml_dsa_skip_unless_supported skips the test where OpenSSL cannot make an
# ML-DSA key, and fails it instead when REQUIRE_ML_DSA=1, as CI's Linux leg
# sets.
ml_dsa_skip_unless_supported() {
  if openssl genpkey -algorithm ML-DSA-87 -out /dev/null 2>/dev/null; then
    return
  fi
  if [ "${REQUIRE_ML_DSA:-}" = 1 ]; then
    echo "REQUIRE_ML_DSA=1, but $(openssl version 2>&1) cannot make an ML-DSA-87 key" >&2
    return 1
  fi
  skip "$(openssl version 2>&1) cannot make an ML-DSA-87 key"
}

# ml_dsa_test_key <dir> <name> [<algorithm>] writes <name>.pem, a private key,
# and <name>.pub.pem, its public half.
ml_dsa_test_key() {
  openssl genpkey -algorithm "${3:-ML-DSA-87}" -out "$1/$2.pem"
  openssl pkey -in "$1/$2.pem" -pubout -out "$1/$2.pub.pem"
}

# ml_dsa_test_der64 <public key PEM> prints a key, of any algorithm, as
# release-keys.json holds it: base64 of its DER, on one line.
ml_dsa_test_der64() {
  openssl pkey -pubin -in "$1" -outform DER | openssl base64 -A
}

# ecdsa_test_key <dir> <name> [<curve>] writes <name>.pem, a private key on the
# curve, P-384 by default, and <name>.pub.pem, its public half.
ecdsa_test_key() {
  openssl genpkey -algorithm EC -pkeyopt "ec_paramgen_curve:${3:-P-384}" -pkeyopt ec_param_enc:named_curve \
    -out "$1/$2.pem"
  openssl pkey -in "$1/$2.pem" -pubout -out "$1/$2.pub.pem"
}

# release_test_keys <dir> [previous] writes a current and, when asked, a
# previous release key pair to <dir>: <slot>.pem and <slot>.pub.pem, ML-DSA-87,
# and <slot>.p384.pem and <slot>.p384.pub.pem, ECDSA P-384. It writes
# <dir>/release-keys.json naming them, with no gpg, and exports the current
# pair's private halves as the signing secrets.
release_test_keys() {
  local slots=(current) slot json='{}'
  [ "${2:-}" = previous ] && slots+=(previous)
  for slot in "${slots[@]}"; do
    ml_dsa_test_key "$1" "$slot"
    ecdsa_test_key "$1" "$slot.p384"
    json=$(jq --arg slot "$slot" --arg ml_dsa_87 "$(ml_dsa_test_der64 "$1/$slot.pub.pem")" \
      --arg ecdsa_p384 "$(ml_dsa_test_der64 "$1/$slot.p384.pub.pem")" \
      '.[$slot] = {$ml_dsa_87, $ecdsa_p384}' <<<"$json")
  done
  printf '%s\n' "$json" >"$1/release-keys.json"
  RELEASE_MLDSA87_SIGNING_KEY=$(cat "$1/current.pem")
  RELEASE_ECDSA_P384_SIGNING_KEY=$(cat "$1/current.p384.pem")
  export RELEASE_MLDSA87_SIGNING_KEY RELEASE_ECDSA_P384_SIGNING_KEY
}

# release_test_edit_keys <dir> <jq argument>... rewrites <dir>/release-keys.json
# with a jq filter.
release_test_edit_keys() {
  local keys="$1/release-keys.json"
  shift
  jq "$@" "$keys" >"$keys.tmp"
  mv "$keys.tmp" "$keys"
}

# update_test_pair <dir> <name> writes a throwaway updater pair: <name>.pem and
# <name>.pub.pem, ML-DSA-87, <name>.p384.pem and <name>.p384.pub.pem, ECDSA
# P-384, and <name>.id, the pair's id.
update_test_pair() {
  ml_dsa_test_key "$1" "$2"
  ecdsa_test_key "$1" "$2.p384"
  openssl pkey -pubin -in "$1/$2.pub.pem" -outform DER | openssl dgst -sha512 -r | cut -c1-16 |
    tr a-f A-F >"$1/$2.id"
}

# update_test_pair_json <dir> <name> prints a pair as update-keys.json holds
# it, its endpoint named for its id.
update_test_pair_json() {
  jq -n --arg ml_dsa_87 "$(ml_dsa_test_der64 "$1/$2.pub.pem")" \
    --arg ecdsa_p384 "$(ml_dsa_test_der64 "$1/$2.p384.pub.pem")" \
    --arg endpoint "https://updates.kubetail.com/desktop/stable/latest-$(cat "$1/$2.id").json" \
    '{$ml_dsa_87, $ecdsa_p384, $endpoint}'
}

# update_test_keys <dir> <current> <standby> writes <dir>/update-keys.json
# naming two pairs update_test_pair made, and exports the current pair's
# private halves as the signing secrets.
update_test_keys() {
  jq -n --argjson current "$(update_test_pair_json "$1" "$2")" \
    --argjson standby "$(update_test_pair_json "$1" "$3")" \
    '{$current, $standby}' >"$1/update-keys.json"
  DESKTOP_UPDATE_MLDSA87_SIGNING_KEY=$(cat "$1/$2.pem")
  DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY=$(cat "$1/$2.p384.pem")
  export DESKTOP_UPDATE_MLDSA87_SIGNING_KEY DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY
}

# update_test_edit_keys <dir> <jq argument>... rewrites <dir>/update-keys.json
# with a jq filter.
update_test_edit_keys() {
  local keys="$1/update-keys.json"
  shift
  jq "$@" "$keys" >"$keys.tmp"
  mv "$keys.tmp" "$keys"
}
