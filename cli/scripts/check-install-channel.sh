#!/bin/sh
# Checks that `<command> version` names <channel> as the install channel.
# check-builds-cli.yml runs it on each channel's package built from main, and
# check-channels-cli.yml on what each channel published.
#
# With --since <version>, a binary older than <version> predates the version
# command: it passes, and says the check was skipped. So does every binary
# while <version> is empty, before the first final with the command exists.
#
# POSIX sh, for the containers the checks run in.
#
# Usage: cli/scripts/check-install-channel.sh [--since <version>] <channel> <command>...
#   <command> runs the CLI: kubetail, kubectl kubetail, docker run --rm <image>.
set -eu

usage="usage: check-install-channel.sh [--since <version>] <channel> <command>..."
since_given=false
since=
if [ "${1:-}" = --since ]; then
  [ $# -ge 2 ] || {
    echo "$usage" >&2
    exit 2
  }
  since_given=true
  since="$2"
  shift 2
fi
[ $# -ge 2 ] || {
  echo "$usage" >&2
  exit 2
}
channel="$1"
shift

# older <a> <b>: whether release <a> comes before <b>, by MAJOR.MINOR.PATCH,
# then a prerelease before its final. Build metadata (+...) is ignored.
older() {
  awk -v a="$1" -v b="$2" 'BEGIN {
    sub(/\+.*/, "", a)
    sub(/\+.*/, "", b)
    split(a, x, /[.-]/)
    split(b, y, /[.-]/)
    for (i = 1; i <= 3; i++) {
      if (x[i] + 0 != y[i] + 0) exit !(x[i] + 0 < y[i] + 0)
    }
    exit !(index(a, "-") && !index(b, "-"))
  }'
}

if [ "$since_given" = true ]; then
  if [ -z "$since" ]; then
    echo "::notice::skipped the install channel check: no final has the version command yet"
    exit 0
  fi
  # `kubetail version 0.13.0`
  out="$("$@" --version 2>&1)" || {
    printf '%s\n' "$out"
    echo "::error::\`--version\` failed"
    exit 1
  }
  # Only a release known to be older skips the check: exactly one line must
  # be the CLI's, as kubetail or as a kubectl plugin.
  lines="$(printf '%s\n' "$out" | grep -E '^(kubectl )?kubetail version v?[0-9]+\.[0-9]+\.[0-9]+([-+][^ ]*)?$' || true)"
  if [ -z "$lines" ] || [ "$(printf '%s\n' "$lines" | wc -l)" -ne 1 ]; then
    printf '%s\n' "$out"
    echo "::error::could not read the installed kubetail version"
    exit 1
  fi
  installed="${lines##* version }"
  installed="${installed#v}"
  if older "$installed" "$since"; then
    echo "::notice::skipped the install channel check: $installed predates the version command, first in $since"
    exit 0
  fi
fi

# The CLI prints a fatal error to stdout, so show it on failure.
out="$("$@" version 2>&1)" || {
  printf '%s\n' "$out"
  echo "::error::\`version\` failed: the binary has no version command, or could not tell its channel"
  exit 1
}
printf '%s\n' "$out"
actual="$(printf '%s\n' "$out" | sed -n 's/^Install channel: //p')"
if [ "$actual" != "$channel" ]; then
  echo "::error::expected install channel \"$channel\" but got \"$actual\""
  exit 1
fi
