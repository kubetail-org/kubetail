#!/usr/bin/env bash
# Usage: CPU=<-cpu> COUNT=<-count> RACE=true|false STRESS_ID=<id> stress.sh cli|libs|cluster-api|local-server
#
# Runs an area's tests under stress: -shuffle=on, COUNT repetitions and
# GOMAXPROCS set to CPU, one value, which the report records, with the race
# detector when RACE is true. PKG, when set, names the packages to run in
# place of the area's: ./ patterns relative to the area's module, separated by
# spaces. KUBETAIL_REQUIRE_SANDBOX, when set, fails the Local-Server's sandbox
# tests rather than skipping them. KUBETAIL_SEED_FACTOR, when set, multiplies
# the seeds of the Local-Server's seeded tests (testutil.Seeds). It writes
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
  local-server)
    dir=local-server pkgs=(./...)
    # The login shell's tests read SSH_AUTH_SOCK, as in scripts/test-go.sh.
    export SSH_AUTH_SOCK=""
    test_env="SSH_AUTH_SOCK= "
    ;;
  *)
    echo "usage: $0 cli|libs|cluster-api|local-server" >&2
    exit 2
    ;;
esac
: "${CPU:?}" "${COUNT:?}" "${RACE:?}" "${STRESS_ID:?}"
# As scripts/stress.go reads them, so the report records the run go test
# made: CPU and COUNT positive numbers with no leading zero, RACE true or
# false. COUNT=0 would run nothing and pass. A seed factor the tests reject
# would fail every seeded test, and file an issue for each.
for v in CPU COUNT ${KUBETAIL_SEED_FACTOR:+KUBETAIL_SEED_FACTOR}; do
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
# A pattern is a path, so none is read as one of go test's flags.
if [ -n "${PKG:-}" ]; then
  read -ra pkgs <<<"$PKG"
  for pkg in "${pkgs[@]}"; do
    case "$pkg" in
      ./*) ;;
      *)
        echo "stress.sh: PKG must name packages as ./ patterns, not $pkg" >&2
        exit 2
        ;;
    esac
  done
fi

# Each value is quoted, so none is read as code: a dispatch input sets some.
vars=""
for v in CPU COUNT RACE STRESS_ID PKG KUBETAIL_REQUIRE_SANDBOX KUBETAIL_SEED_FACTOR; do
  if [ -n "${!v:-}" ]; then
    vars+="$v=$(printf %q "${!v}") "
  fi
done
echo "${vars}bash scripts/stress.sh $1"
# The report's commands set what the tests read, so a replay in a fresh
# shell runs them as here.
for v in KUBETAIL_REQUIRE_SANDBOX KUBETAIL_SEED_FACTOR; do
  if [ -n "${!v:-}" ]; then
    test_env+="$v=$(printf %q "${!v}") "
  fi
done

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
