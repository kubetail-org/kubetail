#!/usr/bin/env bash
# Usage: print-replay.sh <command> <variable>...
#
# Prints the make command that replays a run: <command>, then each variable
# that is set, as VAR=value with the value quoted by printf %q, so none is
# read as code when pasted. make test-e2e FULL=1 prints its first line with
# it.
set -euo pipefail

if [ $# -lt 1 ]; then
  echo "usage: $0 <command> <variable>..." >&2
  exit 2
fi
line=$1
shift
for v in "$@"; do
  if [ -n "${!v:-}" ]; then
    line+=" $v=$(printf %q "${!v}")"
  fi
done
echo "$line"
