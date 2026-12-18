#!/usr/bin/env bats
#
# 7z and llvm-readobj are stubs. 7z copies $TREE into the folder it unpacks to;
# llvm-readobj reads each file's image type, file flags, mitigations, base
# relocation directory and entries, imports and delay-loaded imports from
# MAGIC_<name>, FILE_<name>, CHARS_<name>, RELOC_RVA_<name>, RELOCS_<name>,
# RELOC_TYPES_<name> (separated by commas), IMPORTS_<name> and DELAY_<name>,
# the file's name with dots and dashes as underscores, and defaults to a hardened 64-bit file that
# imports listed DLLs. FAIL names a tool by what it reads (unpack,
# --file-headers, --coff-basereloc, --coff-imports), which then exits nonzero
# with no output.

setup() {
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  cat >"$bin/7z" <<'STUB'
#!/bin/sh
[ "${FAIL-}" != unpack ] || exit 1
for arg; do
  case "$arg" in
  --) break ;;
  -o*) out=${arg#-o} ;;
  esac
done
cp -R "$TREE/." "$out"
STUB
  cat >"$bin/llvm-readobj" <<'STUB'
#!/bin/sh
[ "${FAIL-}" != "$1" ] || exit 1
name=$(basename "$2" | tr .- __)
case "$1" in
--file-headers)
  eval "magic=\${MAGIC_$name-0x20B}"
  eval "flags=\"\${FILE_$name-EXECUTABLE_IMAGE LARGE_ADDRESS_AWARE}\""
  eval "chars=\"\${CHARS_$name-DYNAMIC_BASE HIGH_ENTROPY_VA NX_COMPAT}\""
  eval "reloc_rva=\${RELOC_RVA_$name-0x1FD000}"
  eval "relocs=\${RELOCS_$name-0xE13C}"
  echo "ImageFileHeader {"
  echo "  Characteristics [ (0x0)"
  for f in $flags; do echo "    IMAGE_FILE_$f (0x0)"; done
  echo "  ]"
  echo "}"
  echo "ImageOptionalHeader {"
  echo "  Magic: $magic"
  echo "  Characteristics [ (0x0)"
  for c in $chars; do echo "    IMAGE_DLL_CHARACTERISTICS_$c (0x0)"; done
  echo "  ]"
  echo "  DataDirectory {"
  echo "    BaseRelocationTableRVA: $reloc_rva"
  echo "    BaseRelocationTableSize: $relocs"
  echo "  }"
  echo "}"
  ;;
--coff-basereloc)
  eval "types=\"\${RELOC_TYPES_$name-DIR64,ABSOLUTE}\""
  echo "BaseReloc ["
  IFS=,
  for t in $types; do printf '  Entry {\n    Type: %s\n    Address: 0x1000\n  }\n' "$t"; done
  echo "]"
  ;;
--coff-imports)
  eval "imports=\"\${IMPORTS_$name-kernel32.dll ADVAPI32.dll api-ms-win-crt-heap-l1-1-0.dll}\""
  eval "delay=\"\${DELAY_$name-}\""
  for dll in $imports; do printf 'Import {\n  Name: %s\n  Symbol: f (0)\n}\n' "$dll"; done
  for dll in $delay; do printf 'DelayImport {\n  Name: %s\n  Symbol: f (0)\n}\n' "$dll"; done
  ;;
