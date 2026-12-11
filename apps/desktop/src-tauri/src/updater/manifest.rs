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

//! The update keys the app trusts, and the signed manifest each pair's
//! envelope carries. A manifest is read only once both keys of one pair have
//! verified it: ML-DSA-87, which holds against a quantum attacker, and ECDSA
//! P-384, which holds if ML-DSA-87 or its implementation breaks. Publication
//! signs it (`scripts/sign-update-manifest.sh`).

use std::collections::BTreeMap;

use aws_lc_rs::digest;
use aws_lc_rs::signature::{UnparsedPublicKey, ECDSA_P384_SHA384_ASN1, ML_DSA_87};
use base64::prelude::*;
use semver::Version;
use serde::{Deserialize, Deserializer};

/// What the signed bytes say they are, so bytes signed for another purpose
/// cannot pass for a manifest.
pub const FORMAT: &str = "kubetail-desktop-update/1";

/// The one channel the app follows.
pub const CHANNEL: &str = "stable";

/// The most of an envelope the app reads.
pub const MAX_ENVELOPE: usize = 64 * 1024;

/// A pair of keys the app trusts, as `update-keys.json` holds it: each key's
/// DER SubjectPublicKeyInfo, and the endpoint of the envelope it signs.
#[derive(Clone, Debug, Deserialize)]
pub struct Pair {
    #[serde(deserialize_with = "base64_der")]
    pub ml_dsa_87: Vec<u8>,
    #[serde(deserialize_with = "base64_der")]
    pub ecdsa_p384: Vec<u8>,
    pub endpoint: String,
}

