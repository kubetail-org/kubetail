#!/usr/bin/env bats

# Fakes gh, docker and cosign. Each call appends its arguments to $CALLS.
# `gh api` prints $TAGS; `imagetools inspect --format` prints sha256:<variant>
# for a tag, or sha256:drift for the reference in $DRIFT; `--raw` prints
# $INDEX. cosign exits with $COSIGN_STATUS, `gh attestation` with
# $ATTEST_STATUS.
setup() {
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  export CALLS="$BATS_TEST_TMPDIR/calls"
  export TAGS='cli/v0.9.0
dashboard/v0.9.0
dashboard/v0.10.0
dashboard/v0.11.0-rc.1
dashboard/v0.2.10
desktop/v1.0.0'
  export INDEX='{"manifests": [
    {"platform": {"os": "linux", "architecture": "arm64"}},
    {"platform": {"os": "linux", "architecture": "amd64"}},
    {"platform": {"os": "unknown", "architecture": "unknown"}}]}'
  : >"$CALLS"
  cat >"$bin/gh" <<'EOF'
#!/usr/bin/env bash
echo "gh $*" >>"$CALLS"
case "$1" in
  api) echo "$TAGS" ;;
  attestation) exit "${ATTEST_STATUS:-0}" ;;
esac
EOF
  cat >"$bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "docker $*" >>"$CALLS"
case "$*" in
  "buildx imagetools inspect --raw "*) echo "$INDEX" ;;
  "buildx imagetools inspect "*)
    if [ "$4" = "${DRIFT:-}" ]; then
      printf 'sha256:drift'
    elif [[ "$4" == *-alpine ]]; then
      printf 'sha256:alpine'
    else
      printf 'sha256:final'
    fi
    ;;
esac
EOF
  cat >"$bin/cosign" <<'EOF'
#!/usr/bin/env bash
echo "cosign $*" >>"$CALLS"
exit "${COSIGN_STATUS:-0}"
EOF
  chmod +x "$bin/gh" "$bin/docker" "$bin/cosign"
}

check() {
  PATH="$bin:$PATH" run bash "$(dirname "$BATS_TEST_FILENAME")/check-docker-image.sh" "$@"
}

@test "checks the latest final release and prints its version" {
  check dashboard
  [ "$status" -eq 0 ]
  [ "${lines[${#lines[@]} - 1]}" = 0.10.0 ]
  for tag in 0.10.0 latest 0.10.0-alpine latest-alpine; do
    grep -qxF "docker buildx imagetools inspect docker.io/kubetail/kubetail-dashboard:$tag --format {{.Manifest.Digest}}" "$CALLS"
    grep -qxF "docker buildx imagetools inspect ghcr.io/kubetail-org/kubetail-dashboard:$tag --format {{.Manifest.Digest}}" "$CALLS"
  done
}

@test "pulls, starts and verifies the index from each registry" {
  check dashboard
  [ "$status" -eq 0 ]
  for ref in docker.io/kubetail/kubetail-dashboard@sha256:final ghcr.io/kubetail-org/kubetail-dashboard@sha256:alpine; do
    grep -qxF "docker run --rm --pull always $ref --help" "$CALLS"
    grep -qxF "cosign verify $ref --certificate-identity https://github.com/kubetail-org/kubetail/.github/workflows/release-docker.yml@refs/tags/dashboard/v0.10.0 --certificate-oidc-issuer https://token.actions.githubusercontent.com" "$CALLS"
    grep -qxF "gh attestation verify oci://$ref -R kubetail-org/kubetail --source-ref refs/tags/dashboard/v0.10.0 --signer-workflow kubetail-org/kubetail/.github/workflows/release-docker.yml" "$CALLS"
  done
}

@test "fails when no final release exists" {
  TAGS='dashboard/v1.0.0-rc.1' check dashboard
  [ "$status" -eq 1 ]
  [[ "$output" == *"no final release tag for dashboard"* ]]
}

@test "fails when a tag names another index" {
  DRIFT=ghcr.io/kubetail-org/kubetail-dashboard:latest-alpine check dashboard
  [ "$status" -eq 1 ]
  [[ "$output" == *"ghcr.io/kubetail-org/kubetail-dashboard:latest-alpine is sha256:drift, not sha256:alpine"* ]]
}

@test "fails when the index misses an arch" {
  INDEX='{"manifests": [{"platform": {"os": "linux", "architecture": "amd64"}}]}' check dashboard
  [ "$status" -eq 1 ]
  [[ "$output" == *"holds linux/{amd64}, not linux/{amd64 arm64}"* ]]
}

@test "fails when the signature does not verify" {
  COSIGN_STATUS=1 check dashboard
  [ "$status" -eq 1 ]
  run grep -q "gh attestation" "$CALLS"
  [ "$status" -ne 0 ]
}

@test "fails when the attestation does not verify" {
  ATTEST_STATUS=1 check dashboard
  [ "$status" -eq 1 ]
  [[ "$output" != *": ok"* ]]
}
