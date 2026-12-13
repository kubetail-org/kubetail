// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//! The update keys the app trusts, and the signed manifest the envelope
//! carries. The envelope is DSSE's (`dsse.rs`), and its manifest is read only
//! once both keys of one pair in the build's list have verified it: ML-DSA-87,
//! which holds against a quantum attacker, and ECDSA P-384, which holds if
//! ML-DSA-87 or its implementation breaks. Publication signs it
//! (`scripts/sign-update-manifest.sh`).

use std::collections::BTreeMap;

use aws_lc_rs::digest;
use aws_lc_rs::signature::{ECDSA_P384_SHA384_ASN1, ML_DSA_87};
use base64::prelude::*;
use semver::Version;
use serde::{Deserialize, Deserializer};

use super::dsse;

/// The envelope's payload type. The signatures cover it, so bytes signed for
/// another purpose, such as the CLI's manifest, cannot pass for this one.
pub const PAYLOAD_TYPE: &str = "application/vnd.kubetail.desktop-update.v1+json";

/// Where the envelope is served.
pub const ENDPOINT: &str = "https://updates.kubetail.com/desktop/stable/latest.json";

/// The one channel the app follows.
pub const CHANNEL: &str = "stable";

/// The most of an envelope the app reads.
pub const MAX_ENVELOPE: usize = 64 * 1024;

/// A pair of keys the app trusts, as `update-keys.json` holds it: each key's
/// DER SubjectPublicKeyInfo.
#[derive(Clone, Debug, Deserialize)]
pub struct Pair {
    #[serde(deserialize_with = "base64_der")]
    pub ml_dsa_87: Vec<u8>,
    #[serde(deserialize_with = "base64_der")]
    pub ecdsa_p384: Vec<u8>,
}

impl Pair {
    /// The pair's keys as DSSE verifies with them, each named by its id.
    fn keys(&self) -> [dsse::Key<'_>; 2] {
        [
            dsse::Key {
                keyid: key_id(&self.ml_dsa_87),
                algorithm: &ML_DSA_87,
                public_key: &self.ml_dsa_87,
            },
            dsse::Key {
                keyid: key_id(&self.ecdsa_p384),
                algorithm: &ECDSA_P384_SHA384_ASN1,
                public_key: &self.ecdsa_p384,
            },
        ]
    }
}

/// The pairs the app is built with, any one of which may sign an update. An
/// installed app keeps the list it was built with.
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Keys {
    pub pairs: Vec<Pair>,
}

/// The committed `update-keys.json`. A placeholder pair, with empty keys,
/// verifies nothing, and the release refuses one
/// (`scripts/check-update-keys.sh`).
pub fn keys() -> Keys {
    serde_json::from_str(include_str!("../../update-keys.json")).expect("update-keys.json")
}

fn base64_der<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Vec<u8>, D::Error> {
    let text = String::deserialize(deserializer)?;
    BASE64_STANDARD
        .decode(text)
        .map_err(serde::de::Error::custom)
}

fn semver_version<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Version, D::Error> {
    let text = String::deserialize(deserializer)?;
    Version::parse(&text).map_err(serde::de::Error::custom)
}

/// A key's id: the SHA-256 of its DER, in lowercase hex. It is what an
/// envelope's `keyid` calls the key; trust comes from the key.
pub fn key_id(der: &[u8]) -> String {
    hex(digest::digest(&digest::SHA256, der).as_ref())
}

/// Lowercase hex.
pub fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}

