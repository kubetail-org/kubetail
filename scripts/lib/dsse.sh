# shellcheck shell=sh
# Sourced by sign-update-manifest.sh and the desktop updater's
# make-fixtures.sh, which write update manifests in a DSSE envelope
# (https://github.com/secure-systems-lab/dsse). The verifiers encode the
# signed bytes themselves: apps/desktop/src-tauri/src/updater/manifest.rs.

# dsse_pae <payload type> <payload file> prints DSSE's pre-authentication
# encoding of the payload, the bytes each signature is over. Each length is in
# bytes, counted by wc, not ${#var}, which counts characters.
dsse_pae() {
	_type_len=$(printf %s "$1" | wc -c | tr -d ' ')
	_payload_len=$(wc -c <"$2" | tr -d ' ')
	printf 'DSSEv1 %s %s %s ' "$_type_len" "$1" "$_payload_len"
	cat "$2"
}

# dsse_envelope <payload type> <payload file> [<keyid> <signature file>]...
# prints the envelope: the payload and each signature in standard base64, the
# signatures in the order given.
dsse_envelope() {
	_type=$1 _payload=$2
	shift 2
	_sigs='[]'
	while [ $# -gt 0 ]; do
		_sigs=$(printf %s "$_sigs" | jq -c --arg keyid "$1" --arg sig "$(openssl base64 -A <"$2")" \
			'. + [{$keyid, $sig}]')
		shift 2
	done
	jq -n --arg payloadType "$_type" --arg payload "$(openssl base64 -A <"$_payload")" \
		--argjson signatures "$_sigs" '{payloadType: $payloadType, payload: $payload, signatures: $signatures}'
}
