#!/bin/sh
# Bats runs each test under `set -e`, which ignores a command that starts
# with `!`. Such a line asserts something only while it is the test's last
# line, so write `run <command>` and check "$status" instead.
set -eu
cd "$(dirname "$0")/.."

# git grep exits 1 when nothing matches and above 1 when the scan fails.
status=0
git grep -nE '^[[:space:]]*!([[:space:]]|$)' -- '*.bats' >&2 || status=$?
case $status in
0)
  echo "A bats line that starts with ! asserts nothing unless it is the last line of its test. Use \`run <command>\` and check \"\$status\" instead." >&2
  exit 1
  ;;
1) ;;
*) exit "$status" ;;
esac
