#!/usr/bin/env bats

setup() {
  script="$(cd "$(dirname "$BATS_TEST_FILENAME")" && pwd)/check-signing-policy-current.sh"
  dir=$BATS_TEST_TMPDIR
  export GIT_CONFIG_GLOBAL=$dir/gitconfig GIT_CONFIG_NOSYSTEM=1
  git config --global user.email test@example.com
  git config --global user.name test
  git config --global init.defaultBranch main
  # Shallow fetches from a local path need the file protocol.
  git config --global protocol.file.allow always
  git init -q --bare "$dir/remote.git"
  git clone -q "$dir/remote.git" "$dir/main" 2>/dev/null
  cd "$dir/main"
  echo '{"current": {}, "previous": {}}' >release-keys.json
  echo readme >README.md
  git add -A
  git commit -qm keys
  git push -q origin main
  run_sha=$(git rev-parse HEAD)
  git clone -q --depth=1 "file://$dir/remote.git" "$dir/run" 2>/dev/null
}

check() {
  run bash -c 'cd "$1" && bash "$2" "$3"' _ "$dir/run" "$script" "$1"
}

@test "a run on main's head passes" {
  check "$run_sha"
  [ "$status" -eq 0 ]
}

@test "check_signing_policy_current_refuses_a_revoked_release_key" {
  echo '{"current": {}}' >release-keys.json
  git commit -qam "remove the previous release key"
  git push -q origin main
  check "$run_sha"
  [ "$status" -eq 1 ]
  [[ "$output" == *"signing policy changed on main"* ]]
  [[ "$output" == *release-keys.json* ]]
}

@test "a later commit to main that touches no policy path passes" {
  echo more >>README.md
  git commit -qam readme
  git push -q origin main
  check "$run_sha"
  [ "$status" -eq 0 ]
}

@test "a change to a signing script, the workflow or the app's verifier fails" {
  for path in scripts/lib/x.sh scripts/sign-update-manifest.sh apps/desktop/src-tauri/update-keys.json \
    .github/workflows/publish-desktop-updates.yml apps/desktop/src-tauri/examples/verify_update_envelope.rs \
    apps/desktop/src-tauri/src/updater/manifest.rs apps/desktop/src-tauri/src/updater/dsse.rs \
    apps/desktop/src-tauri/Cargo.toml apps/desktop/src-tauri/Cargo.lock \
    scripts/check-release-published.sh scripts/verify-release-statement.sh; do
    mkdir -p "$(dirname "$path")"
    echo x >>"$path"
    git add -A
    git commit -qm "$path"
    git push -q origin main
    check "$run_sha"
    [ "$status" -eq 1 ]
    [[ "$output" == *"$path"* ]]
    git reset -q --hard "$run_sha"
    git push -qf origin main
  done
}

@test "a change to the cli's workflow, keys or verifier fails" {
  for path in .github/workflows/publish-cli-updates.yml cli/internal/updatecheck/update-keys.json \
    .github/actions/setup-environment/action.yml \
    cli/internal/updatecheck/verify.go cli/internal/updatecheck/install_channel.go \
    cli/internal/updatecheck/cmd/verify-update-envelope/main.go cli/go.mod cli/go.sum; do
    mkdir -p "$(dirname "$path")"
    echo x >>"$path"
    git add -A
    git commit -qm "$path"
    git push -q origin main
    check "$run_sha"
    [ "$status" -eq 1 ]
    [[ "$output" == *"$path"* ]]
    git reset -q --hard "$run_sha"
    git push -qf origin main
  done
}

@test "a change to the cli verifier's tests or fixtures passes" {
  for path in cli/internal/updatecheck/verify_test.go cli/internal/updatecheck/testdata/first.json \
    cli/internal/updatecheck/cmd/verify-update-envelope/main_test.go cli/cmd/root.go; do
    mkdir -p "$(dirname "$path")"
    echo x >>"$path"
    git add -A
    git commit -qm "$path"
    git push -q origin main
  done
  check "$run_sha"
  [ "$status" -eq 0 ]
}

@test "an unreachable remote fails" {
  check "$run_sha"
  [ "$status" -eq 0 ]
  rm -rf "$dir/remote.git"
  check "$run_sha"
  [ "$status" -ne 0 ]
}
