# shellcheck shell=sh
# Sourced by write-release-checksums.sh, verify-release-checksums.sh,
# verify-release-statement.sh and sign-update-manifest.sh: the statement the
# release key signs for each checksum list. It names the tag, so an older
# release's files cannot pass for a newer one's, and the list, so one list's
# signature cannot pass for the other's. release_checksums_verify needs
# ml-dsa.sh, ecdsa.sh and release-keys.sh sourced first.

# release_checksums_require_tag <tag> fails unless the tag is a CLI or desktop
# release's.
release_checksums_require_tag() {
	if ! printf '%s' "$1" | grep -Eq '^(cli|desktop)/v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' ||
		[ "$(printf '%s' "$1" | wc -l)" -ne 0 ]; then
		echo "not a CLI or desktop release tag: $1" >&2
		return 1
	fi
}

# release_checksums_statement <tag> <SHA256SUMS|SHA512SUMS> <list file> prints
# the statement.
release_checksums_statement() {
	printf 'kubetail-release-checksums/1\n%s\n%s\n' "$1" "$2"
	cat "$3"
}

# release_checksums_verify <release-keys.json> <tag> <dir> <work dir> copies
# <dir>/SHA512SUMS to <work dir>/SHA512SUMS and fails unless
# <dir>/SHA512SUMS.sig and SHA512SUMS.p384.sig both verify over the copy's
# statement for <tag>, with the ML-DSA-87 and ECDSA P-384 keys of one slot,
# `current` or `previous`. A caller reads the list from the copy, never from
# <dir> again, which could change between the two reads.
release_checksums_verify() {
	cp "$3/SHA512SUMS" "$4/SHA512SUMS" || return
	release_checksums_statement "$2" SHA512SUMS "$4/SHA512SUMS" >"$4/statement" || return
	_slots=current
	if jq -e 'has("previous")' "$1" >/dev/null; then
		_slots="current previous"
	fi
	for _slot in $_slots; do
		release_key "$1" "$_slot" ml_dsa_87 "$4/$_slot.ml_dsa_87.pem" || return
		release_key "$1" "$_slot" ecdsa_p384 "$4/$_slot.ecdsa_p384.pem" || return
		if ml_dsa_verify "$4/$_slot.ml_dsa_87.pem" "$4/statement" "$3/SHA512SUMS.sig" 2>/dev/null &&
			ecdsa_verify "$4/$_slot.ecdsa_p384.pem" "$4/statement" "$3/SHA512SUMS.p384.sig" 2>/dev/null; then
			return 0
		fi
	done
	echo "SHA512SUMS.sig and SHA512SUMS.p384.sig are not one release key pair's signatures for $2" >&2
	return 1
}
