---
title: Sign update manifests in a DSSE envelope and describe them with JSON Schema
date: 2026-12-12
scope: cross-cutting
status: Accepted
---

# Sign update manifests in a DSSE envelope and describe them with JSON Schema

## Context

The updater's envelope was a format of the project's own: `{manifest, ml_dsa_87_signature,
ecdsa_p384_signature}`, each base64, with a `format` string, `kubetail-desktop-update/1`, inside
the signed bytes to say what they were for
([ADR](2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md)).
The envelope named its algorithms in its field names, and only the code that read a manifest
stated its shape: `updater/manifest.rs` and a jq filter in `scripts/sign-update-manifest.sh`.

The CLI's update check is being written to verify a manifest of its own against pairs of its own
([#2316](https://github.com/kubetail-org/kubetail/pull/2316)). `desktop/v0.1.0` and
`desktop/v0.1.1` read the first envelope, but the desktop app has not been offered to users, so
the format could still change
([#2318](https://github.com/kubetail-org/kubetail/issues/2318)). No Sigstore or in-toto library
signs with ML-DSA-87.

## Decision

**An update manifest is the payload of a DSSE envelope**
([DSSE v1](https://github.com/secure-systems-lab/dsse/blob/master/protocol.md)):
`{payloadType, payload, signatures: [{keyid, sig}]}`. Each signature is over DSSE's
pre-authentication encoding, `DSSEv1 <len(type)> <type> <len(payload)> <payload>`, so it binds the
payload type with the payload. The signer and each verifier implement the protocol themselves:
`scripts/lib/dsse.sh` for the signer and the fixtures, `updater/dsse.rs` for the desktop. A test of
each holds its encoding to the specification's own vector.

**Every app reads one envelope**, `https://updates.kubetail.com/desktop/stable/latest.json`, which
carries the two signatures of each pair in service: the current pair's and, while a retired pair
is kept, the previous one's. `update-keys.json` holds the pairs an app trusts and no endpoint. The
standby stays offline and signs nothing until a rotation promotes it.

**The verifier follows DSSE's multi-signature verification as written**, with a pair's two keys as
the trusted keys and both required, and accepts an envelope that either of its pairs, the current
or the standby, verifies:

- **An envelope verifies once each key of one pair has verified one of its signatures**, before
  any field of the payload is read. A signature no key of the pair verifies is skipped, which is
  what lets one envelope carry several pairs'. A payload or a signature that is not base64 makes
  the envelope malformed, as DSSE and its reference verifier have it. One key's signature counts once, however often it
  comes.
- **`keyid` is an unauthenticated hint.** A signature is tried against the key its `keyid` names,
  or against both keys when it names none, and decides nothing else. The signer names each key by
  the id `manifest::key_id` computes: the SHA-256 of its DER in lowercase hex, as in-toto's and
  Sigstore's key ids are.
- **The payload type is checked after the signatures and before the payload is parsed.** Each
  product's manifest has a type of its own, with its version:
  `application/vnd.kubetail.desktop-update.v1+json` and
  `application/vnd.kubetail.cli-update.v1+json`. A verifier matches its own exactly, never by
  prefix.
- **Base64 is padded, in either alphabet**, and a field of the envelope the verifier does not know
  is ignored, as DSSE requires. The signer writes the standard alphabet.

`format` and `key_id` leave the payload: the payload type says what the bytes are for, and the
signatures say which pair they are from. `channel` stays, so a manifest signed for one channel
cannot be served on another. The app's 64 KiB limit on an envelope still applies.

**Each manifest has a JSON Schema**, under `apps/desktop/src-tauri/src/updater/schemas/`:
`update-manifest.schema.json` for the fields every product's manifest has (`channel`,
`version`), and one file per payload type, `desktop-update.v1.schema.json`, whose
`$defs/unsigned` is the manifest a release carries before the signer adds `channel`.
A schema describes what the signer writes. A test holds every fixture of the payload type to it,
and names each fixture that carries what the signer refuses to write. Nothing loads a schema at run
time: the verifiers check their fields in code, and the signer keeps its jq shape check and its
check that the manifest's version is the release's.

## Alternatives considered

- **Keep the envelope of our own.** It works, but adding or dropping an algorithm would change its
  field names, a change of format rather than of policy, and the CLI would write a second reader
  for a format no one else specifies.
- **TUF.** Its roles, delegations and expiry metadata are more than a notice and a one-bundle
  updater need, and its libraries do not sign with ML-DSA.
- **Sigstore's or in-toto's DSSE libraries.** None signs or verifies ML-DSA-87; the encoding is a
  few lines in each language.
- **One payload type with a `product` field.** A type per product keeps the two apart before the
  payload is parsed, at no cost.
- **A schema validator in the signer.** The `sign` job reads the update keys' secrets; a validator
  would be one more dependency there, for no check the jq filter does not make.
- **Exactly two signatures, each with a known `keyid`.** It refuses envelopes DSSE calls valid and
  makes `keyid` decide a refusal, which DSSE forbids. Requiring both keys already means no extra
  signature can stand in for a missing one.
- **An envelope per pair, at `latest-<pair id>.json`**, as the first format had. An app fetched
  two files, a rotation deleted one, and a pair needed an id, which was one of its two keys'. A
  multi-signature envelope is what DSSE gives for several signers of the same bytes.
- **Standard base64 alone.** It refuses an envelope DSSE calls valid, to save one fallback.

## Consequences

- `desktop/v0.1.0` and `desktop/v0.1.1` read only the first envelope. Once publication signs DSSE,
  they find no update and stay on their version until reinstalled.
- The first DSSE publication is the first `latest.json`, so nothing live holds it back. The
  envelopes of the first format stay in the bucket until deleted by hand; no app built from here
  on reads them.
- A rotation changes who signs `latest.json` and deletes nothing. An app built before it accepts
  the promoted standby's signatures; an app two rotations behind accepts the previous pair's while
  that pair is kept.
- Any DSSE tool can read the envelope, and another algorithm adds a signature without changing
  the format.
- The desktop and the CLI share an envelope, the encoding and the signature policy. The CLI's
  verifier refuses the desktop's payload type, and the desktop's the CLI's.
- A new manifest version is a new payload type and a new schema file; a verifier that knows only
  the old type refuses it.
- The schemas are documentation the tests keep true: a change to what the signer writes changes the
  schema and the fixtures in the same commit.