esac
STUB
  chmod +x "$bin"/*
  PATH="$bin:$PATH"

  export TREE="$BATS_TEST_TMPDIR/tree"
  mkdir -p "$TREE"
  for program in Path Bin_kubetail_local_server.exe; do
    printf 'MZ\220\000' >"$TREE/$program"
  done
  amd64="$BATS_TEST_TMPDIR/kubetail-desktop-1.0.0-windows-amd64.msi"
  arm64="$BATS_TEST_TMPDIR/kubetail-desktop-1.0.0-windows-arm64.msi"
  : >"$amd64"
  : >"$arm64"
}

check() {
  run bash "$(dirname "$BATS_TEST_FILENAME")/check-windows-hardening.sh" "$@"
}

@test "MSIs whose binaries are hardened and import only listed DLLs pass, whatever their case" {
  check "$amd64" "$arm64"
  [ "$status" -eq 0 ]
  [[ "$output" == *"$amd64: each PE file has ASLR"* ]]
  [[ "$output" == *"$arm64: each PE file has ASLR"* ]]
}

@test "a binary built without ASLR, its 64-bit range or DEP fails" {
  for missing in DYNAMIC_BASE HIGH_ENTROPY_VA NX_COMPAT; do
    chars=""
    for flag in DYNAMIC_BASE HIGH_ENTROPY_VA NX_COMPAT; do
      [ "$flag" = "$missing" ] || chars="$chars $flag"
    done
    CHARS_Bin_kubetail_local_server_exe=$chars check "$amd64"
    [ "$status" -eq 1 ]
    [[ "$output" == *"Bin_kubetail_local_server.exe in $amd64 is not built with $missing"* ]]
  done
}

@test "a binary that is not a PE32+ image fails" {
  MAGIC_Bin_kubetail_local_server_exe=0x10B check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"Bin_kubetail_local_server.exe in $amd64 is not a PE32+ image"* ]]
}

@test "a binary without LARGE_ADDRESS_AWARE fails" {
  FILE_Path=EXECUTABLE_IMAGE check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"Path in $amd64 is not built with LARGE_ADDRESS_AWARE"* ]]
}

@test "a binary without base relocations fails" {
  RELOCS_Path=0x0 check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"Path in $amd64 has no base relocations"* ]]

  RELOC_RVA_Path=0x0 check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"Path in $amd64 has no base relocations"* ]]
}

@test "a relocation table without a DIR64 relocation fails" {
  for types in "" "ABSOLUTE,ABSOLUTE" "unknown (6)" "HIGHLOW"; do
    RELOC_TYPES_Path=$types check "$amd64"
    [ "$status" -eq 1 ]
    [[ "$output" == *"llvm-readobj lists no DIR64 base relocation in Path in $amd64"* ]]
  done
}

@test "a DLL outside the list fails, imported or delay-loaded" {
  IMPORTS_Path="kernel32.dll WebView2Loader.dll" check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"Path in $amd64 imports webview2loader.dll, which is not on the list of Windows DLLs"* ]]

  DELAY_Path=version.dll check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"imports version.dll"* ]]

  IMPORTS_Path="kernel32.dll ext-ms-win-ntuser-window-l1-1-0.dll" check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"imports ext-ms-win-ntuser-window-l1-1-0.dll"* ]]
}

@test "an API set outside the list fails" {
  IMPORTS_Path="kernel32.dll api-ms-win-core-file-l1-1-0.dll" check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"Path in $amd64 imports api-ms-win-core-file-l1-1-0.dll, which is not on the list of Windows DLLs"* ]]
}

@test "a binary that lists no import fails" {
  IMPORTS_Path="" check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"llvm-readobj lists no DLL that Path in $amd64 imports"* ]]
}

@test "every PE file is checked, not only the two programs" {
  printf 'MZ\220\000' >"$TREE/helper.dll"
  IMPORTS_helper_dll=evil.dll check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"helper.dll in $amd64 imports evil.dll"* ]]
}

@test "an MSI missing a program, or holding one that is not a PE file, fails" {
  echo "not a program" >"$TREE/Path"
  check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"$amd64 holds no PE file Path"* ]]

  rm "$TREE/Bin_kubetail_local_server.exe"
  printf 'MZ\220\000' >"$TREE/Path"
  check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"$amd64 holds no PE file Bin_kubetail_local_server.exe"* ]]
}

@test "an inspection that fails fails the check" {
  FAIL=unpack check "$amd64"
  [ "$status" -eq 1 ]
  [[ "$output" == *"7z cannot unpack $amd64"* ]]

  for what in --file-headers --coff-basereloc --coff-imports; do
    FAIL=$what check "$amd64"
    [ "$status" -eq 1 ]
    [[ "$output" == *"llvm-readobj cannot read"* ]]
  done
}

@test "a file that is not a .msi fails" {
  exe="$BATS_TEST_TMPDIR/kubetail-desktop.exe"
  : >"$exe"
  check "$exe"
  [ "$status" -eq 1 ]
  [[ "$output" == *"$exe is not a .msi"* ]]
}

@test "no MSI is a usage error" {
  check
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}
