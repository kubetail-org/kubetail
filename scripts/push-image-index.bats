#!/usr/bin/env bats

# A stub oras: `manifest push` stores the file's bytes, and `manifest fetch`
# prints them, or $SERVED when it is set, as a registry that stored other
# bytes would.
setup() {
  dir=$BATS_TEST_TMPDIR
  bin="$dir/bin"
  mkdir -p "$bin"
  cat >"$bin/oras" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
echo "$*" >>"$STUB_DIR/calls"
case "$1 $2" in
"manifest push") cp "$4" "$STUB_DIR/stored" ;;
"manifest fetch") cat "${SERVED:-$STUB_DIR/stored}" ;;
*) exit 64 ;;
esac
STUB
  chmod +x "$bin/oras"
  export STUB_DIR=$dir
  printf '{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[]}\n' >"$dir/index.json"
  want=sha256:$(openssl dgst -sha256 -r <"$dir/index.json" | cut -d' ' -f1)
}

push() {
  PATH="$bin:$PATH" run bash "$(dirname "$BATS_TEST_FILENAME")/push-image-index.sh" "$@"
}

@test "push_image_index_prints_the_digest_of_the_bytes_the_registry_serves" {
  push ghcr.io/kubetail-org/x:1.0.0 "$dir/index.json"
  [ "$status" -eq 0 ]
  [ "${lines[${#lines[@]} - 1]}" = "$want" ]
  grep -qx "manifest push ghcr.io/kubetail-org/x:1.0.0 $dir/index.json" "$dir/calls"
  grep -qx "manifest fetch ghcr.io/kubetail-org/x@$want" "$dir/calls"
}

@test "push_image_index_refuses_a_registry_that_serves_other_bytes" {
  printf '{"schemaVersion":2}\n' >"$dir/other.json"
  SERVED="$dir/other.json" push docker.io/kubetail/x:1.0.0 "$dir/index.json"
  [ "$status" -eq 1 ]
  [[ "$output" == *"docker.io/kubetail/x@$want does not serve the bytes of $dir/index.json"* ]]
  [[ "$output" != *"$want"$'\n'* ]]
}

@test "push_image_index_refuses_a_reference_with_no_tag_or_no_registry" {
  push ghcr.io/kubetail-org/x "$dir/index.json"
  [ "$status" -eq 2 ]
  push localhost:5000/x "$dir/index.json"
  [ "$status" -eq 2 ]
  push kubetail/x:1.0.0 "$dir/index.json"
  [ "$status" -eq 2 ]
  [[ "$output" == *"not a repository with its registry first: kubetail/x"* ]]
  [ ! -e "$dir/calls" ]
}
