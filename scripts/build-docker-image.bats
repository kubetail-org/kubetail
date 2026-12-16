#!/usr/bin/env bats

# Fakes docker. Each call appends its arguments to $CALLS, and `run` exits
# with $RUN_STATUS.
setup() {
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  export CALLS="$BATS_TEST_TMPDIR/calls"
  : >"$CALLS"
  cat >"$bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$CALLS"
case "$*" in
  "run "*) exit "${RUN_STATUS:-0}" ;;
esac
EOF
  chmod +x "$bin/docker"
  root="$(cd "$(dirname "$BATS_TEST_FILENAME")/.." && pwd)"
}

image() {
  PATH="$bin:$PATH" run bash "$root/scripts/build-docker-image.sh" "$@"
}

@test "builds each target with an SBOM, then loads and starts it" {
  image cli
  [ "$status" -eq 0 ]
  for target in final final-alpine; do
    grep -qE "^buildx build --file $root/cli/Dockerfile --target $target --sbom=true --output type=oci,dest=[^ ]+/$target,tar=false $root\$" "$CALLS"
    grep -qxF "buildx build --file $root/cli/Dockerfile --target $target --provenance=false --load --tag kubetail-cli:$target $root" "$CALLS"
    grep -qxF "run --rm kubetail-cli:$target --help" "$CALLS"
  done
}

@test "passes VERSION when it is set" {
  VERSION=0.0.0-gabc image cli
  [ "$status" -eq 0 ]
  [ "$(grep -c -- '--build-arg VERSION=0.0.0-gabc' "$CALLS")" -eq 4 ]
}

@test "finds each cluster component's Dockerfile in its folder" {
  image cluster-api
  [ "$status" -eq 0 ]
  grep -qF -- "--file $root/cluster/api/Dockerfile" "$CALLS"
  image cluster-agent
  grep -qF -- "--file $root/cluster/agent/Dockerfile" "$CALLS"
  image dashboard
  grep -qF -- "--file $root/dashboard/Dockerfile" "$CALLS"
  run grep -qF -- --build-arg "$CALLS"
  [ "$status" -eq 1 ]
}

@test "fails on an unknown component" {
  image server
  [ "$status" -eq 1 ]
  [[ "$output" == *"unknown component: server"* ]]
  [ ! -s "$CALLS" ]
}

@test "fails when an image does not start" {
  RUN_STATUS=1 image cli
  [ "$status" -eq 1 ]
  [ "$(grep -c '^run ' "$CALLS")" -eq 1 ]
}

@test "a missing argument prints the usage" {
  image
  [ "$status" -eq 2 ]
  image cli extra
  [ "$status" -eq 2 ]
}
