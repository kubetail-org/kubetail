# shellcheck shell=sh
# Sourced by write-release-checksums.sh, verify-release-checksums.sh and
# sign-updater-manifest.sh: the statement the release key signs for each
# checksum list. It names the tag, so an older release's files cannot pass for
# a newer one's, and the list, so one list's signature cannot pass for the
# other's.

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
