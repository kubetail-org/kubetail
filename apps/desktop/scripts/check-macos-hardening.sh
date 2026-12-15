#!/bin/sh
# Usage: check-macos-hardening.sh [--no-launch-probe] <Kubetail.app>
#
# Fails unless each of the app's binaries is built to refuse a library a
# process of the user names, and refuses one at launch. The Local Server trusts the
# host by its signature, and every Keychain item trusts the Local Server, so
# code in either holds the user's credentials
# (docs/security/2026-12-15-code-injection-into-the-macos-host.md).
#
# It checks our own build for a regression from our code, a dependency or the
# toolchain. It does not defend against a bundle crafted to fool it: changing a
# signed bundle breaks its seal, which Gatekeeper enforces. It fails closed when
# a tool cannot read what it checks. For each binary, on every architecture it
# holds:
#
# - It has the hardened runtime and no entitlement outside the allowlist, so
#   neither get-task-allow, which hands out its task port, nor
#   allow-dyld-environment-variables.
# - It links only system libraries, has no LC_RPATH and imports no function
#   that loads a library or a bundle's code. A load through NSBundle is an
#   Objective-C message, not an import, and is not seen. No other Mach-O, and
#   no symbolic link, is in the bundle.
# - Started as the runner's slice with DYLD_INSERT_LIBRARIES and --version, it
#   loads no named library before it exits, within VERSION_TIMEOUT seconds
#   (30 by default). A control binary signed ad hoc, launched the same way,
#   must load the library, or the probe proves nothing.
#
# What either binary loads after that is not checked: --version exits before
# AppKit or the webview starts.
#
# With SIP off, macOS leaves DYLD_ variables to a hardened-runtime binary, so
# the probe proves nothing. The check reads csrutil status and fails unless
# --no-launch-probe is given exactly when SIP is off: the opt-out skips the
# probe and keeps every static check, and it fails where SIP is on, so it
# cannot outlive its reason.
#
# An ad hoc signature with the hardened runtime is enforced as a Developer ID
# one is, so the checks hold for either. release-desktop.yml runs it on the
# signed universal bundle, and check-builds-desktop.yml daily on an ad hoc
# build of each architecture, each on an arm64 and an Intel runner. GitHub's
# macOS runners have SIP off, so both pass --no-launch-probe and run the
# static checks alone. It needs clang, and dyld_info from macOS 13 or later.
set -eu

launch_probe=true
if [ "$#" -eq 2 ] && [ "$1" = --no-launch-probe ]; then
  launch_probe=false
  shift
fi
if [ "$#" -ne 1 ] || [ "${1#-}" != "$1" ]; then
  echo "usage: check-macos-hardening.sh [--no-launch-probe] <Kubetail.app>" >&2
  exit 2
fi
app=$1
host=$app/Contents/MacOS/kubetail-desktop
server=$app/Contents/MacOS/kubetail-local-server

# The entitlements a binary may carry. Tauri signs both with
# src-tauri/entitlements.plist; H-3 in docs/TODO.md asks whether either needs
# the first three. A key leaves this list with the plist.
entitlements="com.apple.security.cs.allow-jit
com.apple.security.cs.allow-unsigned-executable-memory
com.apple.security.cs.disable-library-validation
com.apple.security.network.client"

# The imports that load a library, or a bundle's code, by a path chosen at run
# time. dlsym, which the host imports, only looks a symbol up.
loaders="_dlopen
_dlopen_from
_dlopen_audited
_NSAddImage
_NSAddLibrary
_NSAddLibraryWithSearching
_NSLinkModule
_NSCreateObjectFileImageFromFile
_NSCreateObjectFileImageFromMemory
_CFBundleLoadExecutable
_CFBundleLoadExecutableAndReturnError
_CFBundleGetFunctionPointerForName
_CFBundleGetFunctionPointersForNames
_CFBundleGetDataPointerForName
_CFBundleGetDataPointersForNames
_CFPlugInInstanceCreate"

fail() {
  echo "$1" >&2
  exit 1
}

tab=$(printf '\t')

