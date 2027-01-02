#!/usr/bin/env bash
# Usage: CPU=<-cpu> COUNT=<-count> RACE=true|false STRESS_ID=<id> stress.sh cli|libs|cluster-api|local-server
#
# Runs an area's tests under stress: -shuffle=on, COUNT repetitions and
# GOMAXPROCS set to CPU, one value, which the report records, with the race
# detector when RACE is true. PKG, when set, names the packages to run in
# place of the area's: ./ patterns relative to the area's module, separated by
# whitespace. RUN, when set, is the go test -run pattern that picks the tests
# to run. KUBETAIL_REQUIRE_SANDBOX, when set, fails the Local-Server's sandbox
# tests rather than skipping them. KUBETAIL_SEED_FACTOR, when set, multiplies
# the seeds of the Local-Server's seeded tests (testutil.Seeds), at most 1000
# times. It writes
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
# A factor past 1000 would run for days, and past an int's reach the tests
# refuse it.
if [ -n "${KUBETAIL_SEED_FACTOR:-}" ] && { [ "${#KUBETAIL_SEED_FACTOR}" -gt 4 ] || [ "$KUBETAIL_SEED_FACTOR" -gt 1000 ]; }; then
  echo "stress.sh: KUBETAIL_SEED_FACTOR must be at most 1000, not $KUBETAIL_SEED_FACTOR" >&2
  exit 2
fi
# A pattern is a path, so none is read as one of go test's flags. Every line
# is read, so the run is every package PKG names.
if [ -n "${PKG:-}" ]; then
  read -ra pkgs -d '' <<<"$PKG" || true
  if [ "${#pkgs[@]}" -eq 0 ]; then
    echo "stress.sh: PKG must name at least one package" >&2
    exit 2
  fi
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
# Each package's test binary checks the pattern, so one it rejects would fail
# every package, an issue apiece.
if [ -n "${RUN:-}" ]; then
  go run ./scripts/stress.go -check -run "$RUN" || exit 2
fi

# Each value is quoted, so none is read as code: a dispatch input sets some.
vars=""
for v in CPU COUNT RACE STRESS_ID PKG RUN KUBETAIL_REQUIRE_SANDBOX KUBETAIL_SEED_FACTOR; do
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
go -C "$dir" test $race_flag -cpu "$CPU" -shuffle=on -count="$COUNT" ${RUN:+-run "$RUN"} -timeout 90m -json "${pkgs[@]}" |
  tee stress/stress.json |
  jq -rR --unbuffered 'fromjson? | select(.Test == null and (.Action == "pass" or .Action == "fail"))
    | "\(.Action) \(.Package) \(.Elapsed)s"' ||
  status=$?
go run ./scripts/stress.go -cpu "$CPU" -count "$COUNT" -race="$RACE" ${RUN:+-run "$RUN"} -runner "$STRESS_ID" -env "${test_env% }" stress/stress.json
exit "$status"
