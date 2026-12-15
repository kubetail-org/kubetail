#!/usr/bin/env bats

# codesign, plutil and vtool are stubbed, so the checks run on any OS.

setup() {
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  # codesign verifies unless the requirement names $REFUSE and prints
  # DR_<arch> as -d -r- does; vtool prints MINOS_<arch>.
  cat >"$bin/codesign" <<'STUB'
#!/bin/sh
case "$1" in
--verify)
  echo "$@" >>"$BATS_TEST_TMPDIR/verify"
  case "$*" in *"${REFUSE:-no such requirement}"*) exit 3 ;; esac
  ;;
-d)
  echo "Executable=$5" >&2
  eval "dr=\${DR_$4-}"
  echo "designated => ${dr:-identifier \"kubetail-local-server\" and anchor apple generic and certificate 1[field.1.2.840.113635.100.6.2.6] /* exists */ and certificate leaf[field.1.2.840.113635.100.6.1.13] /* exists */ and certificate leaf[subject.OU] = \"ABCDE12345\"}"
  ;;
esac
STUB
  cat >"$bin/vtool" <<'STUB'
#!/bin/sh
eval "minos=\${MINOS_$2-15.0}"
printf ' platform MACOS\n    minos %s\n      sdk 26.0\n' "$minos"
STUB
  printf '#!/bin/sh\necho 15.0\n' >"$bin/plutil"
  chmod +x "$bin"/*
  PATH="$bin:$PATH"
}

check() {
  run sh "$(dirname "$BATS_TEST_FILENAME")/check-macos-app.sh" "$@"
}

@test "an app whose server and host meet their requirements passes" {
  check Kubetail.app ABCDE12345
  [ "$status" -eq 0 ]
  grep -qF -- '--all-architectures --verbose=2 -R =identifier "kubetail-local-server" and anchor apple generic and certificate leaf[subject.OU] = "ABCDE12345" Kubetail.app/Contents/MacOS/kubetail-local-server' "$BATS_TEST_TMPDIR/verify"
  grep -qF -- '-R =anchor apple generic and identifier "com.kubetail.desktop" and certificate leaf[subject.OU] = "ABCDE12345" Kubetail.app' "$BATS_TEST_TMPDIR/verify"
}

@test "a server of another identifier or team fails" {
  REFUSE=kubetail-local-server check Kubetail.app ABCDE12345
  [ "$status" -eq 1 ]
  [[ "$output" == *"not kubetail-local-server signed by team ABCDE12345"* ]]
}

@test "a host the server would refuse fails" {
  REFUSE=com.kubetail.desktop check Kubetail.app ABCDE12345
  [ "$status" -eq 1 ]
  [[ "$output" == *"not com.kubetail.desktop signed by team ABCDE12345, so the server would refuse it"* ]]
}

@test "a slice whose designated requirement is not the pinned one fails" {
  DR_x86_64='cdhash H"0123" or identifier "kubetail-local-server"' check Kubetail.app ABCDE12345
  [ "$status" -eq 1 ]
  [[ "$output" == *"(x86_64) has designated requirement 'cdhash H0123 or identifier kubetail-local-server'"* ]]
}

@test "a slice needing a newer macOS than the bundle fails" {
  MINOS_arm64=26.0 check Kubetail.app ABCDE12345
  [ "$status" -eq 1 ]
  [[ "$output" == *"(arm64) needs macOS 26.0, newer than the bundle's minimum, 15.0"* ]]
  MINOS_x86_64=15.1 check Kubetail.app ABCDE12345
  [ "$status" -eq 1 ]
}

@test "an older or unreadable minimum is told apart" {
  MINOS_arm64=12.0 check Kubetail.app ABCDE12345
  [ "$status" -eq 0 ]
  MINOS_arm64= check Kubetail.app ABCDE12345
  [ "$status" -eq 1 ]
  [[ "$output" == *"needs macOS unknown"* ]]
}

@test "an empty Team ID fails" {
  check Kubetail.app ""
  [ "$status" -eq 1 ]
  [[ "$output" == *"APPLE_DEVELOPER_TEAM_ID"* ]]
}

@test "a missing argument fails with the usage" {
  check Kubetail.app
  [ "$status" -eq 2 ]
  [[ "$output" == "usage: check-macos-app.sh <Kubetail.app> <team-id>" ]]
}
