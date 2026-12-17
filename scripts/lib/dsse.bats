#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/dsse.sh
  . "$(dirname "$BATS_TEST_FILENAME")/dsse.sh"
  dir=$BATS_TEST_TMPDIR
}

# The specification's own test vector, written out by hand.
@test "dsse_pae encodes the specification's example" {
  printf 'hello world' >"$dir/payload"
  [ "$(dsse_pae http://example.com/HelloWorld "$dir/payload")" = \
    'DSSEv1 29 http://example.com/HelloWorld 11 hello world' ]
}

@test "dsse_pae counts bytes, not characters, and keeps the payload's bytes" {
  printf 'é\n' >"$dir/payload"
  dsse_pae tÿpe "$dir/payload" >"$dir/pae"
  printf 'DSSEv1 5 tÿpe 3 é\n' | cmp - "$dir/pae"
  : >"$dir/empty"
  [ "$(dsse_pae t "$dir/empty")" = 'DSSEv1 1 t 0 ' ]
}

@test "dsse_envelope writes the payload and each signature, in order" {
  printf 'hello world' >"$dir/payload"
  printf 'one' >"$dir/a.sig"
  printf 'two' >"$dir/b.sig"
  run dsse_envelope t "$dir/payload" A "$dir/a.sig" B "$dir/b.sig"
  [ "$status" -eq 0 ]
  [ "$(jq -c . <<<"$output")" = \
    '{"payloadType":"t","payload":"aGVsbG8gd29ybGQ=","signatures":[{"keyid":"A","sig":"b25l"},{"keyid":"B","sig":"dHdv"}]}' ]
}

@test "dsse_envelope fails when openssl fails to encode the payload or a signature" {
  printf 'hello world' >"$dir/payload"
  printf 'one' >"$dir/a.sig"
  printf 'two' >"$dir/b.sig"
  # An openssl that fails on $FAIL_ON alone.
  mkdir "$dir/bin"
  printf '#!/bin/sh\n[ "$(cat)" != "$FAIL_ON" ]\n' >"$dir/bin/openssl"
  chmod +x "$dir/bin/openssl"
  PATH="$dir/bin:$PATH"
  for input in two 'hello world'; do
    FAIL_ON=$input run dsse_envelope t "$dir/payload" A "$dir/a.sig" B "$dir/b.sig"
    [ "$status" -eq 1 ]
    [ -z "$output" ]
  done
}
