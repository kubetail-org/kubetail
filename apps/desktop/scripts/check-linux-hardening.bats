#!/usr/bin/env bats

# readelf, dpkg-deb, rpm, rpm2cpio and cpio are stubbed, so the checks run on
# any OS. Either package unpacks to the tree under $TREE, whose programs are
# files that start with ELF's magic number. readelf describes a hardened
# binary unless a variable named for the file, its dashes as underscores, says
# otherwise: TYPE_<name>, FLAGS_<name>, FLAGS1_<name>, DYNAMIC_<name> (a
# line added to the dynamic section), RELRO_<name> and STACK_<name> (each
# none to leave the segment out). MODE is bwrap's mode in the package's
# listing, CAPS its capability in the rpm, SCRIPT a maintainer script's text.
# FAIL names a tool, by what it reads, that exits nonzero with no output.

setup() {
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  cat >"$bin/readelf" <<'STUB'
#!/bin/sh
[ "${FAIL-}" != "$1" ] || exit 1
name=$(basename "$2" | tr - _)
case "$1" in
-hW)
  eval "type=\${TYPE_$name-DYN}"
  echo "  Type:                              $type (Position-Independent Executable file)"
  ;;
-dW)
  eval "flags=\${FLAGS_$name-BIND_NOW} flags1=\${FLAGS1_$name-NOW PIE} dynamic=\${DYNAMIC_$name-}"
  echo " 0x0000000000000001 (NEEDED)             Shared library: [libc.so.6]"
  [ -z "$flags" ] || echo " 0x000000000000001e (FLAGS)              $flags"
  echo " 0x000000006ffffffb (FLAGS_1)            Flags: $flags1"
  [ -z "$dynamic" ] || echo "$dynamic"
  ;;
-lW)
  eval "relro=\${RELRO_$name-R  } stack=\${STACK_$name-RW }"
  echo "  LOAD           0x000000 0x0000000000000000 0x0000000000000000 0x0010 0x0010 R E 0x1000"
  [ "$relro" = none ] || echo "  GNU_RELRO      0x014910 0x0000000000015910 0x0000000000015910 0x0006f0 0x0006f0 $relro 0x1"
  [ "$stack" = none ] || echo "  GNU_STACK      0x000000 0x0000000000000000 0x0000000000000000 0x000000 0x000000 $stack 0x10"
  ;;
esac
STUB
  cat >"$bin/dpkg-deb" <<'STUB'
#!/bin/sh
case "$1" in
-x)
  [ "${FAIL-}" != unpack ] || exit 1
  cp -R "$TREE/." "$3"
  ;;
-c)
  [ "${FAIL-}" != list ] || exit 1
  echo "drwxr-xr-x root/root         0 2026-12-15 04:57 ./usr/bin/"
  echo "-rwxr-xr-x root/root   1000000 2026-12-15 04:57 ./usr/bin/kubetail-desktop"
  echo "${MODE--rwxr-xr-x} root/root    101304 2026-12-15 04:57 ./usr/lib/kubetail-desktop/bwrap"
  ;;
-e)
  [ "${FAIL-}" != scripts ] || exit 1
  mkdir -p "$3"
  # A directory stands in for a script that cannot be read, even by root.
  if [ "${FAIL-}" = postinst ]; then
    mkdir "$3/postinst"
  else
    printf '#!/bin/sh\n%s\n' "${SCRIPT-apparmor_parser --replace /etc/apparmor.d/x}" >"$3/postinst"
  fi
  : >"$3/control"
  ;;
esac
STUB
  cat >"$bin/rpm" <<'STUB'
#!/bin/sh
case "$*" in
*FILEMODES*)
  [ "${FAIL-}" != list ] || exit 1
  echo "-rwxr-xr-x /usr/bin/kubetail-desktop"
  echo "${MODE--rwxr-xr-x} /usr/lib/kubetail-desktop/bwrap"
  ;;
*FILECAPS*)
  [ "${FAIL-}" != capabilities ] || exit 1
  printf '(none)\t/usr/bin/kubetail-desktop\n'
  printf '%s\t/usr/lib/kubetail-desktop/bwrap\n' "${CAPS-(none)}"
  ;;
*--scripts*)
  [ "${FAIL-}" != scripts ] || exit 1
  [ -z "${SCRIPT-}" ] || printf 'postinstall scriptlet (using /bin/sh):\n%s\n' "$SCRIPT"
  ;;
