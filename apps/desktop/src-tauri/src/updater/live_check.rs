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

//! What the daily check of the live envelope (`examples/check_update_manifest.rs`)
//! may download. The app trusts a bundle its update pairs signed; the check
//! also wants the release key pair's word, through the release's unsigned
//! manifest, before it fetches anything the payload names.

use semver::Version;

use super::manifest::{Manifest, Payload};

/// The manifest whose bundles the daily check downloads, from a verified live
/// payload. It must be `unsigned`, the release's unsigned manifest, with
/// `channel` added, and offer `want`. Without `unsigned`, or on a mismatch,
/// nothing is downloaded: the bundles would then be the update signer's word
/// alone.
pub fn bundles_to_check(
    payload: &Payload,
    want: &Version,
    unsigned: Option<&serde_json::Value>,
) -> Result<Manifest, String> {
    let manifest = payload
        .manifest()
        .map_err(|err| format!("refused the manifest: {err}"))?;
    let offers = format!("offers {}", manifest.version);
    let Some(unsigned) = unsigned else {
        return Err(format!(
            "{offers}, with no verified unsigned manifest to compare it with"
        ));
    };
    if !payload.is_release_manifest(unsigned) {
        return Err(format!(
            "{offers}, and its payload, less channel, is not the release's unsigned manifest"
        ));
    }
    if manifest.version != *want {
        return Err(format!("{offers}, not the latest final, {want}"));
    }
    if manifest.platforms.is_empty() {
        return Err(format!("{offers}, and names no platform"));
    }
    Ok(manifest)
}

#[cfg(test)]
mod tests {
    use super::super::manifest::tests::{fixture, fixture_pair};
    use super::super::manifest::verify_payload;
    use super::*;

    fn verified(file: &str) -> Payload {
        verify_payload(&fixture(file), &[fixture_pair("first")]).unwrap()
    }

    fn version(text: &str) -> Version {
        Version::parse(text).unwrap()
    }

    /// The fixture's payload less `channel`: its release's unsigned manifest.
    fn unsigned(file: &str) -> serde_json::Value {
        let mut manifest: serde_json::Value =
            serde_json::from_slice(verified(file).bytes()).unwrap();
        manifest.as_object_mut().unwrap().remove("channel");
        manifest
    }

    #[test]
    fn the_release_manifest_lets_the_check_download_its_bundles() {
        let manifest = bundles_to_check(
            &verified("first-1.2.0.json"),
            &version("1.2.0"),
            Some(&unsigned("first-1.2.0.json")),
        )
        .unwrap();
        assert_eq!(manifest.platforms.len(), 4);
    }

    #[test]
    fn without_a_verified_release_manifest_the_check_downloads_nothing() {
        let err =
            bundles_to_check(&verified("first-1.2.0.json"), &version("1.2.0"), None).unwrap_err();
        assert_eq!(
            err,
            "offers 1.2.0, with no verified unsigned manifest to compare it with"
        );
    }

    #[test]
    fn a_payload_the_release_did_not_vouch_for_downloads_nothing() {
        let mut release = unsigned("first-1.2.0.json");
        release["platforms"]["darwin-aarch64"]["url"] = "https://example.invalid/other".into();
        let err = bundles_to_check(
            &verified("first-1.2.0.json"),
            &version("1.2.0"),
            Some(&release),
        )
        .unwrap_err();
        assert!(
            err.contains("is not the release's unsigned manifest"),
            "{err}"
        );
    }

    #[test]
    fn another_version_or_no_platform_downloads_nothing() {
        let err = bundles_to_check(
            &verified("first-1.3.0.json"),
            &version("1.2.0"),
            Some(&unsigned("first-1.3.0.json")),
        )
        .unwrap_err();
        assert_eq!(err, "offers 1.3.0, not the latest final, 1.2.0");

        let mut release = unsigned("first-1.2.0.json");
        release["platforms"] = serde_json::json!({});
        let mut signed = release.clone();
        signed["channel"] = "stable".into();
        let payload = Payload::unverified(serde_json::to_vec(&signed).unwrap());
        let err = bundles_to_check(&payload, &version("1.2.0"), Some(&release)).unwrap_err();
        assert_eq!(err, "offers 1.2.0, and names no platform");
    }
}