# Each inspection's output is read only after the tool succeeded, so a tool
# that cannot read a binary fails the check rather than reading as a clean one.
check_static() {
  archs=$(lipo -archs "$1") || fail "lipo cannot read $1"
  [ -n "$archs" ] || fail "lipo lists no architecture in $1"
  for arch in $archs; do
    signature=$(codesign -d --verbose=2 --arch "$arch" "$1" 2>&1) ||
      fail "codesign cannot read the signature of $1 ($arch)"
    printf '%s\n' "$signature" | grep -q '^CodeDirectory .*flags=0x[0-9a-f]*([^)]*runtime' ||
      fail "$1 ($arch) lacks the hardened runtime, so dyld and the task port are unguarded"

    plist=$(codesign -d --entitlements - --xml --arch "$arch" "$1" 2>/dev/null) ||
      fail "codesign cannot read the entitlements of $1 ($arch)"
    if [ -n "$plist" ]; then
      # Once each allowed key is removed, what is left must be an empty
      # dictionary. plutil parses the plist, so a key is matched whole, a
      # newline in it included. A remove that fails, as for a key the plist
      # lacks, leaves the plist as it was.
      for key in $entitlements; do
        rest=$(printf '%s' "$plist" | plutil -remove "$(printf '%s' "$key" | sed 's/\./\\./g')" -o - - 2>/dev/null) &&
          plist=$rest
      done
      left=$(printf '%s' "$plist" | plutil -convert json -o - -) ||
        fail "plutil cannot parse the entitlements of $1 ($arch)"
      [ "$left" = "{}" ] || fail "$1 ($arch) has entitlements outside the allowlist: $left"
    fi

    listing=$(otool -arch "$arch" -L "$1") || fail "otool cannot list the libraries of $1 ($arch)"
    # The first line names the binary. Each other is a tab, the install name
    # exactly, then " (compatibility version …)": a line of any other shape
    # fails, and so does a listing with none.
    while IFS= read -r line; do
      case "$line" in
      "$tab"*" (compatibility version "*")") ;;
      *) fail "otool lists '$line' for $1 ($arch), which is not a library" ;;
      esac
      lib=${line#"$tab"}
      lib=${lib% (compatibility version *}
      case "$lib" in
      /System/Library/* | /usr/lib/*) ;;
      *) fail "$1 ($arch) links '$lib', outside the system" ;;
      esac
    done <<EOF
$(printf '%s\n' "$listing" | sed 1d)
EOF

    commands=$(otool -arch "$arch" -l "$1") || fail "otool cannot list the load commands of $1 ($arch)"
    # Every Mach-O has a segment: without one, otool's output was not read.
    printf '%s\n' "$commands" | grep -qE '^ *cmd LC_SEGMENT(_64)?$' ||
      fail "otool lists no segment for $1 ($arch), so its load commands were not read"
    if printf '%s\n' "$commands" | grep -qE 'cmd LC_(RPATH|DYLD_ENVIRONMENT)$'; then
      fail "$1 ($arch) has a load command that adds a library search path"
    fi

    # dyld_info reads the imports dyld binds, which stripping keeps; nm -u
    # reads the symbol table, which stripping can empty. After two header
    # lines, each line is "0x<index>  <symbol> [<flags>] (from <library>)": a
    # line of any other shape fails, and so does a slice with no import.
    listing=$(dyld_info -arch "$arch" -imports "$1") || fail "dyld_info cannot list the imports of $1 ($arch)"
    imports=$(printf '%s\n' "$listing" | sed 1,2d)
    [ -n "$imports" ] || fail "dyld_info lists no import for $1 ($arch)"
    while IFS= read -r line; do
      symbol=$(printf '%s\n' "$line" | sed -n 's/^ *0x[0-9A-F]\{1,\}  *\([^ ][^ ]*\) .*(from [^)]*)$/\1/p')
      [ -n "$symbol" ] || fail "dyld_info lists '$line' for $1 ($arch), which is not an import"
      # A bind with an addend can print as <symbol>+0x<addend>.
      symbol=${symbol%%+*}
      if printf '%s\n' "$loaders" | grep -qxF -- "$symbol"; then
        fail "$1 ($arch) imports $symbol, so it can load code by a path chosen at run time"
      fi
    done <<EOF
$imports
EOF
  done
}

check_static "$host"
check_static "$server"

# The bundle ships none, and a link could stand in for a file outside it.
links=$(find "$app" -type l) || fail "find cannot list $app"
[ -z "$links" ] || fail "a symbolic link in the bundle: $links"
# A Mach-O is told by its magic number, thin or universal, in either byte
# order; a Java class file shares the universal one, and the bundle has none. find
# hands each path over as an argument of its own, so a name with a newline is
# read whole, and od fails on a file it cannot read.
extra=$(HOST=$host SERVER=$server find "$app" -type f -exec sh -c '
  for path; do
    if [ "$path" = "$HOST" ] || [ "$path" = "$SERVER" ]; then
      continue
    fi
    magic=$(od -An -tx1 -N4 -- "$path") || exit 1
    case $(printf "%s" "$magic" | tr -d " \n") in
    feedface | cefaedfe | feedfacf | cffaedfe | cafebabe | bebafeca | cafebabf | bfbafeca)
      printf "%s\n" "$path" ;;
    esac
  done' sh {} +) || fail "od cannot read every file in $app"
[ -z "$extra" ] || fail "a Mach-O beside the two binaries: $extra"

# Only a plainly enabled SIP counts as on. A custom configuration turns parts
# of SIP off, and which of them strips DYLD_ variables is not established, so
# it counts as off.
sip_status=$(csrutil status) || fail "csrutil cannot read whether SIP is on"
case "$sip_status" in
"System Integrity Protection status: enabled.") sip=on ;;
"System Integrity Protection status: disabled." | "System Integrity Protection status: "*"(Custom Configuration)."*) sip=off ;;
*) fail "csrutil reports a SIP status this check does not know: $sip_status" ;;
esac
if [ "$sip" = on ] && [ "$launch_probe" = false ]; then
  fail "SIP is on, so --no-launch-probe is not needed: drop it and let the launch probe run"
fi
if [ "$sip" = off ] && [ "$launch_probe" = true ]; then
  fail "SIP is off, so macOS does not strip DYLD_ variables and the launch probe proves nothing: pass --no-launch-probe to run the static checks alone"
fi
if [ "$launch_probe" = false ]; then
  notice="SIP is off, so the launch probe was skipped (--no-launch-probe)"
  if [ "${GITHUB_ACTIONS-}" = true ]; then
    echo "::notice::$notice"
  else
    echo "$notice"
  fi
  echo "$app: both binaries are hardened, link only the system and carry only their allowed entitlements; their refusal of DYLD_INSERT_LIBRARIES at launch was not checked"
  exit 0
fi

# The probe library is built for this runner, so each binary is launched as
# its slice for this runner: under Rosetta, the library could never load and
# the probe would pass. arch -e passes the variable, since macOS strips one
# that arch, a system binary, inherits.
native=$(uname -m)
for binary in "$host" "$server"; do
  case " $(lipo -archs "$binary") " in
  *" $native "*) ;;
  *) fail "$binary has no $native slice, so the probe on this runner cannot reach it" ;;
  esac
done

probe=$(mktemp -d)
trap 'rm -rf "$probe"' EXIT
cat >"$probe/marker.c" <<'EOF'
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>

__attribute__((constructor)) static void mark(void) {
  FILE *f = fopen(getenv("MARKER"), "a");
  if (!f) {
    _exit(97);
  }
  fputs("loaded\n", f);
  fclose(f);
}
EOF
printf 'int main(void) { return 0; }\n' >"$probe/control.c"
clang -arch "$native" -dynamiclib -o "$probe/marker.dylib" "$probe/marker.c"
clang -arch "$native" -o "$probe/control" "$probe/control.c"
codesign -s - -f "$probe/marker.dylib" "$probe/control" 2>/dev/null

export MARKER="$probe/marker"
inject() {
  arch -"$native" -e DYLD_INSERT_LIBRARIES="$probe/marker.dylib" "$@"
}

# The library exits 97 when it loads but cannot write the marker, so a load
# never passes for a refusal.
status=0
inject "$probe/control" || status=$?
[ "$status" -ne 97 ] || fail "the probe library loaded but could not write $MARKER"
[ "$status" -eq 0 ] || fail "the control binary exited $status, so the check proves nothing"
[ -s "$MARKER" ] ||
  fail "the probe library did not load into a binary signed ad hoc, so the check proves nothing"

# A binary that starts its GUI on --version would hold the job until the
# workflow's timeout.
timeout=${VERSION_TIMEOUT:-30}
for binary in "$host" "$server"; do
  rm -f "$MARKER"
  arch -"$native" -e DYLD_INSERT_LIBRARIES="$probe/marker.dylib" "$binary" --version >"$probe/version" &
  pid=$!
  waited=0
  while kill -0 "$pid" 2>/dev/null; do
    if [ "$waited" -ge "$timeout" ]; then
      kill -9 "$pid"
      fail "$binary --version ran past ${timeout}s, so the probe did not run"
    fi
    sleep 1
    waited=$((waited + 1))
  done
  status=0
  wait "$pid" || status=$?
  [ "$status" -ne 97 ] || fail "$binary loaded a library named by DYLD_INSERT_LIBRARIES"
  [ "$status" -eq 0 ] || fail "$binary --version failed, so the probe did not run"
  [ -s "$probe/version" ] || fail "$binary --version printed nothing, so the probe did not run"
  [ ! -e "$MARKER" ] || fail "$binary loaded a library named by DYLD_INSERT_LIBRARIES"
done
echo "$app: both binaries are hardened, link only the system, carry only their allowed entitlements and refuse DYLD_INSERT_LIBRARIES at launch"