/// Why a manifest was refused.
#[derive(Debug, PartialEq, thiserror::Error)]
pub enum Refused {
    #[error("the envelope is over {MAX_ENVELOPE} bytes")]
    TooLarge,
    #[error(transparent)]
    Envelope(#[from] dsse::Error),
    #[error("the signed manifest is malformed: {0}")]
    Manifest(String),
    #[error("the envelope's payload is {0}, not {PAYLOAD_TYPE}")]
    PayloadType(String),
    #[error("the manifest is for the {0} channel, not {CHANNEL}")]
    Channel(String),
    #[error("the manifest offers {0}, not a final")]
    NotFinal(Version),
}

/// A verified manifest: one final release, and each target's bundle.
#[derive(Clone, Debug, Deserialize)]
pub struct Manifest {
    channel: String,
    #[serde(deserialize_with = "semver_version")]
    pub version: Version,
    /// The release's throwaway minisign key, which the plugin's install
    /// checks. No part of the trust.
    #[cfg_attr(
        target_os = "linux",
        allow(dead_code, reason = "Linux installs no bundle")
    )]
    pub minisign_pubkey: String,
    #[serde(deserialize_with = "entries")]
    pub platforms: BTreeMap<String, Entry>,
}

/// Each target's bundle, each an object.
fn entries<'de, D: Deserializer<'de>>(
    deserializer: D,
) -> Result<BTreeMap<String, Entry>, D::Error> {
    let entries = BTreeMap::<String, dsse::Object<Entry>>::deserialize(deserializer)?;
    Ok(entries
        .into_iter()
        .map(|(target, dsse::Object(entry))| (target, entry))
        .collect())
}

/// A target's bundle.
#[derive(Clone, Debug, Deserialize, PartialEq)]
pub struct Entry {
    pub url: String,
    pub size: u64,
    /// The SHA-512 of the bundle, in lowercase hex: what binds its bytes.
    pub sha512: String,
    pub minisign_signature: String,
}

/// Verifies an envelope and returns its manifest. Both keys of one of `pairs`
/// must have signed the envelope, which must then name this payload type, and
/// its manifest the stable channel and a final version.
pub fn verify(envelope: &[u8], pairs: &[Pair]) -> Result<Manifest, Refused> {
    verify_payload(envelope, pairs)?.manifest()
}

/// A verified envelope's payload: the manifest's bytes as they were signed.
#[derive(Debug)]
pub struct Payload(Vec<u8>);

impl Payload {
    pub fn bytes(&self) -> &[u8] {
        &self.0
    }

    /// Reads the manifest, refusing one the app would not offer.
    pub fn manifest(&self) -> Result<Manifest, Refused> {
        let dsse::Object(manifest) = serde_json::from_slice::<dsse::Object<Manifest>>(&self.0)
            .map_err(|err| Refused::Manifest(err.to_string()))?;
        checked(manifest)
    }

    /// Whether the payload is `unsigned`, a release's unsigned manifest, with
    /// `channel` added and nothing else changed.
    pub fn is_release_manifest(&self, unsigned: &serde_json::Value) -> bool {
        let Ok(serde_json::Value::Object(mut signed)) = serde_json::from_slice(&self.0) else {
            return false;
        };
        signed.remove("channel");
        serde_json::Value::Object(signed) == *unsigned
    }
}

#[cfg(test)]
impl Payload {
    /// A payload no signature vouches for, for a test of what reads one.
    pub(crate) fn unverified(bytes: Vec<u8>) -> Self {
        Payload(bytes)
    }
}

/// Verifies an envelope and returns its payload. Both keys of one of `pairs`
/// must have signed the envelope, which must name this payload type.
pub fn verify_payload(envelope: &[u8], pairs: &[Pair]) -> Result<Payload, Refused> {
    if envelope.len() > MAX_ENVELOPE {
        return Err(Refused::TooLarge);
    }
    let mut verified = Err(dsse::Error::Unverified);
    for pair in pairs {
        verified = dsse::verify(envelope, &pair.keys());
        if verified.is_ok() {
            break;
        }
    }
    let dsse::Verified {
        payload_type,
        payload,
    } = verified?;
    if payload_type != PAYLOAD_TYPE {
        return Err(Refused::PayloadType(payload_type));
    }
    Ok(Payload(payload))
}

