# shellcheck shell=sh
# Sourced by check-go-fix.sh, vet-go.sh and staticcheck.sh, each of which sets
# root to the repo root. go_builds <module> prints the builds a module is
# checked under, one per line: GOOS, GOARCH, build tags and packages, with -
# for the host's GOARCH and for no tag. A file that only one build compiles is
# checked in that build alone.
#
# The workspace's modules differ between Linux and Windows. The desktop's
# Local-Server ships for macOS, Linux and Windows, on two Linux architectures
# (seccomp_linux_<arch>.go), and keeps code behind the debug tag, the live
# checks' tags and the logs measurements' tag. The live tags are not
# exclusive, so one build checks both.
# Local-Server is checked whole on linux/amd64 alone: each other build checks
# only the packages whose files differ from that build's, since the others
# compile the same in both. macOS gets a debug build of its own, with cgo on
# as in a dev build, since its keyring differs under the tag.
#
# With GO_BUILDS=host, as make sets it, each build runs for this platform
# instead, once per set of tags, and a build of some packages is dropped when
# a build with its tags checks ./...: CI checks the other platforms.
go_builds() {
	builds=$(all_go_builds "$1") || return
	if [ "${GO_BUILDS:-}" = host ]; then
		echo "$builds" | awk -v goos="$(go env GOOS)" '
			{ $1 = goos; $2 = "-" }
			$4 == "./..." { whole[$3] = 1 }
			!($3 in whole && $4 != "./...") && !seen[$0]++'
	else
		echo "$builds"
	fi
}

all_go_builds() {
	case "$1" in
	local-server)
		# shellcheck disable=SC2154 # root is the caller's
		debug=$(tagged_packages "$root/$1" linux debug) || return
		darwin_debug=$(CGO_ENABLED=1 tagged_packages "$root/$1" darwin debug) || return
		echo "linux amd64 - ./..."
		for platform in linux/arm64 darwin/arm64 windows/amd64; do
			pkgs=$(platform_packages "$root/$1" "${platform%/*}" "${platform#*/}") || return
			# shellcheck disable=SC2086 # packages split on spaces
			[ -z "$pkgs" ] || echo "${platform%/*} ${platform#*/} -" $pkgs
		done
		# shellcheck disable=SC2086 # packages split on spaces
		[ -z "$debug" ] || echo "linux - debug" $debug
		# shellcheck disable=SC2086 # packages split on spaces
		[ -z "$darwin_debug" ] || echo "darwin arm64 debug" $darwin_debug
		echo "linux - livecache,liveswitch ./internal/agent/catalog"
		echo "linux - measure ./internal/services/logs"
		;;
	*)
		echo "linux - - ./..."
		echo "windows - - ./..."
		;;
	esac
}

# Each package's files, cgo's and tests included, as differing_packages reads
# them.
package_files='{{.ImportPath}} {{.GoFiles}} {{.CgoFiles}} {{.TestGoFiles}} {{.XTestGoFiles}}'

# tagged_packages <dir> <goos> <tags> prints the import path of each package
# of the module in dir whose files differ on goos under the tags.
tagged_packages() {
	untagged=$(GOOS=$2 go -C "$1" list -f "$package_files" ./...) || return
	tagged=$(GOOS=$2 go -C "$1" list -tags "$3" -f "$package_files" ./...) || return
	differing_packages "$untagged" "$tagged"
}

# platform_packages <dir> <goos> <goarch> prints the import path of each
# package of the module in dir whose files differ on goos and goarch from
# linux/amd64, a package only goos and goarch build included.
platform_packages() {
	base=$(GOOS=linux GOARCH=amd64 go -C "$1" list -f "$package_files" ./...) || return
	other=$(GOOS=$2 GOARCH=$3 go -C "$1" list -f "$package_files" ./...) || return
	differing_packages "$base" "$other"
}

# differing_packages <base> <list> prints the import path of each package in
# list, a package_files list, whose line base lacks. A package base alone
# builds is left out: the other build has no files to check in it.
differing_packages() {
	echo "$2" | BASE=$1 awk '
		BEGIN { n = split(ENVIRON["BASE"], lines, "\n"); for (i = 1; i <= n; i++) base[lines[i]] = 1 }
		NF && !($0 in base) { print $1 }' | sort -u
}
