#!/usr/bin/env bash
# Usage: CPU=<-cpu> COUNT=<-count> RACE=true|false STRESS_ID=<id> stress.sh cli|libs|cluster-api|desktop-sidecar
#
# Runs an area's tests under stress: -shuffle=on, COUNT repetitions and
# GOMAXPROCS set to CPU, one value, which the report records, with the race
# detector when RACE is true. KUBETAIL_REQUIRE_SANDBOX, when set, fails the
# sidecar's sandbox tests rather than skipping them. It writes
# go test's JSON to stress/stress.json, logs each package's result as it lands,
# so a run that dies before its report still shows which package was running,
# then has scripts/stress.go write the report report-stress.yml reads, named
# for STRESS_ID. A failing test fails the run after the report is written.
# Each stress-*.yml runs it, and its first line is the command that replays
# the run.
set -euo pipefail
cd "$(dirname "$0")/.."

test_env=""
case "${1:-}" in
  cli) dir=. pkgs=(./cli/... ./dashboard/...) ;;
  libs) dir=. pkgs=(./libs/go-common/...) ;;
  cluster-api) dir=. pkgs=(./cluster/api/...) ;;
  desktop-sidecar)
    dir=apps/desktop/sidecar pkgs=(./...)
    # The login shell's tests read SSH_AUTH_SOCK, as in scripts/test-go.sh.
    export SSH_AUTH_SOCK=""
    test_env="SSH_AUTH_SOCK= "
    ;;
  *)
    echo "usage: $0 cli|libs|cluster-api|desktop-sidecar" >&2
    exit 2
    ;;
esac
: "${CPU:?}" "${COUNT:?}" "${RACE:?}" "${STRESS_ID:?}"
# As scripts/stress.go reads them, so the report records the run go test
# made: CPU and COUNT positive numbers with no leading zero, RACE true or
# false. COUNT=0 would run nothing and pass.
for v in CPU COUNT; do
  case "${!v}" in
    0* | *[!0-9]*)
      echo "stress.sh: $v must be a positive number with no leading zero, not ${!v}" >&2
      exit 2
      ;;
  esac
done
case "$RACE" in
  true | false) ;;
  *)
    echo "stress.sh: RACE must be true or false, not $RACE" >&2
    exit 2
    ;;
esac

# Each value is quoted, so none is read as code: a dispatch input sets some.
vars=""
for v in CPU COUNT RACE STRESS_ID KUBETAIL_REQUIRE_SANDBOX; do
  if [ -n "${!v:-}" ]; then
    vars+="$v=$(printf %q "${!v}") "
  fi
done
echo "${vars}bash scripts/stress.sh $1"
# The report's commands set what the tests read, so a replay in a fresh
# shell runs them as here.
if [ -n "${KUBETAIL_REQUIRE_SANDBOX:-}" ]; then
  test_env+="KUBETAIL_REQUIRE_SANDBOX=$(printf %q "$KUBETAIL_REQUIRE_SANDBOX") "
fi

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
go run ./scripts/stress.go -cpu "$CPU" -count "$COUNT" -race="$RACE" -runner "$STRESS_ID" -env "${test_env% }" stress/stress.json
exit "$status"