/// Refuses a verified manifest the app would not offer, or whose bundles no
/// download could match.
fn checked(manifest: Manifest) -> Result<Manifest, Refused> {
    if manifest.channel != CHANNEL {
        return Err(Refused::Channel(manifest.channel));
    }
    if !manifest.version.pre.is_empty() || !manifest.version.build.is_empty() {
        return Err(Refused::NotFinal(manifest.version));
    }
    for (target, entry) in &manifest.platforms {
        let digits = entry.sha512.bytes();
        if digits.len() != 128
            || !digits
                .into_iter()
                .all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'))
        {
            return Err(Refused::Manifest(format!(
                "{target}'s sha512 is not 128 lowercase hex digits"
            )));
        }
    }
    Ok(manifest)
}

/// Whether `offered` is a release to offer an app at `installed`. A final
/// sorts after its own pre-releases, so an rc's final is offered to the rc.
pub fn is_newer(offered: &Version, installed: &Version) -> bool {
    offered > installed
}

impl Manifest {
    /// The target's bundle, when the manifest's version is newer than the
    /// installed one.
    pub fn update_for(&self, target: &str, installed: &Version) -> Option<&Entry> {
        if !is_newer(&self.version, installed) {
            return None;
        }
        self.platforms.get(target)
    }
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;

    /// A fixture pair from `testdata/`, made by `make-fixtures.sh`.
    pub fn fixture_pair(name: &str) -> Pair {
        Pair {
            ml_dsa_87: fixture(&format!("{name}.ml_dsa_87.der")),
            ecdsa_p384: fixture(&format!("{name}.ecdsa_p384.der")),
        }
    }

    pub fn testdata(file: &str) -> std::path::PathBuf {
        std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("src/updater/testdata")
            .join(file)
    }

    pub fn fixture(file: &str) -> Vec<u8> {
        std::fs::read(testdata(file)).unwrap()
    }

    const UNSIGNED: Refused = Refused::Envelope(dsse::Error::Unverified);

    fn envelope(file: &str) -> serde_json::Value {
        serde_json::from_slice(&fixture(file)).unwrap()
    }

    fn bytes(value: &serde_json::Value) -> Vec<u8> {
        serde_json::to_vec(value).unwrap()
    }

    fn version(text: &str) -> Version {
        Version::parse(text).unwrap()
    }

    /// Changes the bytes of the base64 field at a JSON pointer.
    fn edit(value: &mut serde_json::Value, pointer: &str, change: impl FnOnce(&mut Vec<u8>)) {
        let field = value.pointer_mut(pointer).unwrap();
        let mut decoded = BASE64_STANDARD.decode(field.as_str().unwrap()).unwrap();
        change(&mut decoded);
        *field = BASE64_STANDARD.encode(decoded).into();
    }

    fn signatures(value: &mut serde_json::Value) -> &mut Vec<serde_json::Value> {
        value["signatures"].as_array_mut().unwrap()
    }

    #[test]
    fn a_manifest_signed_by_both_keys_of_the_pair_verifies() {
        let manifest = verify(&fixture("first-1.2.0.json"), &[fixture_pair("first")]).unwrap();
        assert_eq!(manifest.version, version("1.2.0"));
        assert_eq!(manifest.platforms.len(), 4);

        let manifest = verify(&fixture("second-1.2.0.json"), &[fixture_pair("second")]).unwrap();
        assert_eq!(manifest.version, version("1.2.0"));
    }

    #[test]
    fn update_refuses_version_not_newer_than_installed() {
        let manifest = verify(&fixture("first-1.2.0.json"), &[fixture_pair("first")]).unwrap();
        assert!(manifest
            .update_for("darwin-aarch64", &version("1.2.0"))
            .is_none());
        assert!(manifest
            .update_for("darwin-aarch64", &version("1.3.0"))
            .is_none());
        assert!(manifest
            .update_for("darwin-aarch64", &version("1.1.9"))
            .is_some());
        assert!(manifest
            .update_for("darwin-aarch64", &version("1.2.0-rc.1"))
            .is_some());
    }

