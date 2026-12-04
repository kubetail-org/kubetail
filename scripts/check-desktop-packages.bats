#!/usr/bin/env bats

# Fakes gh and sleep. In $STATE, packages.json lists packages.yml's runs,
# jobs-<id>.json a run's jobs and dispatched.json packages-desktop.yml's
# dispatched runs; a listing applies its --jq filter to the file, or to none
# when it is missing. A dispatch appends its arguments to $STATE/dispatches
# and runs $STATE/on-dispatch. Each sleep runs $STATE/on-sleep-<n>, and the
# tenth fails, so a test that never settles ends.
setup() {
  bin="$BATS_TEST_TMPDIR/bin"
  export STATE="$BATS_TEST_TMPDIR/state"
  mkdir -p "$bin" "$STATE"
  export GITHUB_REPOSITORY=org/repo
  export POLL_SECONDS=0
  cat >"$bin/gh" <<'EOF'
#!/usr/bin/env bash
if [ "$1" = workflow ]; then
  echo "$*" >>"$STATE/dispatches"
  [ ! -f "$STATE/on-dispatch" ] || bash "$STATE/on-dispatch"
  exit 0
fi
shift
[ "$1" != --paginate ] || shift
case "$1" in
  */workflows/packages.yml/runs*) file="$STATE/packages.json" empty='{"workflow_runs": []}' ;;
  */workflows/packages-desktop.yml/runs*) file="$STATE/dispatched.json" empty='{"workflow_runs": []}' ;;
  */runs/*/jobs*) id="${1#*/runs/}" file="$STATE/jobs-${id%%/*}.json" empty='{"jobs": []}' ;;
esac
[ -f "$file" ] || { echo "$empty" >"$file"; }
jq -br "$3" "$file"
EOF
  cat >"$bin/sleep" <<'EOF'
#!/usr/bin/env bash
n=$(($(cat "$STATE/sleeps" 2>/dev/null || echo 0) + 1))
echo "$n" >"$STATE/sleeps"
[ "$n" -lt 10 ] || exit 1
[ ! -f "$STATE/on-sleep-$n" ] || bash "$STATE/on-sleep-$n"
EOF
  chmod +x "$bin/gh" "$bin/sleep"
}

check() {
  PATH="$bin:$PATH" run bash "$(dirname "$BATS_TEST_FILENAME")/check-desktop-packages.sh" \
    abc123 desktop/v1.2.3
}

# runs <file> <id> <status> [<conclusion>]…: one run per triple.
runs() {
  local file=$1 out=()
  shift
  while [ $# -gt 0 ]; do
    out+=("{\"id\": $1, \"status\": \"$2\", \"conclusion\": \"$3\"}")
    shift 3
  done
  (IFS=,; echo "{\"workflow_runs\": [${out[*]}]}") >"$STATE/$file"
}

# jobs <id> <name> <status> <conclusion>…: the jobs of run <id>.
jobs() {
  local id=$1 out=()
  shift
  while [ $# -gt 0 ]; do
    out+=("{\"name\": \"$1\", \"status\": \"$2\", \"conclusion\": \"$3\"}")
    shift 3
  done
  (IFS=,; echo "{\"jobs\": [${out[*]}]}") >"$STATE/jobs-$id.json"
}

passing_desktop_jobs() {
  jobs "$1" \
    "desktop / Plan" completed success \
    "desktop / Build (linux, amd64)" completed success \
    "desktop / Report · Failures" completed skipped
}

@test "passes on a packages.yml run whose desktop jobs succeeded" {
  runs packages.json 1 completed success
  passing_desktop_jobs 1
  check
  [ "$status" -eq 0 ]
  [[ "$output" == *"passed on abc123"* ]]
  [ ! -f "$STATE/dispatches" ]
}

@test "judges a packages.yml run by its desktop jobs alone" {
  runs packages.json 1 completed failure
  jobs 1 \
    "desktop / Plan" completed success \
    "desktop / Build (linux, amd64)" completed success \
    "cli / Build (linux, amd64)" completed failure
  check
  [ "$status" -eq 0 ]
}

@test "fails on a packages.yml run whose desktop job failed" {
  runs packages.json 1 completed failure
  jobs 1 \
    "desktop / Plan" completed success \
    "desktop / Build (linux, amd64)" completed failure \
    "desktop / Report · Failures" completed success
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"failed on abc123"* ]]
  [ ! -f "$STATE/dispatches" ]
}

@test "passes on a dispatched packages-desktop.yml run that succeeded" {
  runs dispatched.json 7 completed success
  check
  [ "$status" -eq 0 ]
  [ ! -f "$STATE/dispatches" ]
}

@test "a passing run outweighs a failed one" {
  runs packages.json 1 completed failure
  jobs 1 "desktop / Build (linux, amd64)" completed failure
  runs dispatched.json 7 completed success
  check
  [ "$status" -eq 0 ]
}

@test "waits for a packages.yml run in progress" {
  runs packages.json 1 in_progress ""
  jobs 1 "desktop / Plan" completed success "desktop / Build (linux, amd64)" in_progress ""
  cat >"$STATE/on-sleep-2" <<EOF
$(declare -f runs jobs passing_desktop_jobs)
runs packages.json 1 completed success
passing_desktop_jobs 1
EOF
  check
  [ "$status" -eq 0 ]
  [ "$(cat "$STATE/sleeps")" = 2 ]
  [ ! -f "$STATE/dispatches" ]
}

@test "dispatches on the tag when the commit's run was replaced, and waits for it" {
  runs packages.json 1 completed cancelled
  cat >"$STATE/on-sleep-2" <<EOF
$(declare -f runs)
runs dispatched.json 7 in_progress ""
EOF
  cat >"$STATE/on-sleep-3" <<EOF
$(declare -f runs)
runs dispatched.json 7 completed success
EOF
  check
  [ "$status" -eq 0 ]
  [ "$(cat "$STATE/dispatches")" = "workflow run packages-desktop.yml --repo org/repo --ref desktop/v1.2.3" ]
  [ "$(cat "$STATE/sleeps")" = 3 ]
}

@test "fails when the dispatched run fails" {
  cat >"$STATE/on-dispatch" <<EOF
$(declare -f runs)
runs dispatched.json 7 completed failure
EOF
  check
  [ "$status" -eq 1 ]
  [ "$(wc -l <"$STATE/dispatches")" -eq 1 ]
}

@test "dispatches once" {
  check
  [ "$status" -ne 0 ]
  [ "$(wc -l <"$STATE/dispatches")" -eq 1 ]
}
