#!/usr/bin/env bats

# codesign, plutil, lipo, otool, dyld_info, csrutil, clang, arch and uname are
# stubbed, and the app's binaries are shell scripts, so the checks run on any
# OS. macOS strips DYLD_ variables from a shell script, so a stub loads the
# probe library when LEAKY names it, not when DYLD_INSERT_LIBRARIES does. FAIL
# names a tool, by what it reads, that exits nonzero with no output.

setup() {
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  # codesign prints FLAGS_<arch> as -d --verbose=2 does; it signs nothing.
  # For --entitlements it prints a stand-in plist that the plutil stub reads:
  # TOP (dict or array), then each key of ENTITLEMENTS, separated by |, each
  # record ended by \036 so a key can hold a newline.
  cat >"$bin/codesign" <<'STUB'
#!/bin/sh
case "$*" in
*--verbose=2*)
  [ "${FAIL-}" != signature ] || exit 1
  eval "flags=\${FLAGS_$4-0x10000(runtime)}"
  echo "CodeDirectory v=20500 size=1 flags=$flags hashes=1+7 location=embedded" >&2
  ;;
*--entitlements*)
  [ "${FAIL-}" != entitlements ] || exit 1
  printf '%s\036' "${TOP-dict}"
  printf '%s' "${ENTITLEMENTS-com.apple.security.cs.allow-jit|com.apple.security.network.client}" | tr '|' '\036'
  ;;
esac
STUB
  # plutil -remove fails on a key the dictionary lacks, as plutil does;
  # -convert json prints the keys left.
  cat >"$bin/plutil" <<'STUB'
#!/bin/sh
[ "${FAIL-}" != plist ] || exit 1
case "$1" in
-remove)
  key=$(printf '%s' "$2" | sed 's/\\\././g')
  exec awk -v key="$key" 'BEGIN { RS = ORS = "\036" }
    NR == 1 { if ($0 != "dict") bad = 1; print; next }
    $0 == key { found = 1; next }
    { print }
    END { exit bad || !found }'
  ;;
-convert)
  exec awk 'BEGIN { RS = "\036" }
    NR == 1 { top = $0; next }
    { keys = keys sep "\"" $0 "\":true"; sep = "," }
    END { print (top == "dict" ? "{" keys "}" : "[" keys "]") }'
  ;;
esac
STUB
  # otool -L prints the system library, LIB_<arch> as a library and RAW_<arch>
  # as it is; -l prints CMD_<arch>.
  cat >"$bin/otool" <<'STUB'
#!/bin/sh
case "$3" in
-L)
  [ "${FAIL-}" != libraries ] || exit 1
  eval "lib=\${LIB_$2-}"
  printf '%s:\n\t/usr/lib/libSystem.B.dylib (compatibility version 1.0.0, current version 1.0.0)\n' "$4"
  [ -z "$lib" ] || printf '\t%s (compatibility version 1.0.0, current version 1.0.0)\n' "$lib"
  eval "raw=\${RAW_$2-}"
  [ -z "$raw" ] || printf '%s\n' "$raw"
  ;;
-l)
  [ "${FAIL-}" != commands ] || exit 1
  eval "cmd=\${CMD_$2-}"
  [ -n "${NO_SEGMENT-}" ] || echo "      cmd LC_SEGMENT_64"
  echo "      cmd LC_LOAD_DYLIB"
  [ -z "$cmd" ] || echo "      cmd $cmd"
  ;;
esac
STUB
  printf '#!/bin/sh\n[ "${FAIL-}" != architectures ] || exit 1\necho "${ARCHS-x86_64 arm64}"\n' >"$bin/lipo"
  # dyld_info -arch <arch> -imports <path> lists dlsym, IMPORT as an import
  # and RAW_IMPORT as it is, or no import under NO_IMPORTS.
  cat >"$bin/dyld_info" <<'STUB'