    /// An off-by-one here offers the running version forever, or never offers
    /// the next.
    #[test]
    fn only_a_newer_version_is_offered() {
        for (offered, installed, want) in [
            ("1.2.0", "1.1.9", true),
            ("1.2.0", "1.2.0-rc.1", true),
            ("2.0.0", "1.99.99", true),
            ("1.2.1", "1.2.0", true),
            ("1.2.0", "1.2.0", false),
            ("1.1.9", "1.2.0", false),
            ("1.2.0", "1.10.0", false),
            ("0.9.0", "1.0.0", false),
        ] {
            assert_eq!(
                is_newer(&version(offered), &version(installed)),
                want,
                "{offered} offered to {installed}"
            );
        }
    }

    #[test]
    fn update_refuses_a_prerelease_or_another_channel() {
        let first = [fixture_pair("first")];
        assert_eq!(
            verify(&fixture("first-prerelease.json"), &first).unwrap_err(),
            Refused::NotFinal(version("0.3.0-rc.1"))
        );
        assert_eq!(
            verify(&fixture("first-beta.json"), &first).unwrap_err(),
            Refused::Channel("beta".into())
        );
    }

    /// A digest the download's lowercase hex could never equal fails the check,
    /// not every download.
    #[test]
    fn update_refuses_a_sha512_that_is_not_lowercase_hex() {
        let manifest: Manifest = serde_json::from_slice(&payload("first-1.2.0.json")).unwrap();
        let digest = manifest.platforms["darwin-aarch64"].sha512.clone();
        assert!(checked(manifest.clone()).is_ok());
        for bad in [
            format!("{digest}\n"),
            digest.to_uppercase(),
            digest[1..].to_owned(),
            format!("{}g", &digest[1..]),
        ] {
            let mut manifest = manifest.clone();
            manifest.platforms.get_mut("darwin-aarch64").unwrap().sha512 = bad.clone();
            assert_eq!(
                checked(manifest).unwrap_err(),
                Refused::Manifest("darwin-aarch64's sha512 is not 128 lowercase hex digits".into()),
                "{bad:?}"
            );
        }
    }

    #[test]
    fn update_refuses_manifest_not_signed_by_a_pinned_key() {
        let first = [fixture_pair("first")];
        assert_eq!(
            verify(&fixture("third-1.2.0.json"), &first).unwrap_err(),
            UNSIGNED
        );

        for at in 0..2 {
            let mut cut = envelope("first-1.2.0.json");
            edit(&mut cut, &format!("/signatures/{at}/sig"), |sig| {
                sig.pop();
            });
            assert_eq!(
                verify(&bytes(&cut), &first).unwrap_err(),
                UNSIGNED,
                "signature {at} cut by a byte"
            );
        }

        let mut changed = envelope("first-1.2.0.json");
        edit(&mut changed, "/payload", |signed| {
            let at = signed.iter().position(|&b| b == b'2').unwrap();
            signed[at] = b'9';
        });
        assert_eq!(verify(&bytes(&changed), &first).unwrap_err(), UNSIGNED);
    }

    /// Any pair in the list verifies, whatever its place in it.
    #[test]
    fn an_envelope_any_listed_pair_signed_verifies() {
        let trusted = [fixture_pair("first"), fixture_pair("second")];
        for file in ["first-1.2.0.json", "second-1.2.0.json"] {
            let manifest = verify(&fixture(file), &trusted).unwrap();
            assert_eq!(manifest.version, version("1.2.0"), "{file}");
        }
        assert_eq!(
            verify(&fixture("third-1.2.0.json"), &trusted).unwrap_err(),
            UNSIGNED
        );
        assert_eq!(
            verify(&fixture("first-1.2.0.json"), &[]).unwrap_err(),
            UNSIGNED
        );

        let three = [
            fixture_pair("third"),
            fixture_pair("second"),
            fixture_pair("first"),
        ];
        for file in ["first-1.2.0.json", "second-1.2.0.json", "third-1.2.0.json"] {
            assert!(verify(&fixture(file), &three).is_ok(), "{file}");
        }
    }

