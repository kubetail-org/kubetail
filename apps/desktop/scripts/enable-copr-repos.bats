#!/usr/bin/env bats

# The script runs on a scratch root holding only etc/os-release, with a fake
# dnf first on PATH that appends each call's arguments to $CALLS.
setup() {
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  root="$BATS_TEST_TMPDIR/root"
  mkdir -p "$root/etc/yum.repos.d"
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  export CALLS="$BATS_TEST_TMPDIR/calls"
  : >"$CALLS"
  cat >"$bin/dnf" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$CALLS"
EOF
  chmod +x "$bin/dnf"
}

# os_release <ID> <VERSION_ID>
os_release() {
  printf 'ID=%s\nVERSION_ID=%s\n' "$1" "$2" >"$root/etc/os-release"
}

enable() {
  PATH="$bin:$PATH" run bash "$scripts/enable-copr-repos.sh" "$root"
}

@test "centos installs epel-release and enables crb" {
  os_release centos 10
  enable
  [ "$status" -eq 0 ]
  grep -qxF "install -y dnf-plugins-core epel-release" "$CALLS"
  grep -qxF "config-manager --set-enabled crb" "$CALLS"
  [ -z "$(ls "$root/etc/yum.repos.d")" ]
}

@test "mageia writes the kubetail/rust and kubetail/golang repositories" {
  os_release mageia 10
  enable
  [ "$status" -eq 0 ]
  for project in rust golang; do
    repo="$root/etc/yum.repos.d/copr-kubetail-$project.repo"
    grep -qxF "[copr-kubetail-$project]" "$repo"
    grep -qxF "baseurl=https://download.copr.fedorainfracloud.org/results/kubetail/$project/mageia-10-\$basearch/" "$repo"
    grep -qxF "gpgcheck=1" "$repo"
    grep -qxF "gpgkey=https://download.copr.fedorainfracloud.org/results/kubetail/$project/pubkey.gpg" "$repo"
  done
  [ ! -s "$CALLS" ]
}

@test "fedora runs no dnf and writes nothing" {
  os_release fedora 43
  enable
  [ "$status" -eq 0 ]
  [ ! -s "$CALLS" ]
  [ -z "$(ls "$root/etc/yum.repos.d")" ]
}
