#!/usr/bin/env bash
# Usage: CPU=<-cpu> COUNT=<-count> RACE=true|false STRESS_ID=<id> stress.sh cli|libs|cluster-api|desktop-sidecar
#
# Runs an area's tests under stress: -shuffle=on, COUNT repetitions and the
# GOMAXPROCS values in CPU, with the race detector when RACE is true. It writes
# go test's JSON to stress/stress.json, logs each package's result as it lands,
# so a run that dies before its report still shows which package was running,
# then has scripts/stress.go write the report report-stress.yml reads, named
# for STRESS_ID. A failing test fails the run after the report is written.
# Each stress-*.yml runs it, and its first line is the command that replays
# the run.
set -euo pipefail
cd "$(dirname "$0")/.."

case "${1:-}" in
  cli) dir=. pkgs=(./cli/... ./dashboard/...) ;;
  libs) dir=. pkgs=(./libs/go-common/...) ;;
  cluster-api) dir=. pkgs=(./cluster/api/...) ;;
  desktop-sidecar)
    dir=apps/desktop/sidecar pkgs=(./...)
    # The login shell's tests read SSH_AUTH_SOCK, as in scripts/go-test.sh.
    export SSH_AUTH_SOCK=""
    ;;
  *)
    echo "usage: $0 cli|libs|cluster-api|desktop-sidecar" >&2
    exit 2
    ;;
esac
: "${CPU:?}" "${COUNT:?}" "${RACE:?}" "${STRESS_ID:?}"
# Each value is quoted, so none is read as code: a dispatch input sets some.
printf 'CPU=%q COUNT=%q RACE=%q STRESS_ID=%q bash scripts/stress.sh %s\n' "$CPU" "$COUNT" "$RACE" "$STRESS_ID" "$1"

race_flag=""
if [ "$RACE" = true ]; then
  race_flag=-race
fi
mkdir -p stress
status=0
# -timeout sits under the job's timeout-minutes, so a hang fails the test
# binary with a goroutine dump rather than the runner killing the job.
# shellcheck disable=SC2086 # an empty race_flag is no argument
go -C "$dir" test $race_flag -cpu "$CPU" -shuffle=on -count="$COUNT" -timeout 90m -json "${pkgs[@]}" |
  tee stress/stress.json |
  jq -rR --unbuffered 'fromjson? | select(.Test == null and (.Action == "pass" or .Action == "fail"))
    | "\(.Action) \(.Package) \(.Elapsed)s"' ||
  status=$?
go run ./scripts/stress.go -cpu "$CPU" -count "$COUNT" -race="$RACE" -runner "$STRESS_ID" stress/stress.json
exit "$status"