esac
STUB
  printf '#!/bin/sh\n[ "${FAIL-}" != unpack ] || exit 1\ncat >/dev/null\n' >"$bin/rpm2cpio"
  printf '#!/bin/sh\ncp -R "$TREE/." .\n' >"$bin/cpio"
  chmod +x "$bin"/*
  PATH="$bin:$PATH"

  export TREE="$BATS_TEST_TMPDIR/tree"
  mkdir -p "$TREE/usr/bin" "$TREE/usr/lib/kubetail-desktop" "$TREE/usr/share/doc/kubetail-desktop"
  for program in usr/bin/kubetail-desktop usr/bin/kubetail-local-server \
    usr/lib/kubetail-desktop/bwrap usr/lib/kubetail-desktop/pasta; do
    printf '\177ELF\002\001\001' >"$TREE/$program"
  done
  echo "notices" >"$TREE/usr/share/doc/kubetail-desktop/THIRD_PARTY_NOTICES.md"

  deb="$BATS_TEST_TMPDIR/kubetail-desktop-1.2.3-linux-amd64.deb"
  rpm="$BATS_TEST_TMPDIR/kubetail-desktop-1.2.3-linux-amd64.rpm"
  : >"$deb"
  : >"$rpm"
}

check() {
  run bash "$(dirname "$BATS_TEST_FILENAME")/check-linux-hardening.sh" "$@"
}

@test "packages whose binaries are hardened pass" {
  check "$deb" "$rpm"
  [ "$status" -eq 0 ]
  [[ "$output" == *"$deb: each ELF file is a PIE with full RELRO"* ]]
  [[ "$output" == *"$rpm: each ELF file is a PIE with full RELRO"* ]]
}

@test "a binary that is not a PIE fails" {
  TYPE_kubetail_local_server=EXEC check "$deb"
  [ "$status" -eq 1 ]
  [[ "$output" == *"/usr/bin/kubetail-local-server in $deb is not a PIE"* ]]
  FLAGS1_pasta=NOW check "$rpm"
  [ "$status" -eq 1 ]
  [[ "$output" == *"/usr/lib/kubetail-desktop/pasta in $rpm is not a PIE: it lacks the PIE flag"* ]]
}

@test "a binary bound lazily fails, and either flag binds it at load" {
  FLAGS_bwrap= FLAGS1_bwrap=PIE check "$deb"
  [ "$status" -eq 1 ]
  [[ "$output" == *"bwrap in $deb binds symbols lazily"* ]]
  FLAGS_bwrap= check "$deb"
  [ "$status" -eq 0 ]
  FLAGS1_bwrap=PIE check "$deb"
  [ "$status" -eq 0 ]
}

@test "a binary with no GNU_RELRO segment fails" {
  RELRO_kubetail_desktop=none check "$deb"
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubetail-desktop in $deb has no GNU_RELRO segment"* ]]
}

@test "a binary whose stack is executable or unstated fails" {
  STACK_pasta=RWE check "$deb"
  [ "$status" -eq 1 ]
  [[ "$output" == *"pasta in $deb's stack is not RW alone"* ]]
  STACK_pasta=none check "$deb"
  [ "$status" -eq 1 ]
  [[ "$output" == *"pasta in $deb has no GNU_STACK segment"* ]]
}

@test "a binary with a library search path fails" {
  for tag in RPATH RUNPATH; do
    DYNAMIC_bwrap=" 0x000000000000001d ($tag)            Library runpath: [/usr/lib/kubetail-desktop]" check "$rpm"
    [ "$status" -eq 1 ]
    [[ "$output" == *"bwrap in $rpm has a library search path"* ]]
    [[ "$output" == *"($tag)"* ]]
  done
}

@test "every ELF file is checked, not only the four programs" {
  printf '\177ELF\002\001\001' >"$TREE/usr/lib/kubetail-desktop/helper"
  TYPE_helper=EXEC check "$deb"
  [ "$status" -eq 1 ]
  [[ "$output" == *"/usr/lib/kubetail-desktop/helper in $deb is not a PIE"* ]]
}

@test "a package missing a program, or holding one that is not ELF, fails" {
  echo "#!/bin/sh" >"$TREE/usr/bin/kubetail-local-server"
  check "$deb"
  [ "$status" -eq 1 ]
  [[ "$output" == *"$deb holds no ELF file at /usr/bin/kubetail-local-server"* ]]
  rm "$TREE/usr/bin/kubetail-local-server"
  check "$rpm"
  [ "$status" -eq 1 ]
  [[ "$output" == *"$rpm holds no ELF file at /usr/bin/kubetail-local-server"* ]]
}

@test "a file installed setuid or setgid fails" {
  for mode in -rwsr-xr-x -rwSr--r-- -rwxr-sr-x -rwxr-Sr-x; do
    for package in "$deb" "$rpm"; do
      MODE=$mode check "$package"
      [ "$status" -eq 1 ]
      [[ "$output" == *"$package installs a file setuid or setgid"* ]]
    done
  done
}

@test "a file given a capability by the rpm fails" {
  CAPS=cap_net_admin=ep check "$rpm"
  [ "$status" -eq 1 ]
  [[ "$output" == *"$rpm gives a file a capability"* ]]
  CAPS= check "$rpm"
  [ "$status" -eq 0 ]
}

@test "a maintainer script that can change a mode, owner or capability fails" {
  for command in "setcap cap_net_admin=ep /usr/lib/kubetail-desktop/pasta" \
    "chmod u+s /usr/lib/kubetail-desktop/bwrap" "chown root /usr/lib/kubetail-desktop/bwrap"; do
    for package in "$deb" "$rpm"; do
      SCRIPT=$command check "$package"
      [ "$status" -eq 1 ]
      [[ "$output" == *"a maintainer script of $package can change"* ]]
    done
  done
}

@test "an inspection that fails fails the check" {
  for what in -hW -dW -lW; do
    FAIL=$what check "$deb"
    [ "$status" -eq 1 ]
    [[ "$output" == *"readelf cannot read"* ]]
  done
  for what in unpack list scripts; do
    FAIL=$what check "$deb"
    [ "$status" -eq 1 ]
    [[ "$output" == *"cannot"* ]]
  done
  for what in unpack list capabilities scripts; do
    FAIL=$what check "$rpm"
    [ "$status" -eq 1 ]
    [[ "$output" == *"cannot"* ]]
  done
}

@test "a maintainer script that cannot be read fails, though a later one is absent" {
  FAIL=postinst check "$deb"
  [ "$status" -eq 1 ]
  [[ "$output" == *"cannot read the maintainer scripts of $deb"* ]]
}

@test "a file that is neither a .deb nor a .rpm fails" {
  : >"$BATS_TEST_TMPDIR/kubetail.pkg.tar.zst"
  check "$BATS_TEST_TMPDIR/kubetail.pkg.tar.zst"
  [ "$status" -eq 1 ]
  [[ "$output" == *"is neither a .deb nor a .rpm"* ]]
}

@test "no package is a usage error" {
  check
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}