#!/bin/sh
[ "${FAIL-}" != imports ] || exit 1
printf '%s [%s]:\n    -imports:\n' "$4" "$2"
[ -z "${NO_IMPORTS-}" ] || exit 0
printf '      0x0000  _dlsym  (from libSystem)\n'
[ -z "${IMPORT-}" ] || printf '      0x00A1  %s  (from CoreFoundation)\n' "$IMPORT"
[ -z "${RAW_IMPORT-}" ] || printf '%s\n' "$RAW_IMPORT"
STUB
  printf '#!/bin/sh\necho "${NATIVE-arm64}"\n' >"$bin/uname"
  # csrutil status prints SIP_STATUS, SIP enabled by default.
  printf '#!/bin/sh\n[ "${FAIL-}" != sip ] || exit 1\nprintf "%%s\\n" "${SIP_STATUS-System Integrity Protection status: enabled.}"\n' >"$bin/csrutil"
  # arch -<arch> -e VAR=value runs what follows; it records the arch asked for.
  printf '#!/bin/sh\necho "$1" >>"$BATS_TEST_TMPDIR/arch"\nshift 3\nexec "$@"\n' >"$bin/arch"
  # clang builds the control as a binary that loads the probe library unless
  # DEAD_PROBE is set.
  cat >"$bin/clang" <<'STUB'
