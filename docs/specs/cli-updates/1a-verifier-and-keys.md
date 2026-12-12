# Step 1a: Verifier and keys

The Go code that decides whether an update manifest is trusted, and the keys it trusts. Nothing calls it until step 2b.

Needs: step 0, landed on `wip/cli-updates`, so `cli/internal/updatecheck` starts empty.

## Design

### The manifest and its envelope

The envelope has the desktop's shape (`apps/desktop/src-tauri/src/updater/manifest.rs`): `manifest`, `ml_dsa_87_signature` and `ecdsa_p384_signature`, each base64. The signed bytes are JSON:

```json
{"format": "kubetail-cli-update/1", "channel": "stable", "key_id": "<pair id>", "version": "0.13.0"}
```

It names no platform and no file, since the CLI installs nothing.

Each pair has its own envelope, `https://updates.kubetail.com/cli/stable/latest-<pair id>.json`. A pair's id is the desktop's: the first 8 bytes of the SHA-512 of its ML-DSA-87 key's DER, in uppercase hex.

### The keys

`cli/internal/updatecheck/update-keys.json` holds `current` and `standby`, in the shape of the desktop's `update-keys.json`: each key base64 of its DER, and the pair's `endpoint`. It is embedded in the binary.

Until the keys exist each pair is a placeholder: empty keys and an all-zero id. A placeholder verifies nothing, and `release-cli.yml` refuses it before the draft, as the desktop's release does.

The private halves follow the desktop's handling (`apps/desktop/docs/update-keys.md`): the current pair in a `cli-update-signing` environment as `CLI_UPDATE_MLDSA87_SIGNING_KEY` and `CLI_UPDATE_ECDSAP384_SIGNING_KEY`, the standby offline.

### Verification

`updatecheck.Verify(envelope, pair)` is a port of `manifest::verify`, in the same order:

1. Refuse an envelope over 64 KiB or one that does not parse.
2. Verify both signatures of the pair over the same bytes: ML-DSA-87 with `crypto/mldsa`, ECDSA P-384 over SHA-384 with `crypto/ecdsa`. Nothing in the manifest is read before both pass.
3. Refuse a manifest whose `format`, `channel` or `key_id` is not this build's and this pair's or whose version is not a final.

Go 1.27's standard library has both algorithms, so this adds no dependency. `mldsa.NewPublicKey` takes the raw key; check whether `crypto/x509` parses an ML-DSA SubjectPublicKeyInfo before writing a parser.

### Fixtures

The desktop's `testdata/make-fixtures.sh` also writes CLI envelopes, into `cli/internal/updatecheck/testdata/`, so the two verifiers are tested against keys made the same way.

## Tasks

1. `Verify`, the pair and manifest types, and the embedded `update-keys.json` with placeholders.
2. The fixtures and the tests below.
3. `scripts/check-update-keys.sh` checks the CLI's file as it checks the desktop's, and `release-cli.yml` runs it.
4. A test that holds each endpoint to its pair's id, as `the_updater_pins_its_keys_and_manifests` does.

## Acceptance

Each a test, named for the property.

- A manifest signed by both keys of the pair verifies.
- A manifest signed by one key of the pair, by the other pair, or by a pair made of one key from each is refused.
- A manifest for another format, another channel, another pair's id or a pre-release is refused.
- A desktop update envelope is refused by the CLI's verifier.
- An envelope over 64 KiB is refused before it is parsed.
- No field of the manifest is read before both signatures verify.
- A placeholder pair verifies nothing.
- `check-update-keys.sh` refuses the CLI's file while it holds a placeholder.

## When it lands

- **`cli/CLAUDE.md`**: the keys, what `Verify` requires before a manifest is read, and where the fixtures come from.
- **`apps/desktop/docs/update-keys.md`**: covers both products' keys, or gains a CLI sibling.
- **`apps/desktop/src-tauri/src/updater/CLAUDE.md`**: `make-fixtures.sh` and `check-update-keys.sh` serve both products.
- **ADR** in `docs/adr/`: the CLI's update keys are a pair of their own, verified as the desktop's are.
- Delete this spec and its row in the README.
