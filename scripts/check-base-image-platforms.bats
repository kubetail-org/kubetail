#!/usr/bin/env bats

# Fakes docker: `imagetools inspect --raw` prints the index in $INDEXES named for
# the image's digest, and fails for one that is not there.
setup() {
  script="$(dirname "$BATS_TEST_FILENAME")/check-base-image-platforms.sh"
  export INDEXES="$BATS_TEST_TMPDIR/indexes"
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin" "$INDEXES"
  cat >"$bin/docker" <<'EOF'
#!/usr/bin/env bash
[ "$1 $2 $3 $4" = "buildx imagetools inspect --raw" ] || exit 64
cat "$INDEXES/${5##*:}"
EOF
  chmod +x "$bin/docker"
  PATH="$bin:$PATH"

  index aaa amd64 arm64 riscv64
  index bbb amd64 arm64
  dockerfile="$BATS_TEST_TMPDIR/Dockerfile"
  cat >"$dockerfile" <<'EOF'
FROM golang:1.0.0@sha256:aaa AS builder
FROM scratch AS final
COPY --from=builder /bin/app /app
FROM alpine:3.0@sha256:aaa AS final-alpine
EOF
}

# index <digest> <arch>...: the image's index, with an attestation as buildx adds.
index() {
  local digest="$1" arch manifests='{"platform": {"os": "unknown", "architecture": "unknown"}}'
  shift
  for arch in "$@"; do
    manifests+=", {\"platform\": {\"os\": \"linux\", \"architecture\": \"$arch\"}}"
  done
  echo "{\"manifests\": [$manifests]}" >"$INDEXES/$digest"
}

@test "images with every platform pass" {
  run bash "$script" "$dockerfile" linux/amd64 linux/riscv64
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "a pinned digest with no build for a platform fails, naming both" {
  sed -i.bak 's/golang:1.0.0@sha256:aaa/golang:1.0.0@sha256:bbb/' "$dockerfile"
  run bash "$script" "$dockerfile" linux/riscv64
  [ "$status" -eq 1 ]
  [[ "$output" == *"golang:1.0.0@sha256:bbb has no linux/riscv64"* ]]
  [[ "$output" == *"pin the tag's current digest"* ]]
}

@test "an image behind a flag, and one a COPY pulls, are checked" {
  printf 'FROM --platform=$BUILDPLATFORM golang:1@sha256:bbb AS builder\nCOPY --from=probe:1@sha256:bbb /a /b\n' >"$dockerfile"
  run bash "$script" "$dockerfile" linux/riscv64
  [ "$status" -eq 1 ]
  [[ "$output" == *"golang:1@sha256:bbb has no linux/riscv64"* ]]
  [[ "$output" == *"probe:1@sha256:bbb has no linux/riscv64"* ]]
}

@test "an image with one platform and no index fails" {
  echo '{"config": {}}' >"$INDEXES/aaa"
  run bash "$script" "$dockerfile" linux/amd64
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no linux/amd64"* ]]
}

@test "an image that cannot be read fails" {
  rm "$INDEXES/aaa"
  run bash "$script" "$dockerfile" linux/amd64
  [ "$status" -ne 0 ]
}

@test "a Dockerfile that pulls no pinned image fails" {
  printf 'FROM scratch\n' >"$dockerfile"
  run bash "$script" "$dockerfile" linux/amd64
  [ "$status" -eq 1 ]
  [[ "$output" == *"pulls no image pinned by digest"* ]]
}

@test "a missing platform is a usage error" {
  run bash "$script" "$dockerfile"
  [ "$status" -eq 2 ]
}