#!/bin/sh
while [ "$1" != "-o" ]; do shift; done
case "$2" in
*/control) printf '#!/bin/sh\n[ -z "${UNWRITABLE_CONTROL-}" ] || exit 97\n[ -n "${DEAD_PROBE-}" ] || echo loaded >>"$MARKER"\nexit "${CONTROL_EXIT:-0}"\n' >"$2" && chmod +x "$2" ;;
*) : >"$2" ;;
esac
STUB
  chmod +x "$bin"/*
  PATH="$bin:$PATH"

  app="$BATS_TEST_TMPDIR/Kubetail.app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  : >"$app/Contents/Resources/icon.icns"
  for name in kubetail-desktop kubetail-local-server; do
    printf '#!/bin/sh\n[ -z "${HANG-}" ] || exec sleep 30\ncase "$0" in *"${LEAKY:-none}") [ -z "${UNWRITABLE-}" ] || exit 97; echo loaded >>"$MARKER" ;; esac\necho 0.1.2\n' >"$app/Contents/MacOS/$name"
    chmod +x "$app/Contents/MacOS/$name"
  done
}

check() {
  run sh "$(dirname "$BATS_TEST_FILENAME")/check-macos-hardening.sh" "$@"
}

@test "an app whose binaries are hardened and refuse the probe passes" {
  check "$app"
  [ "$status" -eq 0 ]
  [[ "$output" == *"refuse DYLD_INSERT_LIBRARIES at launch"* ]]
}

@test "a slice without the hardened runtime fails" {
  FLAGS_x86_64='0x2(adhoc)' check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubetail-desktop (x86_64) lacks the hardened runtime"* ]]
}

@test "only the architectures a binary holds are checked" {
  ARCHS=arm64 FLAGS_x86_64='0x2(adhoc)' check "$app"
  [ "$status" -eq 0 ]
  ARCHS=x86_64 FLAGS_x86_64='0x2(adhoc)' check "$app"
  [ "$status" -eq 1 ]
}

@test "an inspection that fails fails the check" {
  for what in architectures signature entitlements plist libraries commands imports; do
    FAIL=$what check "$app"
    [ "$status" -eq 1 ]
    [[ "$output" == *"cannot"* ]]
  done
}

@test "a binary with no architecture fails" {
  ARCHS= check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"lists no architecture"* ]]
}

@test "an entitlement outside the allowlist fails" {
  ENTITLEMENTS='com.apple.security.network.client|com.apple.security.get-task-allow' check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *'has entitlements outside the allowlist: {"com.apple.security.get-task-allow":true}'* ]]
  ENTITLEMENTS='com.apple.security.cs.allow-dyld-environment-variables' check "$app"
  [ "$status" -eq 1 ]
}

@test "an entitlement key is compared whole" {
  for key in 'com.apple.security.cs.allow-jit com.apple.security.network.client' 'com.apple.security.cs.*' \
    'com.apple.security.network.client
com.apple.security.get-task-allow'; do
    ENTITLEMENTS="com.apple.security.network.client|$key" check "$app"
    [ "$status" -eq 1 ]
    [[ "$output" == *"outside the allowlist"* ]]
  done
}

@test "entitlements that are not a dictionary fail" {
  TOP=array check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"outside the allowlist: ["* ]]
}

@test "an empty dictionary of entitlements passes" {
  ENTITLEMENTS= check "$app"
  [ "$status" -eq 0 ]
}

@test "a library outside the system fails" {
  LIB_arm64=@rpath/libfoo.dylib check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"(arm64) links '@rpath/libfoo.dylib', outside the system"* ]]
}

@test "a library record otool lists in another shape fails" {
  RAW_arm64='	/usr/lib/libfoo.dylib' check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"which is not a library"* ]]
}

@test "a system library whose path holds a space passes" {
  LIB_arm64='/System/Library/Frameworks/A B.framework/Versions/A/A B' check "$app"
  [ "$status" -eq 0 ]
}

@test "a library search path fails" {
  CMD_arm64=LC_RPATH check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"adds a library search path"* ]]
  CMD_x86_64=LC_DYLD_ENVIRONMENT check "$app"
  [ "$status" -eq 1 ]
}

@test "load commands without a segment fail" {
  NO_SEGMENT=1 check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"lists no segment"* ]]
}

@test "an import that loads code fails" {
  for symbol in _dlopen _dlopen_from _NSAddImage _CFBundleLoadExecutable \
    _CFBundleLoadExecutableAndReturnError _CFBundleGetFunctionPointerForName _CFPlugInInstanceCreate \
    _NSAddLibrary _NSAddLibraryWithSearching; do
    IMPORT=$symbol check "$app"
    [ "$status" -eq 1 ]
    [[ "$output" == *"imports $symbol, so it can load code"* ]]
  done
}

@test "an import bound with an addend is compared by its symbol" {
  RAW_IMPORT='      0x0002  _dlopen+0x8  (from libSystem)' check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"imports _dlopen, so it can load code"* ]]
}

@test "a weak import passes" {
  RAW_IMPORT='      0x0002  _responsibility_spawnattrs_setdisclaim [weak-import] (from libSystem)' check "$app"
  [ "$status" -eq 0 ]
}

@test "a slice with no import fails" {
  NO_IMPORTS=1 check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"dyld_info lists no import for"* ]]
}

@test "an import record dyld_info lists in another shape fails" {
  RAW_IMPORT='_dlopen' check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"lists '_dlopen' for"*"which is not an import"* ]]
}

@test "a Mach-O beside the two binaries fails" {
  mkdir -p "$app/Contents/PlugIns"
  printf '\317\372\355\376' >"$app/Contents/PlugIns/libfoo.dylib"
  check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"a Mach-O beside the two binaries: $app/Contents/PlugIns/libfoo.dylib"* ]]
}

@test "a Mach-O whose name holds a newline fails" {
  name="$app/Contents/Resources/a
b"
  printf '\312\376\272\276\000\000\000\002' >"$name"
  check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"a Mach-O beside the two binaries: $name"* ]]
}

@test "a Mach-O is told by its magic number, in any form" {
  for magic in '\376\355\372\316' '\316\372\355\376' '\312\376\272\276\000\000\000\002' \
    '\312\376\272\277' '\276\272\376\312' '\277\272\376\312'; do
    printf "$magic" >"$app/Contents/Resources/setgid-binary"
    check "$app"
    [ "$status" -eq 1 ]
    [[ "$output" == *"a Mach-O beside the two binaries"* ]]
  done
}

@test "a file the check cannot read fails" {
  echo locked >"$app/Contents/Resources/locked"
  chmod 000 "$app/Contents/Resources/locked"
  if [ -r "$app/Contents/Resources/locked" ]; then
    skip "this user reads a file of mode 000"
  fi
  check "$app"
  chmod 600 "$app/Contents/Resources/locked"
  [ "$status" -eq 1 ]
  [[ "$output" == *"od cannot read every file in $app"* ]]
}

@test "a symbolic link in the bundle fails" {
  echo inert >"$BATS_TEST_TMPDIR/outside"
  mkdir -p "$app/Contents/PlugIns"
  ln -s "$BATS_TEST_TMPDIR/outside" "$app/Contents/PlugIns/plugin"
  # Git Bash copies the target where Windows grants no symbolic link.
  if [ ! -L "$app/Contents/PlugIns/plugin" ] && [ "${OS-}" = Windows_NT ]; then
    skip "this Windows runner cannot create a symbolic link"
  fi
  [ -L "$app/Contents/PlugIns/plugin" ]
  check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"a symbolic link in the bundle: $app/Contents/PlugIns/plugin"* ]]
}

@test "a binary without the runner's slice fails" {
  NATIVE=x86_64 ARCHS=arm64 check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no x86_64 slice, so the probe on this runner cannot reach it"* ]]
}

@test "the probe launches each binary as the runner's slice" {
  NATIVE=x86_64 check "$app"
  [ "$status" -eq 0 ]
  [ "$(sort -u "$BATS_TEST_TMPDIR/arch")" = "-x86_64" ]
  [ "$(wc -l <"$BATS_TEST_TMPDIR/arch")" -eq 3 ]
}

@test "a binary that loads the probe library fails" {
  LEAKY=kubetail-local-server check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubetail-local-server loaded a library named by DYLD_INSERT_LIBRARIES"* ]]
  LEAKY=kubetail-desktop check "$app"
  [ "$status" -eq 1 ]
}

@test "a binary the probe library loads into but cannot mark fails" {
  LEAKY=kubetail-local-server UNWRITABLE=1 check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubetail-local-server loaded a library named by DYLD_INSERT_LIBRARIES"* ]]
  UNWRITABLE_CONTROL=1 check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"the probe library loaded but could not write"* ]]
}

@test "a probe that loads into nothing fails" {
  DEAD_PROBE=1 check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"so the check proves nothing"* ]]
}

@test "a control that loads the library and then crashes fails" {
  CONTROL_EXIT=134 check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"the control binary exited 134, so the check proves nothing"* ]]
}

@test "a binary whose --version fails or prints nothing fails" {
  printf '#!/bin/sh\nexit 3\n' >"$app/Contents/MacOS/kubetail-desktop"
  check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubetail-desktop --version failed"* ]]
  printf '#!/bin/sh\n' >"$app/Contents/MacOS/kubetail-desktop"
  check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"printed nothing"* ]]
}

@test "a binary whose --version does not exit fails" {
  HANG=1 VERSION_TIMEOUT=1 check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubetail-desktop --version ran past 1s"* ]]
}

@test "with SIP on, the probe runs and fails a binary that loads the library" {
  LEAKY=kubetail-desktop check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubetail-desktop loaded a library named by DYLD_INSERT_LIBRARIES"* ]]
}

@test "with SIP on, the opt-out fails" {
  check --no-launch-probe "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"SIP is on, so --no-launch-probe is not needed"* ]]
  [ ! -e "$BATS_TEST_TMPDIR/arch" ]
}

@test "with SIP off and no opt-out, the check fails and names the opt-out" {
  SIP_STATUS='System Integrity Protection status: disabled.' check "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"the launch probe proves nothing: pass --no-launch-probe"* ]]
  [ ! -e "$BATS_TEST_TMPDIR/arch" ]
}

@test "with SIP off, the opt-out skips the probe with a notice and keeps the static checks" {
  off='System Integrity Protection status: disabled.'
  GITHUB_ACTIONS= SIP_STATUS=$off LEAKY=kubetail-desktop check --no-launch-probe "$app"
  [ "$status" -eq 0 ]
  [ ! -e "$BATS_TEST_TMPDIR/arch" ]
  [[ "$output" == *"SIP is off, so the launch probe was skipped"* ]]
  [[ "$output" == *"refusal of DYLD_INSERT_LIBRARIES at launch was not checked"* ]]
  [[ "$output" != *"::notice::"* ]]
  GITHUB_ACTIONS=true SIP_STATUS=$off check --no-launch-probe "$app"
  [ "$status" -eq 0 ]
  [[ "$output" == *"::notice::SIP is off, so the launch probe was skipped"* ]]
  SIP_STATUS=$off FLAGS_arm64='0x2(adhoc)' check --no-launch-probe "$app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"lacks the hardened runtime"* ]]
}

@test "a custom SIP configuration counts as off" {
  for custom in 'System Integrity Protection status: enabled (Custom Configuration).' \
    "System Integrity Protection status: unknown (Custom Configuration).

Configuration:
	Debugging Restrictions: disabled"; do
    SIP_STATUS=$custom check "$app"
    [ "$status" -eq 1 ]
    [[ "$output" == *"pass --no-launch-probe"* ]]
    SIP_STATUS=$custom check --no-launch-probe "$app"
    [ "$status" -eq 0 ]
  done
}

@test "a SIP status csrutil cannot read, or that the check does not know, fails" {
  for flag in "" --no-launch-probe; do
    FAIL=sip check $flag "$app"
    [ "$status" -eq 1 ]
    [[ "$output" == *"csrutil cannot read whether SIP is on"* ]]
    for sip in 'System Integrity Protection status: enabled' 'SIP: on' ''; do
      SIP_STATUS=$sip check $flag "$app"
      [ "$status" -eq 1 ]
      [[ "$output" == *"a SIP status this check does not know"* ]]
    done
  done
}

@test "a missing argument, or an unknown option, fails" {
  check
  [ "$status" -eq 2 ]
  check --no-launch-probe
  [ "$status" -eq 2 ]
  check --launch-probe "$app"
  [ "$status" -eq 2 ]
  check "$app" --no-launch-probe
  [ "$status" -eq 2 ]
}
