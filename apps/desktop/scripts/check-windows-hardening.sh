#!/usr/bin/env bash
# Usage: check-windows-hardening.sh <msi>...
#
# Fails unless each PE file an MSI installs is built with the exploit
# mitigations its toolchain gives and imports only API sets and Windows' own
# DLLs. Cluster data, log lines and model output are attacker-controlled text,
# and these make a memory-safety bug in reading it harder to turn into code
# execution; a DLL loaded from outside the system is a way in for planted code
# (docs/security/2026-12-17-exploit-mitigations-of-the-windows-binaries.md).
#
# Each PE file:
#
# - is a PE32+ image with LARGE_ADDRESS_AWARE, without which HIGH_ENTROPY_VA
#   gives no 64-bit range;
# - has ASLR with a 64-bit range and DEP: DYNAMIC_BASE, HIGH_ENTROPY_VA and
#   NX_COMPAT;
# - has a base relocation table, without which ASLR cannot move it;
# - imports or delay-loads only API sets and the Windows system DLLs below,
#   whatever their case. It matches the names a file imports, not where Windows
#   finds them, and not what a program loads at run time.
#
# The files are those 7z unpacks, which are the ones the MSI installs. WiX's
# own 32-bit UI custom-action DLL, the stream Binary.WixUIWixca, is not among
# them and is not checked. Control Flow Guard is not checked, by decision (the
# record says why). The check looks for a regression in our own build, not an
# MSI crafted to fool it, and fails closed when a tool cannot read what it
# checks. Each MSI must hold the two programs, so a moved one cannot leave
# nothing to check. check-builds-desktop.yml runs it daily and
# release-desktop.yml on the signed MSIs, each on both architectures. It needs
# 7z and llvm-readobj.
set -euo pipefail

if [ $# -eq 0 ]; then
  echo "usage: check-windows-hardening.sh <msi>..." >&2
  exit 2
fi

# 7z names each file by its WiX File key: Path installs as
# kubetail-desktop.exe, Bin_kubetail_local_server.exe as
# kubetail-local-server.exe.
programs="Path
Bin_kubetail_local_server.exe"

# The DLLs the two programs import, all Windows' own. A new one fails the
# check until it is added here by review.
system_dlls="advapi32.dll
bcrypt.dll
bcryptprimitives.dll
combase.dll
comctl32.dll
crypt32.dll
dwmapi.dll
gdi32.dll
imm32.dll
iphlpapi.dll
kernel32.dll
ntdll.dll
ole32.dll
oleaut32.dll
powrprof.dll
shell32.dll
shlwapi.dll
user32.dll
ws2_32.dll"

fail() {
  echo "$1" >&2
  exit 1
}

# Each inspection's output is read only after llvm-readobj succeeded, so a file
# it cannot read fails the check rather than reading as a clean one.
check_pe() {
  local path=$1 name=$2 headers imports dlls dll flag
  headers=$(llvm-readobj --file-headers "$path") || fail "llvm-readobj cannot read the headers of $name"
  grep -qE '^ *Magic: 0x20B[^0-9A-Fa-f]*$' <<<"$headers" ||
    fail "$name is not a PE32+ image, so its ASLR range is not 64-bit"
  grep -qF "IMAGE_FILE_LARGE_ADDRESS_AWARE " <<<"$headers" ||
    fail "$name is not built with LARGE_ADDRESS_AWARE, so its ASLR range is not 64-bit"
  for flag in DYNAMIC_BASE HIGH_ENTROPY_VA NX_COMPAT; do
    grep -qF "IMAGE_DLL_CHARACTERISTICS_$flag " <<<"$headers" || fail "$name is not built with $flag"
  done
  grep -qE '^ *BaseRelocationTableSize: 0x0*[1-9A-Fa-f]' <<<"$headers" ||
    fail "$name has no base relocations, so ASLR cannot move it"
  imports=$(llvm-readobj --coff-imports "$path") || fail "llvm-readobj cannot read the imports of $name"
  dlls=$(tr -d '\r' <<<"$imports" |
    awk '/^(Delay)?Import \{$/ { block = 1; next } block && /^  Name: / { print substr($0, 9); block = 0 }' |
    tr '[:upper:]' '[:lower:]')
  [ -n "$dlls" ] || fail "llvm-readobj lists no DLL that $name imports"
  while IFS= read -r dll; do
    case "$dll" in
    api-ms-win-*) ;;
    *) grep -qxF -- "$dll" <<<"$system_dlls" || fail "$name imports $dll, which is not a Windows system DLL" ;;
    esac
  done <<<"$dlls"
}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

n=0
for msi; do
  n=$((n + 1))
  tree=$work/$n/tree
  mkdir -p "$tree"
  case "$msi" in
  *.msi) 7z x -y -bso0 -bsp0 "-o$tree" -- "$msi" || fail "7z cannot unpack $msi" ;;
  *) fail "$msi is not a .msi" ;;
  esac

  pes=$(find "$tree" -type f -exec sh -c '
    for path; do
      magic=$(od -An -tx1 -N2 -- "$path") || exit 1
      if [ "$(printf "%s" "$magic" | tr -d " \n")" = 4d5a ]; then
        printf "%s\n" "$path"
      fi
    done' sh {} +) || fail "od cannot read every file in $msi"
  while IFS= read -r program; do
    grep -qxF -- "$tree/$program" <<<"$pes" || fail "$msi holds no PE file $program"
  done <<<"$programs"
  while IFS= read -r path; do
    check_pe "$path" "${path#"$tree/"} in $msi"
  done <<<"$pes"
  echo "$msi: each PE file has ASLR with a 64-bit range, DEP and base relocations, and imports only API sets and listed Windows system DLLs"
done
