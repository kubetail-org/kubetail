#!/usr/bin/env bats

# A copy of the scripts in a scratch repo, with the real template, run on a
# stand-in vendored source archive. A fake docker first on PATH appends each
# call's arguments to $CALLS, on one line, and for the rpmbuild run drops an
# .rpm under the host directory mounted at /build, beside a read-only module
# cache, as Go leaves one. Archive paths are relative to the scratch
# directory, since Git for Windows' tar reads a drive letter as a remote host.
setup() {
  command -v envsubst >/dev/null || skip "needs envsubst"
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/apps/desktop/scripts" "$repo/.github/ci-config/copr"
  cp "$scripts/build-copr-package.sh" "$scripts/render-copr-spec.sh" "$repo/apps/desktop/scripts/"
  cp "$scripts/../../../.github/ci-config/copr/kubetail-desktop.spec.tmpl" "$repo/.github/ci-config/copr/"

  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  export CALLS="$BATS_TEST_TMPDIR/calls"
  : >"$CALLS"
  cat >"$bin/docker" <<'EOF'
#!/usr/bin/env bash
line="$*"
echo "${line//$'\n'/ }" >>"$CALLS"
if [[ "$line" == *" rpmbuild "* ]]; then
  previous=
  for arg in "$@"; do
    if [ "$previous" = -v ] && [[ "$arg" == *:/build ]]; then
      mkdir -p "${arg%:/build}/RPMS/x86_64"
      : >"${arg%:/build}/RPMS/x86_64/kubetail-desktop-1.2.3-1.x86_64.rpm"
      mkdir -p "${arg%:/build}/home/go/pkg/mod/m@v1"
      : >"${arg%:/build}/home/go/pkg/mod/m@v1/m.go"
      chmod -R a-w "${arg%:/build}/home/go"
    fi
    previous="$arg"
  done
fi
EOF
  chmod +x "$bin/docker"
  cd "$BATS_TEST_TMPDIR"
}

# archive <version>: writes kubetail-desktop-<version>-vendored.tar.gz, which
# holds only what render-copr-spec.sh reads.
archive() {
  local tree="src/kubetail-desktop-$1/apps/desktop"
  mkdir -p "src/kubetail-desktop-$1/local-server" "$tree/src-tauri"
  printf 'module m\n\ngo 1.26.11\n' >"src/kubetail-desktop-$1/local-server/go.mod"
  printf '[toolchain]\nchannel = "1.99.1"\n' >"$tree/src-tauri/rust-toolchain.toml"
  (cd src && tar -czf "../kubetail-desktop-$1-vendored.tar.gz" "kubetail-desktop-$1")
}

build() {
  PATH="$bin:$PATH" run bash "$repo/apps/desktop/scripts/build-copr-package.sh" "$@"
}

@test "a missing argument fails with the usage" {
  archive 1.2.3
  build fedora:latest kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: build-copr-package.sh <image> <archive> <out dir>"* ]]
  [ ! -s "$CALLS" ]
}

@test "an archive by another name fails" {
  : >other.tar.gz
  build fedora:latest other.tar.gz out
  [ "$status" -eq 1 ]
  [[ "$output" == *"not a kubetail-desktop vendored source archive: other.tar.gz"* ]]
  [ ! -s "$CALLS" ]
}

@test "it installs the BuildRequires in the image given" {
  archive 1.2.3
  build fedora:rawhide kubetail-desktop-1.2.3-vendored.tar.gz out
  [ "$status" -eq 0 ]
  first="$(head -n 1 "$CALLS")"
  [[ "$first" == "run --name kubetail-desktop-copr-build "* ]]
  [[ "$first" == *":/specs:ro fedora:rawhide bash "* ]]
  [[ "$first" == *"rpmspec -q --buildrequires"* ]]
}

@test "it builds with no network, no Go proxy and as this user" {
  archive 1.2.3
  build fedora:latest kubetail-desktop-1.2.3-vendored.tar.gz out
  [ "$status" -eq 0 ]
  rpmbuild="$(grep ' rpmbuild ' "$CALLS")"
  [[ "$rpmbuild" == "run --rm --network none --user $(id -u):$(id -g) "* ]]
  [[ "$rpmbuild" == *" -e GOPROXY=off "* ]]
  [[ "$rpmbuild" == *" kubetail-desktop-copr-build rpmbuild -bb "* ]]
}

@test "the .rpm ends up in the out dir" {
  archive 1.2.3
  build fedora:latest kubetail-desktop-1.2.3-vendored.tar.gz out/copr
  [ "$status" -eq 0 ]
  [ -f out/copr/kubetail-desktop-1.2.3-1.x86_64.rpm ]
}

@test "it removes its build tree, read-only module cache and all" {
  archive 1.2.3
  mkdir tmp
  TMPDIR="$BATS_TEST_TMPDIR/tmp" build fedora:latest kubetail-desktop-1.2.3-vendored.tar.gz out
  [ "$status" -eq 0 ]
  [ -z "$(ls -A tmp)" ]
}
