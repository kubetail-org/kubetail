# shellcheck shell=sh
# Sourced, after ml-dsa.sh and ecdsa.sh, by the scripts that read
# release-keys.json or update-keys.json: check-release-keys.sh,
# sign-release.sh, verify-release-checksums.sh, check-update-keys.sh and
# sign-update-manifest.sh. Each slot of release-keys.json, and each pair of
# update-keys.json, holds one key per algorithm, as base64 of its DER
# SubjectPublicKeyInfo.

# The algorithms of a release key pair, each a field of a slot. The scripts
# that source this file read it.
# shellcheck disable=SC2034
RELEASE_KEY_ALGORITHMS="ml_dsa_87 ecdsa_p384"

# release_key <release-keys.json> <slot> <algorithm> <out PEM> writes a slot's
# key of the algorithm as a PEM. Fails when the slot or its key is absent or
# empty, or the key is not of the algorithm.
release_key() {
	_b64=$(jq -r --arg slot "$2" --arg alg "$3" '.[$slot] | objects | .[$alg] // "" | strings' "$1") || {
		echo "$1 is not a JSON object" >&2
		return 1
	}
	if [ -z "$_b64" ]; then
		echo "$1 has no $2 $3 key" >&2
		return 1
	fi
	release_key_decode "$_b64" "$1's $2 $3 key" "$3" "$4"
}

# release_key_decode <base64 DER> <name> <algorithm> <out PEM> writes a key
# of the algorithm as a PEM, naming it <name> when it fails. The decoded bytes
# must be the key's DER exactly: openssl ignores trailing bytes, which the
# fingerprint the release notes print would hash. openssl decodes the base64
# from a file, <out PEM>.b64: Git Bash's printf writes an ML-DSA-87 key's
# 3,488 characters to a pipe 1 KiB at a time, and a native Windows openssl
# reading the pipe can decode the first part alone.
release_key_decode() {
	printf '%s' "$1" >"$4.b64"
	if ! openssl base64 -d -A -in "$4.b64" -out "$4.der" 2>/dev/null ||
		! openssl pkey -pubin -inform DER -in "$4.der" -out "$4" 2>/dev/null; then
		rm -f "$4.b64" "$4.der"
		echo "$2 is not a public key" >&2
		return 1
	fi
	_der_hex=$(ml_dsa_hex <"$4.der")
	rm -f "$4.b64" "$4.der"
	if [ "$_der_hex" != "$(ml_dsa_der_hex "$4")" ]; then
		echo "$2 is not exactly one key's DER" >&2
		return 1
	fi
	case "$3" in
	ml_dsa_87) ml_dsa_require_ml_dsa_87 "$4" ;;
	ecdsa_p384) ecdsa_require_p384 "$4" ;;
	*)
		echo "unknown release key algorithm: $3" >&2
		return 1
		;;
	esac
}
