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
//! once both keys of one trusted pair have verified it: ML-DSA-87, which holds
//! against a quantum attacker, and ECDSA P-384, which holds if ML-DSA-87 or its
//! implementation breaks. Publication signs it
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

/// The pairs the app is built with: the current pair, which signs, and an
/// offline standby, which signs nothing until a rotation promotes it.
#[derive(Deserialize)]
pub struct Keys {
    pub current: Pair,
    pub standby: Pair,
}

/// The committed `update-keys.json`. Until the keys exist each pair is a
/// placeholder, which verifies nothing and which the release refuses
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
    pub platforms: BTreeMap<String, Entry>,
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
    let manifest: Manifest =
        serde_json::from_slice(&payload).map_err(|err| Refused::Manifest(err.to_string()))?;
    checked(manifest)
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
        let manifest = verify(&fixture("current-1.2.0.json"), &[fixture_pair("current")]).unwrap();
        assert_eq!(manifest.version, version("1.2.0"));
        assert_eq!(manifest.platforms.len(), 4);

        let manifest = verify(&fixture("standby-1.2.0.json"), &[fixture_pair("standby")]).unwrap();
        assert_eq!(manifest.version, version("1.2.0"));
    }

    #[test]
    fn update_refuses_version_not_newer_than_installed() {
        let manifest = verify(&fixture("current-1.2.0.json"), &[fixture_pair("current")]).unwrap();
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
        let current = [fixture_pair("current")];
        assert_eq!(
            verify(&fixture("current-prerelease.json"), &current).unwrap_err(),
            Refused::NotFinal(version("0.3.0-rc.1"))
        );
        assert_eq!(
            verify(&fixture("current-beta.json"), &current).unwrap_err(),
            Refused::Channel("beta".into())
        );
    }

    /// A digest the download's lowercase hex could never equal fails the check,
    /// not every download.
    #[test]
    fn update_refuses_a_sha512_that_is_not_lowercase_hex() {
        let manifest: Manifest = serde_json::from_slice(&payload("current-1.2.0.json")).unwrap();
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
        let current = [fixture_pair("current")];
        assert_eq!(
            verify(&fixture("third-1.2.0.json"), &current).unwrap_err(),
            UNSIGNED
        );

        for at in 0..2 {
            let mut cut = envelope("current-1.2.0.json");
            edit(&mut cut, &format!("/signatures/{at}/sig"), |sig| {
                sig.pop();
            });
            assert_eq!(
                verify(&bytes(&cut), &current).unwrap_err(),
                UNSIGNED,
                "signature {at} cut by a byte"
            );
        }

        let mut changed = envelope("current-1.2.0.json");
        edit(&mut changed, "/payload", |signed| {
            let at = signed.iter().position(|&b| b == b'2').unwrap();
            signed[at] = b'9';
        });
        assert_eq!(verify(&bytes(&changed), &current).unwrap_err(), UNSIGNED);
    }

    /// The app trusts two pairs, and either one's signatures verify.
    #[test]
    fn an_envelope_either_trusted_pair_signed_verifies() {
        let trusted = [fixture_pair("current"), fixture_pair("standby")];
        for file in ["current-1.2.0.json", "standby-1.2.0.json"] {
            let manifest = verify(&fixture(file), &trusted).unwrap();
            assert_eq!(manifest.version, version("1.2.0"), "{file}");
        }
        assert_eq!(
            verify(&fixture("third-1.2.0.json"), &trusted).unwrap_err(),
            UNSIGNED
        );
        assert_eq!(
            verify(&fixture("current-1.2.0.json"), &[]).unwrap_err(),
            UNSIGNED
        );
    }

    #[test]
    fn update_refuses_another_pairs_manifest() {
        assert_eq!(
            verify(&fixture("standby-1.2.0.json"), &[fixture_pair("current")]).unwrap_err(),
            UNSIGNED
        );
    }

    #[test]
    fn update_refuses_manifest_missing_either_signature() {
        let current = [fixture_pair("current")];
        for at in 0..2 {
            let mut absent = envelope("current-1.2.0.json");
            signatures(&mut absent).remove(at);
            assert_eq!(
                verify(&bytes(&absent), &current).unwrap_err(),
                UNSIGNED,
                "signature {at} absent"
            );

            let mut empty = envelope("current-1.2.0.json");
            empty["signatures"][at]["sig"] = "".into();
            assert_eq!(
                verify(&bytes(&empty), &current).unwrap_err(),
                UNSIGNED,
                "signature {at} empty"
            );
        }
        let mut none = envelope("current-1.2.0.json");
        signatures(&mut none).clear();
        assert_eq!(verify(&bytes(&none), &current).unwrap_err(), UNSIGNED);
    }

    #[test]
    fn update_refuses_signatures_from_two_pairs() {
        let current = envelope("current-1.2.0.json");
        let standby = envelope("standby-1.2.0.json");
        for (base, other) in [(&current, &standby), (&standby, &current)] {
            for at in 0..2 {
                // The other pair's signature, under its own keyid and under the
                // keyid it replaces.
                let mut mixed = base.clone();
                mixed["signatures"][at] = other["signatures"][at].clone();
                let mut renamed = mixed.clone();
                renamed["signatures"][at]["keyid"] = base["signatures"][at]["keyid"].clone();
                for envelope in [&mixed, &renamed] {
                    for pair in ["current", "standby"] {
                        assert_eq!(
                            verify(&bytes(envelope), &[fixture_pair(pair)]).unwrap_err(),
                            UNSIGNED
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
        let mut both = envelope("current-1.2.0.json");
        let standby = envelope("standby-1.2.0.json");
        signatures(&mut both).extend(standby["signatures"].as_array().unwrap().iter().cloned());
        let manifest = verify(&bytes(&both), &[fixture_pair("current")]).unwrap();
        assert_eq!(manifest.version, version("1.2.0"));
    }

    #[test]
    fn update_refuses_another_payload_type() {
        let current = [fixture_pair("current")];
        for (file, payload_type) in [
            (
                "current-cli.json",
                "application/vnd.kubetail.cli-update.v1+json",
            ),
            (
                "current-v2.json",
                "application/vnd.kubetail.desktop-update.v2+json",
            ),
            (
                "current-type-with-parameter.json",
                "application/vnd.kubetail.desktop-update.v1+json; charset=utf-8",
            ),
        ] {
            assert_eq!(
                verify(&fixture(file), &current).unwrap_err(),
                Refused::PayloadType(payload_type.into()),
                "{file}"
            );
        }
    }

    /// The signatures cover the payload type: a type changed after signing
    /// fails on the signature, even when it is the app's own.
    #[test]
    fn update_refuses_a_payload_type_changed_after_signing() {
        let current = [fixture_pair("current")];
        let mut changed = envelope("current-1.2.0.json");
        changed["payloadType"] = "application/vnd.kubetail.cli-update.v1+json".into();
        assert_eq!(verify(&bytes(&changed), &current).unwrap_err(), UNSIGNED);

        let mut cli = envelope("current-cli.json");
        cli["payloadType"] = PAYLOAD_TYPE.into();
        assert_eq!(verify(&bytes(&cli), &current).unwrap_err(), UNSIGNED);
    }

    #[test]
    fn update_reads_nothing_before_the_signature_verifies() {
        let current = [fixture_pair("current")];
        // Signed, the bytes fail as a manifest.
        assert!(matches!(
            verify(&fixture("current-not-json.json"), &current).unwrap_err(),
            Refused::Manifest(_)
        ));
        // Signed by a key the app does not trust, they fail on the signature.
        assert_eq!(
            verify(&fixture("current-not-json.json"), &[fixture_pair("third")]).unwrap_err(),
            UNSIGNED
        );
    }

    #[test]
    fn update_refuses_manifest_over_the_size_limit() {
        let current = [fixture_pair("current")];
        let mut padded = fixture("current-1.2.0.json");
        padded.resize(MAX_ENVELOPE + 1, b' ');
        assert_eq!(verify(&padded, &current).unwrap_err(), Refused::TooLarge);

        padded.truncate(MAX_ENVELOPE);
        assert!(verify(&padded, &current).is_ok());
    }

    #[test]
    fn update_offers_nothing_for_a_target_the_manifest_lacks() {
        let manifest = verify(
            &fixture("current-macos-only.json"),
            &[fixture_pair("current")],
        )
        .unwrap();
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
            "current-beta.json",
            "current-prerelease.json",
            "current-not-json.json",
            "current-macos-only.json",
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
            serde_json::from_slice(&payload("current-1.2.0.json")).unwrap();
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
            serde_json::from_slice(&payload("current-1.2.0.json")).unwrap();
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
        let pair = fixture_pair("current");
        let signatures = envelope("current-1.2.0.json")["signatures"].take();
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
            verify(&fixture("current-1.2.0.json"), &[placeholder]).unwrap_err(),
            UNSIGNED
        );
        let malformed = serde_json::from_value::<Pair>(serde_json::json!({
            "ml_dsa_87": "!", "ecdsa_p384": ""
        }));
        assert!(malformed.is_err());
    }
}