    /// The payload is the signed bytes, unparsed: what the daily check
    /// compares with the release's unsigned manifest.
    #[test]
    fn the_verified_payload_is_the_signed_bytes() {
        let first = [fixture_pair("first")];
        assert_eq!(
            verify_payload(&fixture("first-1.2.0.json"), &first)
                .unwrap()
                .bytes(),
            payload("first-1.2.0.json")
        );
        assert_eq!(
            verify_payload(&fixture("first-not-json.json"), &first)
                .unwrap()
                .bytes(),
            b"not json"
        );
        assert_eq!(
            verify_payload(&fixture("third-1.2.0.json"), &first).unwrap_err(),
            UNSIGNED
        );
        assert_eq!(
            verify_payload(&fixture("first-cli.json"), &first).unwrap_err(),
            Refused::PayloadType("application/vnd.kubetail.cli-update.v1+json".into())
        );
    }

    /// The daily check holds the live payload to the release's own manifest,
    /// so an update pair alone cannot change what it names.
    #[test]
    fn the_daily_check_refuses_a_payload_that_changes_the_release_manifest() {
        let first = [fixture_pair("first")];
        let verified = verify_payload(&fixture("first-1.2.0.json"), &first).unwrap();
        let mut unsigned: serde_json::Value =
            serde_json::from_slice(&payload("first-1.2.0.json")).unwrap();
        unsigned.as_object_mut().unwrap().remove("channel");
        assert!(verified.is_release_manifest(&unsigned));

        let changed = |change: fn(&mut serde_json::Value)| {
            let mut changed = unsigned.clone();
            change(&mut changed);
            changed
        };
        for (what, release) in [
            (
                "a digest",
                changed(|m| m["platforms"]["darwin-aarch64"]["sha512"] = "0".repeat(128).into()),
            ),
            (
                "a url",
                changed(|m| {
                    m["platforms"]["windows-x86_64"]["url"] = "https://example.invalid/other".into()
                }),
            ),
            (
                "a size",
                changed(|m| m["platforms"]["darwin-x86_64"]["size"] = 1.into()),
            ),
            (
                "a platform",
                changed(|m| {
                    m["platforms"]
                        .as_object_mut()
                        .unwrap()
                        .remove("windows-aarch64");
                }),
            ),
            ("a field", changed(|m| m["extra"] = true.into())),
            ("the channel", changed(|m| m["channel"] = CHANNEL.into())),
        ] {
            assert!(!verified.is_release_manifest(&release), "{what} differs");
        }

        let not_json = verify_payload(&fixture("first-not-json.json"), &first).unwrap();
        assert!(!not_json.is_release_manifest(&unsigned));
    }

    #[test]
    fn update_keys_json_is_a_list_of_pairs() {
        let keys: Result<Keys, _> = serde_json::from_value(serde_json::json!({
            "current": {"ml_dsa_87": "", "ecdsa_p384": ""}
        }));
        assert!(keys.is_err());
        let keys: Keys = serde_json::from_value(serde_json::json!({"pairs": []})).unwrap();
        assert!(keys.pairs.is_empty());
    }

    #[test]
    fn update_refuses_another_pairs_manifest() {
        assert_eq!(
            verify(&fixture("second-1.2.0.json"), &[fixture_pair("first")]).unwrap_err(),
            UNSIGNED
        );
    }

