#!/usr/bin/env bash
# Usage: check-linux-hardening.sh <package>...
#
# Fails unless every ELF file in each .deb or .rpm is built with the exploit
# mitigations its toolchain gives, and no file installs set-id or with a
# capability. Cluster data, log lines and model output are attacker-controlled
# text, and these make a memory-safety bug in reading it harder to turn into
# code execution (docs/security/2026-12-15-exploit-mitigations-of-the-linux-packages.md).
#
# Each ELF file:
#
# - is a PIE: of type DYN, with the PIE flag;
# - has full RELRO: a GNU_RELRO segment, with every symbol bound at load;
# - has a GNU_STACK segment that is RW, so its stack is not executable;
# - has no RPATH or RUNPATH.
#
# No file in its listing is setuid or setgid, an rpm gives no file a
# capability, and no maintainer script names setcap, chmod or chown: a .deb
# cannot carry a capability itself, so only a script could add one. A script
# that changes a mode by another command, such as dpkg-statoverride, is not
# seen: the installed modes are not checked.
#
# It checks our own build for a regression, not a package crafted to fool it,
# and fails closed when a tool cannot read what it checks. Each package must
# hold the four programs, so a moved one cannot leave nothing to check.
# check-builds-desktop.yml runs it daily and release-desktop.yml on the
# packages that ship, each on both architectures'. It needs readelf, dpkg-deb,
# rpm and bsdtar.
set -euo pipefail

if [ "$#" -eq 0 ]; then
  echo "usage: check-linux-hardening.sh <package>..." >&2
  exit 2
fi

programs="usr/bin/kubetail-desktop
usr/bin/kubetail-local-server
usr/lib/kubetail-desktop/bwrap
usr/lib/kubetail-desktop/pasta"

fail() {
  echo "$1" >&2
  exit 1
}

# Each inspection's output is read only after readelf succeeded, so a file
# readelf cannot read fails the check rather than reading as a clean one.
check_elf() {
  local path=$1 name=$2 header dynamic segments stack
  header=$(readelf -hW "$path") || fail "readelf cannot read the header of $name"
  grep -qE '^ *Type: +DYN ' <<<"$header" || fail "$name is not a PIE: its type is not DYN"

  dynamic=$(readelf -dW "$path") || fail "readelf cannot read the dynamic section of $name"
  grep -qE '\(FLAGS_1\) +Flags:.* PIE( |$)' <<<"$dynamic" || fail "$name is not a PIE: it lacks the PIE flag"
  grep -qE '\(BIND_NOW\)|\(FLAGS\) .*BIND_NOW|\(FLAGS_1\) +Flags:.* NOW( |$)' <<<"$dynamic" ||
    fail "$name binds symbols lazily, so its RELRO is partial"
  if grep -E '\((RPATH|RUNPATH)\)' <<<"$dynamic" >&2; then
    fail "$name has a library search path"
  fi

  segments=$(readelf -lW "$path") || fail "readelf cannot read the program headers of $name"
  grep -qE '^ *GNU_RELRO ' <<<"$segments" || fail "$name has no GNU_RELRO segment, so no RELRO"
  # Without a GNU_STACK segment the kernel may make the stack executable. Its
  # flags are one field, RW, or two when spaced as "R E".
  stack=$(grep -E '^ *GNU_STACK ' <<<"$segments") || fail "$name has no GNU_STACK segment, so its stack may be executable"
  awk '{ exit !(NF == 8 && $7 == "RW") }' <<<"$stack" || fail "$name's stack is not RW alone: $stack"
}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

n=0
for package; do
  n=$((n + 1))
  tree=$work/$n/tree
  mkdir -p "$tree"
  # The modes and capabilities are read from the package, not the unpacked
  # files, which an unprivileged unpack can change.
  case "$package" in
  *.deb)
    dpkg-deb -x "$package" "$tree" || fail "dpkg-deb cannot unpack $package"
    files=$(dpkg-deb -c "$package") || fail "dpkg-deb cannot list $package"
    dpkg-deb -e "$package" "$work/$n/control" || fail "dpkg-deb cannot unpack the control files of $package"
    scripts=$(cd "$work/$n/control" && for script in preinst postinst prerm postrm config; do
      if [ -e "$script" ]; then
        cat "$script" || exit 1
      fi
    done) || fail "cannot read the maintainer scripts of $package"
    ;;
  *.rpm)
    # Not rpm2cpio: rpm 4.18's, on Ubuntu 24.04, fails a package without the
    # payload size tag, which Tauri's rpm writer leaves out.
    bsdtar -xf "$package" -C "$tree" || fail "bsdtar cannot unpack $package"
    files=$(rpm -qp --nosignature --qf '[%{FILEMODES:perms} %{FILENAMES}\n]' "$package") ||
      fail "rpm cannot list $package"
    caps=$(rpm -qp --nosignature --qf '[%{FILECAPS}\t%{FILENAMES}\n]' "$package") ||
      fail "rpm cannot list the capabilities of $package"
    # rpm prints (none) for a package without the tag, and nothing for a file
    # without a capability in one with it.
    if grep -vE '^(\(none\))?'$'\t' <<<"$caps" >&2; then
      fail "$package gives a file a capability"
    fi
    scripts=$(rpm -qp --nosignature --scripts "$package") || fail "rpm cannot read the scriptlets of $package"
    ;;
  *) fail "$package is neither a .deb nor a .rpm" ;;
  esac

  # Each line starts with the mode as ls prints it: setuid shows in the user's
  # execute place, setgid in the group's.
  if grep -E '^(...|......)[sS]' <<<"$files" >&2; then
    fail "$package installs a file setuid or setgid"
  fi
  if grep -nwE 'setcap|chmod|chown' <<<"$scripts" >&2; then
    fail "a maintainer script of $package can change a file's mode, owner or capabilities"
  fi

  # An ELF file is told by its magic number. find hands each path over as an
  # argument of its own, and od fails on a file it cannot read.
  elves=$(find "$tree" -type f -exec sh -c '
    for path; do
      magic=$(od -An -tx1 -N4 -- "$path") || exit 1
      if [ "$(printf "%s" "$magic" | tr -d " \n")" = 7f454c46 ]; then
        printf "%s\n" "$path"
      fi
    done' sh {} +) || fail "od cannot read every file in $package"

  while IFS= read -r program; do
    grep -qxF -- "$tree/$program" <<<"$elves" || fail "$package holds no ELF file at /$program"
  done <<<"$programs"
  while IFS= read -r path; do
    check_elf "$path" "/${path#"$tree/"} in $package"
  done <<<"$elves"
  echo "$package: each ELF file is a PIE with full RELRO, a non-executable stack and no library search path, and no file is listed set-id or given a capability"
done