impl Pair {
    /// The pair's id: its ML-DSA-87 key's.
    pub fn id(&self) -> String {
        key_id(&self.ml_dsa_87)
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

/// A key's id: the first 8 bytes of the SHA-512 of its DER, in uppercase hex.
/// It names a file; trust comes from the key.
pub fn key_id(der: &[u8]) -> String {
    hex(&digest::digest(&digest::SHA512, der).as_ref()[..8]).to_uppercase()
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
    #[error("the envelope is malformed")]
    Envelope,
    #[error("the manifest is not signed by both keys of the pair")]
    Signature,
    #[error("the signed manifest is malformed: {0}")]
    Manifest(String),
    #[error("the manifest is {0}, not {FORMAT}")]
    Format(String),
    #[error("the manifest is for the {0} channel, not {CHANNEL}")]
    Channel(String),
    #[error("the manifest is signed for key {0}, not this pair's")]
    KeyId(String),
    #[error("the manifest offers {0}, not a final")]
    NotFinal(Version),
}

/// What an endpoint serves. Nothing in it is read before its signatures are
/// checked.
#[derive(Deserialize)]
struct Envelope {
    manifest: String,
    ml_dsa_87_signature: String,
    ecdsa_p384_signature: String,
}

/// A verified manifest: one final release, and each target's bundle.
#[derive(Clone, Debug, Deserialize)]
pub struct Manifest {
    format: String,
    channel: String,
    key_id: String,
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

/// Verifies an envelope against one pair and returns its manifest. Both
/// signatures must be that pair's over the same bytes, and the bytes must name
/// this format, the stable channel, the pair's id and a final version.
pub fn verify(envelope: &[u8], pair: &Pair) -> Result<Manifest, Refused> {
    if envelope.len() > MAX_ENVELOPE {
        return Err(Refused::TooLarge);
    }
    let envelope: Envelope = serde_json::from_slice(envelope).map_err(|_| Refused::Envelope)?;
    let decode = |text: &str| BASE64_STANDARD.decode(text).map_err(|_| Refused::Envelope);
    let signed = decode(&envelope.manifest)?;
    let ml_dsa_87 = decode(&envelope.ml_dsa_87_signature)?;
    let ecdsa_p384 = decode(&envelope.ecdsa_p384_signature)?;

    UnparsedPublicKey::new(&ML_DSA_87, &pair.ml_dsa_87)
        .verify(&signed, &ml_dsa_87)
        .map_err(|_| Refused::Signature)?;
    UnparsedPublicKey::new(&ECDSA_P384_SHA384_ASN1, &pair.ecdsa_p384)
        .verify(&signed, &ecdsa_p384)
        .map_err(|_| Refused::Signature)?;

    let manifest: Manifest =
        serde_json::from_slice(&signed).map_err(|err| Refused::Manifest(err.to_string()))?;
    if manifest.format != FORMAT {
        return Err(Refused::Format(manifest.format));
    }
    if manifest.channel != CHANNEL {
        return Err(Refused::Channel(manifest.channel));
    }
    if manifest.key_id != pair.id() {
        return Err(Refused::KeyId(manifest.key_id));
    }
    if !manifest.version.pre.is_empty() || !manifest.version.build.is_empty() {
        return Err(Refused::NotFinal(manifest.version));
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
            endpoint: format!("https://updates.kubetail.com/desktop/stable/latest-{name}.json"),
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

    fn envelope(file: &str) -> serde_json::Value {
        serde_json::from_slice(&fixture(file)).unwrap()
    }

    fn bytes(value: &serde_json::Value) -> Vec<u8> {
        serde_json::to_vec(value).unwrap()
    }

    fn version(text: &str) -> Version {
        Version::parse(text).unwrap()
    }

    /// Changes a base64 field's bytes.
    fn edit(value: &mut serde_json::Value, field: &str, change: impl FnOnce(&mut Vec<u8>)) {
        let mut decoded = BASE64_STANDARD
            .decode(value[field].as_str().unwrap())
            .unwrap();
        change(&mut decoded);
        value[field] = BASE64_STANDARD.encode(decoded).into();
    }

    #[test]
    fn a_manifest_signed_by_both_keys_of_the_pair_verifies() {
        let manifest = verify(&fixture("current-1.2.0.json"), &fixture_pair("current")).unwrap();
        assert_eq!(manifest.version, version("1.2.0"));
        assert_eq!(manifest.platforms.len(), 4);

        let manifest = verify(&fixture("standby-1.2.0.json"), &fixture_pair("standby")).unwrap();
        assert_eq!(manifest.version, version("1.2.0"));
    }

    #[test]
    fn update_refuses_version_not_newer_than_installed() {
        let manifest = verify(&fixture("current-1.2.0.json"), &fixture_pair("current")).unwrap();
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
        let current = fixture_pair("current");
        assert_eq!(
            verify(&fixture("current-prerelease.json"), &current).unwrap_err(),
            Refused::NotFinal(version("0.3.0-rc.1"))
        );
        assert_eq!(
            verify(&fixture("current-beta.json"), &current).unwrap_err(),
            Refused::Channel("beta".into())
        );
    }

    #[test]
    fn update_refuses_manifest_not_signed_by_a_pinned_key() {
        let current = fixture_pair("current");
        assert_eq!(
            verify(&fixture("third-naming-current.json"), &current).unwrap_err(),
            Refused::Signature
        );

        for field in ["ml_dsa_87_signature", "ecdsa_p384_signature"] {
            let mut cut = envelope("current-1.2.0.json");
            edit(&mut cut, field, |sig| {
                sig.pop();
            });
            assert_eq!(
                verify(&bytes(&cut), &current).unwrap_err(),
                Refused::Signature,
                "{field} cut by a byte"
            );
        }

        let mut changed = envelope("current-1.2.0.json");
        edit(&mut changed, "manifest", |signed| {
            let at = signed.iter().position(|&b| b == b'2').unwrap();
            signed[at] = b'9';
        });
        assert_eq!(
            verify(&bytes(&changed), &current).unwrap_err(),
            Refused::Signature
        );
    }

    #[test]
    fn update_refuses_manifest_signed_for_another_key() {
        assert_eq!(
            verify(
                &fixture("standby-naming-current.json"),
                &fixture_pair("standby")
            )
            .unwrap_err(),
            Refused::KeyId(std::fs::read_to_string(testdata("current.id")).unwrap())
        );
        // Nor does the standby's own manifest pass for the current pair's.
        assert_eq!(
            verify(&fixture("standby-1.2.0.json"), &fixture_pair("current")).unwrap_err(),
            Refused::Signature
        );
    }

    #[test]
    fn update_refuses_manifest_missing_either_signature() {
        let current = fixture_pair("current");
        for field in ["ml_dsa_87_signature", "ecdsa_p384_signature"] {
            let mut absent = envelope("current-1.2.0.json");
            absent.as_object_mut().unwrap().remove(field);
            assert_eq!(
                verify(&bytes(&absent), &current).unwrap_err(),
                Refused::Envelope,
                "{field} absent"
            );

            let mut empty = envelope("current-1.2.0.json");
            empty[field] = "".into();
            assert_eq!(
                verify(&bytes(&empty), &current).unwrap_err(),
                Refused::Signature,
                "{field} empty"
            );
        }
    }

    #[test]
    fn update_refuses_signatures_from_two_pairs() {
        let current = envelope("current-1.2.0.json");
        let standby = envelope("standby-1.2.0.json");
        for (ml_dsa_87, ecdsa_p384) in [(&current, &standby), (&standby, &current)] {
            let mut mixed = ml_dsa_87.clone();
            mixed["ecdsa_p384_signature"] = ecdsa_p384["ecdsa_p384_signature"].clone();
            for pair in ["current", "standby"] {
                assert_eq!(
                    verify(&bytes(&mixed), &fixture_pair(pair)).unwrap_err(),
                    Refused::Signature
                );
            }
        }
    }

    #[test]
    fn update_refuses_manifest_of_another_format() {
        assert_eq!(
            verify(&fixture("current-format-2.json"), &fixture_pair("current")).unwrap_err(),
            Refused::Format("kubetail-desktop-update/2".into())
        );
    }

    #[test]
    fn update_reads_nothing_before_the_signature_verifies() {
        let current = fixture_pair("current");
        // Signed, the bytes fail as a manifest.
        assert!(matches!(
            verify(&fixture("current-not-json.json"), &current).unwrap_err(),
            Refused::Manifest(_)
        ));
        // Signed by a key the app does not trust, they fail on the signature.
        assert_eq!(
            verify(&fixture("current-not-json.json"), &fixture_pair("third")).unwrap_err(),
            Refused::Signature
        );
    }

    #[test]
    fn update_refuses_manifest_over_the_size_limit() {
        let current = fixture_pair("current");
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
            &fixture_pair("current"),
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

    #[test]
    fn a_malformed_envelope_is_refused() {
        let current = fixture_pair("current");
        for bad in [&b"not json"[..], b"[]", b"{\"manifest\": \"!\"}"] {
            assert_eq!(verify(bad, &current).unwrap_err(), Refused::Envelope);
        }
        let mut bad = envelope("current-1.2.0.json");
        bad["manifest"] = "not base64!".into();
        assert_eq!(
            verify(&bytes(&bad), &current).unwrap_err(),
            Refused::Envelope
        );
    }

    #[test]
    fn a_key_id_is_the_sha512_prefix_of_its_der() {
        for name in ["current", "standby", "third"] {
            let pair = fixture_pair(name);
            // `make-fixtures.sh` wrote each id with `openssl dgst -sha512`.
            assert_eq!(
                pair.id(),
                std::fs::read_to_string(testdata(&format!("{name}.id"))).unwrap()
            );
        }
        assert_eq!(key_id(b""), "CF83E1357EEFB8BD");
        assert_eq!(hex(&[0x00, 0xab, 0x10]), "00ab10");
    }

    #[test]
    fn a_placeholder_pair_verifies_nothing() {
        let placeholder: Pair = serde_json::from_value(serde_json::json!({
            "ml_dsa_87": "",
            "ecdsa_p384": "",
            "endpoint": "https://updates.kubetail.com/desktop/stable/latest-0000000000000000.json"
        }))
        .unwrap();
        assert_eq!(
            verify(&fixture("current-1.2.0.json"), &placeholder).unwrap_err(),
            Refused::Signature
        );
        let malformed = serde_json::from_value::<Pair>(serde_json::json!({
            "ml_dsa_87": "!", "ecdsa_p384": "", "endpoint": ""
        }));
        assert!(malformed.is_err());
    }
}