    #[test]
    fn update_refuses_manifest_missing_either_signature() {
        let first = [fixture_pair("first")];
        for at in 0..2 {
            let mut absent = envelope("first-1.2.0.json");
            signatures(&mut absent).remove(at);
            assert_eq!(
                verify(&bytes(&absent), &first).unwrap_err(),
                UNSIGNED,
                "signature {at} absent"
            );

            let mut empty = envelope("first-1.2.0.json");
            empty["signatures"][at]["sig"] = "".into();
            assert_eq!(
                verify(&bytes(&empty), &first).unwrap_err(),
                UNSIGNED,
                "signature {at} empty"
            );
        }
        let mut none = envelope("first-1.2.0.json");
        signatures(&mut none).clear();
        assert_eq!(verify(&bytes(&none), &first).unwrap_err(), UNSIGNED);
    }

    #[test]
    fn update_refuses_signatures_from_two_pairs() {
        let first = envelope("first-1.2.0.json");
        let second = envelope("second-1.2.0.json");
        for (base, other) in [(&first, &second), (&second, &first)] {
            for at in 0..2 {
                // The other pair's signature, under its own keyid and under the
                // keyid it replaces.
                let mut mixed = base.clone();
                mixed["signatures"][at] = other["signatures"][at].clone();
                let mut renamed = mixed.clone();
                renamed["signatures"][at]["keyid"] = base["signatures"][at]["keyid"].clone();
                for envelope in [&mixed, &renamed] {
                    // Trusting both pairs pools no keys between them.
                    for pairs in [&["first"][..], &["second"], &["first", "second"]] {
                        let trusted: Vec<Pair> = pairs.iter().map(|p| fixture_pair(p)).collect();
                        assert_eq!(
                            verify(&bytes(envelope), &trusted).unwrap_err(),
                            UNSIGNED,
                            "{pairs:?}"
                        );
                    }
                }
            }
        }
    }

    /// DSSE skips a signature no trusted key made, so one envelope may carry
    /// more signers than the pair.
    #[test]
    fn a_signature_by_another_pair_is_skipped() {
        let mut both = envelope("first-1.2.0.json");
        let second = envelope("second-1.2.0.json");
        signatures(&mut both).extend(second["signatures"].as_array().unwrap().iter().cloned());
        let manifest = verify(&bytes(&both), &[fixture_pair("first")]).unwrap();
        assert_eq!(manifest.version, version("1.2.0"));
    }

    #[test]
    fn update_refuses_another_payload_type() {
        let first = [fixture_pair("first")];
        for (file, payload_type) in [
            (
                "first-cli.json",
                "application/vnd.kubetail.cli-update.v1+json",
            ),
            (
                "first-v2.json",
                "application/vnd.kubetail.desktop-update.v2+json",
            ),
            (
                "first-type-with-parameter.json",
                "application/vnd.kubetail.desktop-update.v1+json; charset=utf-8",
            ),
        ] {
            assert_eq!(
                verify(&fixture(file), &first).unwrap_err(),
                Refused::PayloadType(payload_type.into()),
                "{file}"
            );
        }
    }

    /// The signatures cover the payload type: a type changed after signing
    /// fails on the signature, even when it is the app's own.
    #[test]
    fn update_refuses_a_payload_type_changed_after_signing() {
        let first = [fixture_pair("first")];
        let mut changed = envelope("first-1.2.0.json");
        changed["payloadType"] = "application/vnd.kubetail.cli-update.v1+json".into();
        assert_eq!(verify(&bytes(&changed), &first).unwrap_err(), UNSIGNED);

        let mut cli = envelope("first-cli.json");
        cli["payloadType"] = PAYLOAD_TYPE.into();
        assert_eq!(verify(&bytes(&cli), &first).unwrap_err(), UNSIGNED);
    }

