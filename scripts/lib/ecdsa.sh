# shellcheck shell=sh
# Sourced by every script that signs or verifies with an ECDSA P-384 key:
# check-release-keys.sh, sign-release.sh, write-release-checksums.sh,
# verify-release-checksums.sh, check-update-keys.sh and
# sign-update-manifest.sh. Each key is checked by its DER
# SubjectPublicKeyInfo, which names the curve: `openssl pkeyutl` takes the
# curve from the key, so a matching key pair on another curve would otherwise
# sign and verify. A signature is over the message's SHA-384, DER-encoded.

# The DER SubjectPublicKeyInfo of every P-384 public key starts with these
# bytes, which name id-ecPublicKey and secp384r1 (OID 1.3.132.0.34), and is 120
# bytes long. The last byte, 04, marks an uncompressed point: Go's crypto/x509
# reads no other form, and one key in two forms would compare as two.
ECDSA_P384_SPKI_PREFIX=3076301006072a8648ce3d020106052b8104002203620004
ECDSA_P384_SPKI_LENGTH=120

# ecdsa_der_hex <public key PEM> prints the key's DER SubjectPublicKeyInfo as
# lowercase hex, on one line.
ecdsa_der_hex() {
	openssl pkey -pubin -in "$1" -outform DER | od -An -v -tx1 | tr -d ' \n'
}

# ecdsa_require_p384 <public key PEM> fails unless the key is ECDSA P-384.
ecdsa_require_p384() {
	_hex=$(ecdsa_der_hex "$1" 2>/dev/null)
	case "$_hex" in
	"$ECDSA_P384_SPKI_PREFIX"*)
		[ "${#_hex}" -eq $((ECDSA_P384_SPKI_LENGTH * 2)) ] && return
		;;
	esac
	echo "$1 is not an ECDSA P-384 key" >&2
	return 1
}

# ecdsa_verify <public key PEM> <file> <signature> fails unless the signature
# is the key's over <file>.
ecdsa_verify() {
	openssl pkeyutl -verify -rawin -digest sha384 -pubin -inkey "$1" -in "$2" -sigfile "$3" >/dev/null
}

# ecdsa_sign <private key file> <file> <public key PEM> signs <file> to
# <file>.p384.sig. The private key's public half must be the given public key,
# and that key P-384. It verifies the signature before it keeps it. The empty
# -passin makes an encrypted key fail rather than prompt.
ecdsa_sign() {
	ecdsa_require_p384 "$3" || return
	if ! _half=$(openssl pkey -in "$1" -passin pass: -pubout -outform DER 2>/dev/null | od -An -v -tx1 | tr -d ' \n') ||
		[ -z "$_half" ]; then
		echo "cannot read the private key $1" >&2
		return 1
	fi
	if [ "$_half" != "$(ecdsa_der_hex "$3")" ]; then
		echo "the private key is not the one $3 names" >&2
		return 1
	fi
	if ! openssl pkeyutl -sign -rawin -digest sha384 -inkey "$1" -passin pass: -in "$2" -out "$2.p384.sig" ||
		! ecdsa_verify "$3" "$2" "$2.p384.sig"; then
		rm -f "$2.p384.sig"
		echo "could not sign $2" >&2
		return 1
	fi
}
