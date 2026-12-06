# shellcheck shell=sh
# Sourced, after ml-dsa.sh, ecdsa.sh and release-keys.sh, by the scripts that
# read the desktop updater's update-keys.json: check-update-keys.sh and
# sign-updater-manifest.sh. Each pair, `current` and `standby`, holds an
# ML-DSA-87 and an ECDSA P-384 key, as release-keys.json's slots do, and the
# endpoint of the manifest it signs.

# Where installed apps read each pair's envelope, latest-<pair id>.json. The
# scripts that source this file read it.
# shellcheck disable=SC2034
UPDATE_ENDPOINT_PREFIX=https://updates.kubetail.com/desktop/stable/

# update_keys_pair <update-keys.json> <slot> <dir> writes the slot's keys to
# <dir>/<slot>.ml_dsa_87.pem and <dir>/<slot>.ecdsa_p384.pem, and prints the
# pair's id, its ML-DSA-87 key's.
update_keys_pair() {
	release_key "$1" "$2" ml_dsa_87 "$3/$2.ml_dsa_87.pem" || return
	release_key "$1" "$2" ecdsa_p384 "$3/$2.ecdsa_p384.pem" || return
	ml_dsa_key_id "$3/$2.ml_dsa_87.pem"
}

# update_keys_private_pair <ML-DSA-87 PEM> <ECDSA P-384 PEM> <dir> <name>
# writes the public halves of two private keys to <dir>/<name>.ml_dsa_87.pem
# and <dir>/<name>.ecdsa_p384.pem, each checked against its slot's algorithm,
# and prints the pair's id. The empty -passin makes an encrypted key fail.
update_keys_private_pair() {
	if ! openssl pkey -in "$1" -passin pass: -pubout -out "$3/$4.ml_dsa_87.pem" 2>/dev/null ||
		! openssl pkey -in "$2" -passin pass: -pubout -out "$3/$4.ecdsa_p384.pem" 2>/dev/null; then
		echo "cannot read the $4 pair's private keys" >&2
		return 1
	fi
	ml_dsa_require_ml_dsa_87 "$3/$4.ml_dsa_87.pem" 2>/dev/null || {
		echo "the $4 pair's ML-DSA-87 secret is not an ML-DSA-87 key" >&2
		return 1
	}
	ecdsa_require_p384 "$3/$4.ecdsa_p384.pem" 2>/dev/null || {
		echo "the $4 pair's ECDSA P-384 secret is not an ECDSA P-384 key" >&2
		return 1
	}
	ml_dsa_key_id "$3/$4.ml_dsa_87.pem"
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

# update_keys_throwaway_pair <dir> <name> makes a throwaway pair, for a dry
# run: <dir>/<name>.ml_dsa_87.key and <dir>/<name>.ecdsa_p384.key. It prints
# the pair as a slot of release-keys.json or update-keys.json holds its keys.
update_keys_throwaway_pair() {
	openssl genpkey -algorithm ML-DSA-87 -out "$1/$2.ml_dsa_87.key" || return
	openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve \
		-out "$1/$2.ecdsa_p384.key" || return
	jq -n --arg ml_dsa_87 "$(openssl pkey -in "$1/$2.ml_dsa_87.key" -pubout -outform DER | openssl base64 -A)" \
		--arg ecdsa_p384 "$(openssl pkey -in "$1/$2.ecdsa_p384.key" -pubout -outform DER | openssl base64 -A)" \
		'{$ml_dsa_87, $ecdsa_p384}'
}