    #[test]
    fn update_reads_nothing_before_the_signature_verifies() {
        let first = [fixture_pair("first")];
        // Signed, the bytes fail as a manifest.
        assert!(matches!(
            verify(&fixture("first-not-json.json"), &first).unwrap_err(),
            Refused::Manifest(_)
        ));
        // Signed by a key the app does not trust, they fail on the signature.
        assert_eq!(
            verify(&fixture("first-not-json.json"), &[fixture_pair("third")]).unwrap_err(),
            UNSIGNED
        );
    }

    /// DSSE defines an object. `make-fixtures.sh` writes the same refusals
    /// for the CLI's verifier, so neither reads an envelope the other refuses.
    #[test]
    fn update_refuses_an_envelope_or_signature_written_as_an_array() {
        let first = [fixture_pair("first")];
        for file in ["first-array.json", "first-signature-array.json"] {
            assert_eq!(
                verify(&fixture(file), &first).unwrap_err(),
                Refused::Envelope(dsse::Error::Malformed),
                "{file}"
            );
        }
    }

    /// The manifest's schema defines objects; serde would also read a derived
    /// struct from an array of its fields.
    #[test]
    fn update_refuses_a_manifest_or_bundle_written_as_an_array() {
        let manifest: serde_json::Value =
            serde_json::from_slice(&payload("first-1.2.0.json")).unwrap();
        assert!(Payload::unverified(bytes(&manifest)).manifest().is_ok());

        let array = serde_json::json!([
            manifest["channel"],
            manifest["version"],
            manifest["minisign_pubkey"],
            manifest["platforms"],
        ]);
        let bundle = &manifest["platforms"]["darwin-aarch64"];
        let mut bundle_array = manifest.clone();
        bundle_array["platforms"]["darwin-aarch64"] = serde_json::json!([
            bundle["url"],
            bundle["size"],
            bundle["sha512"],
            bundle["minisign_signature"],
        ]);
        for bad in [array, bundle_array] {
            let refused = Payload::unverified(bytes(&bad)).manifest().unwrap_err();
            assert!(matches!(refused, Refused::Manifest(_)), "{bad}");
        }
    }

    #[test]
    fn update_refuses_manifest_over_the_size_limit() {
        let first = [fixture_pair("first")];
        let mut padded = fixture("first-1.2.0.json");
        padded.resize(MAX_ENVELOPE + 1, b' ');
        assert_eq!(verify(&padded, &first).unwrap_err(), Refused::TooLarge);

        padded.truncate(MAX_ENVELOPE);
        assert!(verify(&padded, &first).is_ok());
    }

    #[test]
    fn update_offers_nothing_for_a_target_the_manifest_lacks() {
        let manifest = verify(&fixture("first-macos-only.json"), &[fixture_pair("first")]).unwrap();
        assert!(manifest
            .update_for("darwin-x86_64", &version("1.0.0"))
            .is_some());
        assert!(manifest
            .update_for("windows-x86_64", &version("1.0.0"))
            .is_none());
        assert!(manifest
            .update_for("linux-x86_64", &version("1.0.0"))
            .is_none());
    }

    /// A validator for the desktop manifest's schema at a JSON pointer, the
    /// fields every product's manifest shares registered beside it.
    fn schema(pointer: &str) -> jsonschema::Validator {
        let read = |file: &str| -> serde_json::Value {
            let path = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
                .join("src/updater/schemas")
                .join(file);
            serde_json::from_slice(&std::fs::read(path).unwrap()).unwrap()
        };
        let registry = jsonschema::Registry::new()
            .add(
                "urn:kubetail:update-manifest",
                read("update-manifest.schema.json"),
            )
            .unwrap()
            .add(
                "urn:kubetail:desktop-update:v1",
                read("desktop-update.v1.schema.json"),
            )
            .unwrap()
            .prepare()
            .unwrap();
        jsonschema::options()
            .with_registry(&registry)
            .build(&serde_json::json!({
                "$schema": "https://json-schema.org/draft/2020-12/schema",
                "$ref": format!("urn:kubetail:desktop-update:v1#{pointer}"),
            }))
            .unwrap()
    }

