#!/usr/bin/env bats

setup() {
  command -v gpg >/dev/null || skip "no gpg"
  dir=$BATS_TEST_TMPDIR
  script="$(dirname "$BATS_TEST_FILENAME")/sign-release-gpg.sh"
  echo "a list to sign" >"$dir/SHA256SUMS"
  echo "another list" >"$dir/SHA512SUMS"
}

# fpr <record> <key>: the fingerprint of the key's first pub or sub record.
fpr() {
  gpg --batch --with-colons --list-keys "$2" | awk -F: -v rec="$1" '$1 == rec { r = 1; next } r && $1 == "fpr" { print $10; exit }'
}

# bot_key [<name>]: an Ed25519 bot key, a primary key that only certifies and
# a subkey that signs, with a passphrase, made in a home of the test's own.
# Exports the subkey's secret alone, and pins the primary in release-keys.json.
bot_key() {
  local name=${1:-bot}
  # Git Bash on Windows cannot set a mode in mkdir; gpg only warns about one.
  export GNUPGHOME="$dir/$name"
  mkdir "$GNUPGHOME"
  gpg --batch --quiet --pinentry-mode loopback --passphrase secret \
    --quick-gen-key "Bot <$name@kubetail.invalid>" ed25519 cert never
  PRIMARY=$(fpr pub "$name@kubetail.invalid")
  gpg --batch --quiet --pinentry-mode loopback --passphrase secret --quick-add-key "$PRIMARY" ed25519 sign never
  GPG_FINGERPRINT=$(fpr sub "$PRIMARY")
  GPG_SIGNING_KEY=$(gpg --batch --pinentry-mode loopback --passphrase secret --armor --export-secret-subkeys "$GPG_FINGERPRINT!")
  gpg --batch --armor --export "$PRIMARY" >"$dir/$name.pub.asc"
  gpgconf --kill gpg-agent
  unset GNUPGHOME
  printf '{"gpg": "%s"}\n' "$PRIMARY" >"$dir/release-keys.json"
  export GPG_FINGERPRINT GPG_SIGNING_KEY GPG_PASSPHRASE=secret PRIMARY
  export KUBETAIL_RELEASE_KEYS="$dir/release-keys.json"
}

# gpg_verifies <file>: whether <file>.asc verifies against the bot's public key.
gpg_verifies() {
  local home="$dir/verify"
  mkdir -p "$home"
  GNUPGHOME=$home gpg --batch --quiet --import "$dir/bot.pub.asc"
  GNUPGHOME=$home gpg --batch --verify "$1.asc" "$1"
}

@test "each list is signed with the bot's signing subkey" {
  bot_key
  run bash "$script" "$dir/SHA256SUMS" "$dir/SHA512SUMS"
  [ "$status" -eq 0 ]
  gpg_verifies "$dir/SHA256SUMS"
  gpg_verifies "$dir/SHA512SUMS"
  head -1 "$dir/SHA256SUMS.asc" | grep -q 'BEGIN PGP SIGNATURE'
}

@test "a primary key that signs itself signs" {
  export GNUPGHOME="$dir/single"
  mkdir "$GNUPGHOME"
  gpg --batch --quiet --pinentry-mode loopback --passphrase secret \
    --quick-gen-key 'Bot <single@kubetail.invalid>' ed25519 sign never
  GPG_FINGERPRINT=$(fpr pub single@kubetail.invalid)
  GPG_SIGNING_KEY=$(gpg --batch --pinentry-mode loopback --passphrase secret --armor --export-secret-keys "$GPG_FINGERPRINT")
  gpgconf --kill gpg-agent
  unset GNUPGHOME
  printf '{"gpg": "%s"}\n' "$GPG_FINGERPRINT" >"$dir/release-keys.json"
  KUBETAIL_RELEASE_KEYS="$dir/release-keys.json" GPG_SIGNING_KEY=$GPG_SIGNING_KEY \
    GPG_PASSPHRASE=secret GPG_FINGERPRINT=$GPG_FINGERPRINT run bash "$script" "$dir/SHA256SUMS"
  [ "$status" -eq 0 ]
  [ -s "$dir/SHA256SUMS.asc" ]
}

@test "the key is gone when the script ends" {
  bot_key
  run bash "$script" "$dir/SHA256SUMS"
  [ "$status" -eq 0 ]
  [ -z "$(gpg --batch --with-colons --list-secret-keys "$GPG_FINGERPRINT" 2>/dev/null)" ]
}

@test "sign_release_gpg_refuses_a_key_under_another_primary" {
  bot_key other
  local pinned=$PRIMARY
  bot_key
  printf '{"gpg": "%s"}\n' "$pinned" >"$dir/release-keys.json"
  run bash "$script" "$dir/SHA256SUMS"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not a signing key of the GPG key"* ]]
  [ ! -e "$dir/SHA256SUMS.asc" ]
}

@test "a fingerprint naming the certify-only primary is refused" {
  bot_key
  GPG_FINGERPRINT=$PRIMARY run bash "$script" "$dir/SHA256SUMS"
  [ "$status" -eq 1 ]
  [ ! -e "$dir/SHA256SUMS.asc" ]
}

@test "a placeholder gpg fingerprint is refused" {
  bot_key
  printf '{"gpg": ""}\n' >"$dir/release-keys.json"
  run bash "$script" "$dir/SHA256SUMS"
  [ "$status" -eq 1 ]
  [[ "$output" == *"names no GPG primary key fingerprint in gpg"* ]]
}

@test "a wrong passphrase writes no signature" {
  bot_key
  GPG_PASSPHRASE=wrong run bash "$script" "$dir/SHA256SUMS"
  [ "$status" -ne 0 ]
  [ ! -s "$dir/SHA256SUMS.asc" ]
}

@test "a missing secret fails" {
  GPG_SIGNING_KEY='' GPG_PASSPHRASE=x GPG_FINGERPRINT=x run bash "$script" "$dir/SHA256SUMS"
  [ "$status" -eq 1 ]
  [[ "$output" == *"GPG_SIGNING_KEY is not set"* ]]
}

@test "a throwaway key signs without the bot's secrets" {
  GPG_SIGNING_KEY='' GPG_PASSPHRASE='' GPG_FINGERPRINT='' run bash "$script" --throwaway-key "$dir/SHA256SUMS" "$dir/SHA512SUMS"
  [ "$status" -eq 0 ]
  [ -s "$dir/SHA256SUMS.asc" ]
  [ -s "$dir/SHA512SUMS.asc" ]
}
