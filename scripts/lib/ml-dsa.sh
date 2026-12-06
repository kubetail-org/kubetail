# shellcheck shell=sh
# Sourced by every script that signs or verifies with an ML-DSA-87 key:
# check-release-keys.sh, sign-release.sh, write-release-checksums.sh,
# verify-release-checksums.sh, check-update-keys.sh and
# sign-updater-manifest.sh. release-keys.sh and update-keys.sh use its helpers. Each key is
# checked by its DER SubjectPublicKeyInfo, which names the algorithm: `openssl
# pkeyutl` takes the algorithm from the key, so a matching key pair of another
# parameter set would otherwise sign and verify.

# The DER SubjectPublicKeyInfo of every ML-DSA-87 public key starts with these
# bytes, which name OID 2.16.840.1.101.3.4.3.19, and is 2,614 bytes long.
ML_DSA_87_SPKI_PREFIX=30820a32300b060960864801650304031303820a2100
ML_DSA_87_SPKI_LENGTH=2614

# ml_dsa_require_openssl fails unless openssl is OpenSSL 3.5 or later, the
# first to sign ML-DSA. macOS's LibreSSL fails.
ml_dsa_require_openssl() {
	_v=$(openssl version 2>/dev/null) || {
		echo "openssl not found" >&2
		return 1
	}
	case "$_v" in
	"OpenSSL 3."[5-9]* | "OpenSSL 3."[1-9][0-9]* | "OpenSSL "[4-9]*) ;;
	*)
		echo "ML-DSA needs OpenSSL 3.5 or later, not $_v" >&2
		return 1
		;;
	esac
}

# ml_dsa_hex prints stdin as lowercase hex, on one line.
ml_dsa_hex() {
	od -An -v -tx1 | tr -d ' \n'
}

# ml_dsa_der_hex <public key PEM> prints the key's DER SubjectPublicKeyInfo as
# lowercase hex, on one line.
ml_dsa_der_hex() {
	openssl pkey -pubin -in "$1" -outform DER | ml_dsa_hex
}

# ml_dsa_require_ml_dsa_87 <public key PEM> fails unless the key is ML-DSA-87.
ml_dsa_require_ml_dsa_87() {
	_hex=$(ml_dsa_der_hex "$1") || {
		echo "$1 is not a public key" >&2
		return 1
	}
	case "$_hex" in
	"$ML_DSA_87_SPKI_PREFIX"*)
		[ "${#_hex}" -eq $((ML_DSA_87_SPKI_LENGTH * 2)) ] && return
		;;
	esac
	echo "$1 is not an ML-DSA-87 key" >&2
	return 1
}

# ml_dsa_fingerprint <public key PEM> prints the SHA-512 of the key's DER
# SubjectPublicKeyInfo, as 128 lowercase hex digits. The key is read once
# before the pipeline, whose status without pipefail is the last command's: an
# unreadable key would otherwise print the hash of nothing.
ml_dsa_fingerprint() {
	openssl pkey -pubin -in "$1" -noout 2>/dev/null || {
		echo "$1 is not a public key" >&2
		return 1
	}
	openssl pkey -pubin -in "$1" -outform DER | openssl dgst -sha512 -r | cut -c1-128
}

# ml_dsa_key_id <public key PEM> prints the fingerprint's first 8 bytes, as 16
# uppercase hex digits.
ml_dsa_key_id() {
	_fp=$(ml_dsa_fingerprint "$1") || return
	printf '%s\n' "$_fp" | cut -c1-16 | tr a-f A-F
}

# ml_dsa_verify <public key PEM> <file> <signature> fails unless the signature
# is the key's over <file>.
ml_dsa_verify() {
	openssl pkeyutl -verify -rawin -pubin -inkey "$1" -in "$2" -sigfile "$3" >/dev/null
}

# ml_dsa_sign <private key file> <file> <public key PEM> signs <file> to
# <file>.sig. The private key's public half must be the given public key, and
# that key ML-DSA-87. It verifies the signature before it keeps it. The empty
# -passin makes an encrypted key fail rather than prompt.
ml_dsa_sign() {
	ml_dsa_require_ml_dsa_87 "$3" || return
	if ! _half=$(openssl pkey -in "$1" -passin pass: -pubout -outform DER 2>/dev/null | ml_dsa_hex) ||
		[ -z "$_half" ]; then
		echo "cannot read the private key $1" >&2
		return 1
	fi
	if [ "$_half" != "$(ml_dsa_der_hex "$3")" ]; then
		echo "the private key is not the one $3 names" >&2
		return 1
	fi
	if ! openssl pkeyutl -sign -rawin -inkey "$1" -passin pass: -in "$2" -out "$2.sig" ||
		! ml_dsa_verify "$3" "$2" "$2.sig"; then
		rm -f "$2.sig"
		echo "could not sign $2" >&2
		return 1
	fi
}