    fn payload(file: &str) -> Vec<u8> {
        BASE64_STANDARD
            .decode(envelope(file)["payload"].as_str().unwrap())
            .unwrap()
    }

    /// Each fixture of the desktop's payload type matches the schema, but for
    /// those that carry what the signer refuses to write.
    #[test]
    fn each_fixture_matches_the_schema_but_what_the_signer_refuses() {
        let manifest = schema("");
        let refused = [
            "first-beta.json",
            "first-prerelease.json",
            "first-not-json.json",
            "first-macos-only.json",
        ];
        let mut checked = Vec::new();
        for entry in std::fs::read_dir(testdata("")).unwrap() {
            let name = entry.unwrap().file_name().into_string().unwrap();
            if !name.ends_with(".json") || envelope(&name)["payloadType"] != PAYLOAD_TYPE {
                continue;
            }
            let matches = serde_json::from_slice(&payload(&name))
                .is_ok_and(|value: serde_json::Value| manifest.is_valid(&value));
            assert_eq!(matches, !refused.contains(&name.as_str()), "{name}");
            checked.push(name);
        }
        assert!(checked.len() > refused.len(), "checked only {checked:?}");
    }

    /// What the signer reads is what it signs, less `channel`.
    #[test]
    fn the_unsigned_manifest_is_the_payload_without_channel() {
        let unsigned = schema("/$defs/unsigned");
        let mut manifest: serde_json::Value =
            serde_json::from_slice(&payload("first-1.2.0.json")).unwrap();
        assert!(!unsigned.is_valid(&manifest));
        manifest.as_object_mut().unwrap().remove("channel");
        assert!(unsigned.is_valid(&manifest));
    }

    /// A release candidate carries an unsigned manifest, but no signed payload
    /// names one.
    #[test]
    fn only_the_unsigned_manifest_may_name_a_release_candidate() {
        let (signed, unsigned) = (schema(""), schema("/$defs/unsigned"));
        let mut manifest: serde_json::Value =
            serde_json::from_slice(&payload("first-1.2.0.json")).unwrap();
        manifest["version"] = "1.2.0-rc.1".into();
        assert!(!signed.is_valid(&manifest));
        manifest.as_object_mut().unwrap().remove("channel");
        assert!(unsigned.is_valid(&manifest));
        // check-release-version.sh admits rc.<n> alone, n from 1.
        for version in [
            "1.2.0-beta",
            "1.2.0-rc.0",
            "1.2.0-rc.01",
            "1.2.0-rc..1",
            "01.2.0",
        ] {
            manifest["version"] = version.into();
            assert!(!unsigned.is_valid(&manifest), "{version}");
        }
    }

    #[test]
    fn a_key_id_is_the_sha256_of_its_der() {
        // `make-fixtures.sh` wrote each keyid with `openssl dgst -sha256`.
        let pair = fixture_pair("first");
        let signatures = envelope("first-1.2.0.json")["signatures"].take();
        assert_eq!(signatures[0]["keyid"], key_id(&pair.ml_dsa_87));
        assert_eq!(signatures[1]["keyid"], key_id(&pair.ecdsa_p384));
        assert_eq!(
            key_id(b""),
            "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
        );
        assert_eq!(hex(&[0x00, 0xab, 0x10]), "00ab10");
    }

    #[test]
    fn a_placeholder_pair_verifies_nothing() {
        let placeholder: Pair = serde_json::from_value(serde_json::json!({
            "ml_dsa_87": "",
            "ecdsa_p384": ""
        }))
        .unwrap();
        assert_eq!(
            verify(&fixture("first-1.2.0.json"), &[placeholder]).unwrap_err(),
            UNSIGNED
        );
        let malformed = serde_json::from_value::<Pair>(serde_json::json!({
            "ml_dsa_87": "!", "ecdsa_p384": ""
        }));
        assert!(malformed.is_err());
    }
}
