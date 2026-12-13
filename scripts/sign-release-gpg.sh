#!/usr/bin/env bash
# Signs each file to <file>.asc, a detached ASCII-armoured GPG signature, with
# the bot's key: GPG_SIGNING_KEY, its passphrase GPG_PASSPHRASE, and
# GPG_FINGERPRINT, the key that signs. That key must be the primary key
# `gpg` in KUBETAIL_RELEASE_KEYS (by default the committed
# release-keys.json) names, or one of its subkeys, and able to sign, so a
# swapped secret signs nothing. The `!` after the fingerprint makes gpg sign
# with exactly that key, not a subkey it would pick. The key lives in a
# GNUPGHOME of its own, removed with its agent on exit, before any later step
# runs with the job's token.
#
# --throwaway-key, for a dry run, signs with a key it makes, so no GPG secret
# is read.
#
#   bash scripts/sign-release-gpg.sh [--throwaway-key] <file>...
set -euo pipefail

throwaway=false
if [ "${1:-}" = --throwaway-key ]; then
  throwaway=true
  shift
fi
if [ $# -eq 0 ]; then
  echo "usage: sign-release-gpg.sh [--throwaway-key] <file>..." >&2
  exit 2
fi
keys=${KUBETAIL_RELEASE_KEYS:-$(dirname "$0")/../release-keys.json}

GNUPGHOME=$(mktemp -d)
export GNUPGHOME
trap 'gpgconf --kill gpg-agent >/dev/null 2>&1 || true; rm -rf "$GNUPGHOME"' EXIT

if [ "$throwaway" = true ]; then
  GPG_PASSPHRASE=
  gpg --batch --quiet --pinentry-mode loopback --passphrase '' --quick-gen-key 'Kubetail dry run <dry-run@kubetail.invalid>' ed25519 sign never
  GPG_FINGERPRINT=$(gpg --batch --with-colons --list-secret-keys | awk -F: '$1 == "fpr" { print $10; exit }')
  primary=$GPG_FINGERPRINT
else
  for var in GPG_SIGNING_KEY GPG_PASSPHRASE GPG_FINGERPRINT; do
    if [ -z "${!var:-}" ]; then
      echo "$var is not set" >&2
      exit 1
    fi
  done
  if ! primary=$(jq -er '.gpg | strings | select(test("^([0-9A-F]{40}|[0-9A-F]{64})$"))' "$keys" 2>/dev/null); then
    echo "$keys names no GPG primary key fingerprint in gpg" >&2
    exit 1
  fi
  printf '%s' "$GPG_SIGNING_KEY" | gpg --batch --quiet --import
fi
signer=$(printf '%s' "$GPG_FINGERPRINT" | tr a-f A-F)

# The colon listing gives each key's record (pub or sub) with its
# capabilities, then its fingerprint.
if ! gpg --batch --with-colons --list-keys "$primary" 2>/dev/null | awk -F: -v primary="$primary" -v signer="$signer" '
  $1 == "pub" || $1 == "sub" { record = $1; caps = $12; next }
  $1 == "fpr" && record != "" {
    if (record == "pub") pub = $10
    if ($10 == signer && caps ~ /s/) can_sign = 1
    record = ""
  }
  END { exit !(pub == primary && can_sign) }'; then
  echo "GPG_FINGERPRINT is not a signing key of the GPG key $primary" >&2
  exit 1
fi

# The passphrase goes in on stdin, never on the command line.
for file in "$@"; do
  printf '%s' "$GPG_PASSPHRASE" | gpg --batch --yes --pinentry-mode loopback --passphrase-fd 0 \
    --local-user "${signer}!" --armor --detach-sign --output "$file.asc" "$file"
done
