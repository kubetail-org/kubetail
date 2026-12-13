# shellcheck shell=sh
# Sourced, after ml-dsa.sh, ecdsa.sh and release-keys.sh, by the scripts that
# read a product's update-keys.json, the desktop app's or the CLI's:
# check-update-keys.sh and sign-update-manifest.sh. Its `pairs` lists the
# pairs a build from it trusts, each an ML-DSA-87 and an ECDSA P-384 key,
# numbered here from 1. A native Windows jq ends its lines with CRLF, so the
# carriage returns are dropped from what it prints.

# update_keys_count <update-keys.json> prints how many pairs the file lists.
update_keys_count() {
	_count=$(jq -er '.pairs | arrays | length' "$1" 2>/dev/null) || {
		echo "$1 has no list of pairs" >&2
		return 1
	}
	printf '%s\n' "$_count" | tr -d '\r'
}

# update_keys_pair <update-keys.json> <n> <dir> writes the nth pair's keys to
# <dir>/pair-<n>.ml_dsa_87.pem and <dir>/pair-<n>.ecdsa_p384.pem. Fails when
# either key is absent or empty, a placeholder, or not of its algorithm, and
# when its string is not exactly its DER's base64: a shell variable drops a
# NUL and a trailing newline, and openssl takes nonzero trailing bits, which
# the CLI's and the desktop's readers refuse.
update_keys_pair() {
	for _alg in ml_dsa_87 ecdsa_p384; do
		_b64=$(jq -r --argjson i "$(($2 - 1))" --arg alg "$_alg" \
			'.pairs[$i] | objects | .[$alg] // "" | strings' "$1") || {
			echo "$1 is not a JSON object" >&2
			return 1
		}
		_b64=$(printf '%s' "$_b64" | tr -d '\r')
		if [ -z "$_b64" ]; then
			echo "$1 has no $_alg key in pair $2" >&2
			return 1
		fi
		release_key_decode "$_b64" "$1's pair $2 $_alg key" "$_alg" "$3/pair-$2.$_alg.pem" || return
		_der64=$(openssl pkey -pubin -in "$3/pair-$2.$_alg.pem" -outform DER | openssl base64 -A)
		jq -e --argjson i "$(($2 - 1))" --arg alg "$_alg" --arg want "$_der64" \
			'.pairs[$i][$alg] == $want' "$1" >/dev/null || {
			echo "$1's pair $2 $_alg key is not its DER's base64 alone" >&2
			return 1
		}
	done
}

# update_keys_key_id <public key PEM> prints a key's id, the SHA-256 of its
# DER in lowercase hex: what an envelope's keyid calls the key.
update_keys_key_id() {
	openssl pkey -pubin -in "$1" -noout 2>/dev/null || {
		echo "$1 is not a public key" >&2
		return 1
	}
	openssl pkey -pubin -in "$1" -outform DER | openssl dgst -sha256 -r | cut -c1-64
}

# update_keys_private_pair <ML-DSA-87 PEM> <ECDSA P-384 PEM> <dir> <name>
# writes the public halves of two private keys to <dir>/<name>.ml_dsa_87.pem
# and <dir>/<name>.ecdsa_p384.pem, each checked against its algorithm. The
# empty -passin makes an encrypted key fail.
update_keys_private_pair() {
	if ! openssl pkey -in "$1" -passin pass: -pubout -out "$3/$4.ml_dsa_87.pem" 2>/dev/null ||
		! openssl pkey -in "$2" -passin pass: -pubout -out "$3/$4.ecdsa_p384.pem" 2>/dev/null; then
		echo "cannot read $4's private keys" >&2
		return 1
	fi
	ml_dsa_require_ml_dsa_87 "$3/$4.ml_dsa_87.pem" 2>/dev/null || {
		echo "$4's ML-DSA-87 secret is not an ML-DSA-87 key" >&2
		return 1
	}
	ecdsa_require_p384 "$3/$4.ecdsa_p384.pem" 2>/dev/null || {
		echo "$4's ECDSA P-384 secret is not an ECDSA P-384 key" >&2
		return 1
	}
}

# update_keys_share <pair> <pair> succeeds when the two pairs hold a key in
# common. A pair is the path its two PEMs share, before .ml_dsa_87.pem and
# .ecdsa_p384.pem.
update_keys_share() {
	for _a in ml_dsa_87 ecdsa_p384; do
		for _b in ml_dsa_87 ecdsa_p384; do
			cmp -s "$1.$_a.pem" "$2.$_b.pem" && return 0
		done
	done
	return 1
}

# update_keys_same <pair> <pair> succeeds when the two pairs are one: both
# keys the same.
update_keys_same() {
	cmp -s "$1.ml_dsa_87.pem" "$2.ml_dsa_87.pem" && cmp -s "$1.ecdsa_p384.pem" "$2.ecdsa_p384.pem"
}

# update_keys_throwaway_pair <dir> <name> makes a throwaway pair, for a dry
# run: <dir>/<name>.ml_dsa_87.key and <dir>/<name>.ecdsa_p384.key. It prints
# the public halves as a slot of release-keys.json, or a pair of
# update-keys.json, holds them.
update_keys_throwaway_pair() {
	openssl genpkey -algorithm ML-DSA-87 -out "$1/$2.ml_dsa_87.key" || return
	openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve \
		-out "$1/$2.ecdsa_p384.key" || return
	jq -n --arg ml_dsa_87 "$(openssl pkey -in "$1/$2.ml_dsa_87.key" -pubout -outform DER | openssl base64 -A)" \
		--arg ecdsa_p384 "$(openssl pkey -in "$1/$2.ecdsa_p384.key" -pubout -outform DER | openssl base64 -A)" \
		'{$ml_dsa_87, $ecdsa_p384}'
}
