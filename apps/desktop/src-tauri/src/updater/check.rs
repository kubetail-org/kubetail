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

//! The check: fetch the envelope and verify it against the pairs the app
//! trusts. macOS and Windows offer the target's bundle when the version is
//! newer; Linux, which a manifest names no target for, offers the newer version
//! alone.

use reqwest::StatusCode;
use semver::Version;

use super::manifest::{self, Entry, Manifest, Pair, Refused, MAX_ENVELOPE};
use super::{Found, CHECK_TIMEOUT};

/// An update the verified manifest offers.
#[cfg_attr(
    target_os = "linux",
    allow(dead_code, reason = "Linux installs no bundle; tested everywhere")
)]
#[derive(Clone, Debug)]
pub struct Available {
    pub manifest: Manifest,
    pub entry: Entry,
    version: String,
}

impl Available {
    pub fn new(manifest: Manifest, entry: Entry) -> Self {
        Available {
            version: manifest.version.to_string(),
            manifest,
            entry,
        }
    }
}

impl Found for Available {
    fn version(&self) -> &str {
        &self.version
    }
}

/// A newer final the verified manifest names, for a platform that installs no
/// bundle: the user downloads the release.
#[cfg_attr(
    not(target_os = "linux"),
    allow(dead_code, reason = "only Linux offers a release to download")
)]
#[derive(Clone, Debug, PartialEq)]
pub struct Release {
    version: String,
}

impl Found for Release {
    fn version(&self) -> &str {
        &self.version
    }
}

/// Why a check failed. A refused manifest fails like a network error.
#[derive(Debug, thiserror::Error)]
pub enum CheckError {
    #[error("fetching the manifest: {0}")]
    Http(#[from] reqwest::Error),
    #[error("fetching the manifest: {0}")]
    Status(StatusCode),
    #[error("refused the manifest: {0}")]
    Refused(#[from] Refused),
}

/// Fetches the envelope at `endpoint` and verifies it against `pairs`.
pub async fn fetch(
    client: &reqwest::Client,
    endpoint: &str,
    pairs: &[Pair],
) -> Result<Option<Manifest>, CheckError> {
    let Some(envelope) = fetch_envelope(client, endpoint).await? else {
        return Ok(None);
    };
    Ok(Some(manifest::verify(&envelope, pairs)?))
}

/// Fetches the envelope at `endpoint`, unverified, reading no more than an
/// app reads. Before the first publication there is none: S3 answers 403 for
/// a missing object it may not list.
pub async fn fetch_envelope(
    client: &reqwest::Client,
    endpoint: &str,
) -> Result<Option<Vec<u8>>, CheckError> {
    let mut response = client.get(endpoint).timeout(CHECK_TIMEOUT).send().await?;
    match response.status() {
        StatusCode::NOT_FOUND | StatusCode::FORBIDDEN => return Ok(None),
        status if !status.is_success() => return Err(CheckError::Status(status)),
        _ => {}
    }
    let mut envelope = Vec::new();
    while let Some(chunk) = response.chunk().await? {
        if chunk.len() > MAX_ENVELOPE - envelope.len() {
            return Err(Refused::TooLarge.into());
        }
        envelope.extend_from_slice(&chunk);
    }
    Ok(Some(envelope))
}

/// Checks the endpoint for an update to `installed` on `target`.
#[cfg_attr(
    target_os = "linux",
    allow(dead_code, reason = "Linux installs no bundle; tested everywhere")
)]
pub async fn check(
    client: &reqwest::Client,
    endpoint: &str,
    pairs: &[Pair],
    target: &str,
    installed: &Version,
) -> Result<Option<Available>, CheckError> {
    let Some(manifest) = fetch(client, endpoint, pairs).await? else {
        return Ok(None);
    };
    let Some(entry) = manifest.update_for(target, installed).cloned() else {
        return Ok(None);
    };
    Ok(Some(Available::new(manifest, entry)))
}

/// Checks the endpoint for a final newer than `installed`, whatever targets
/// its manifest names.
#[cfg_attr(
    not(target_os = "linux"),
    allow(dead_code, reason = "only Linux offers a release to download")
)]
pub async fn check_release(
    client: &reqwest::Client,
    endpoint: &str,
    pairs: &[Pair],
    installed: &Version,
) -> Result<Option<Release>, CheckError> {
    let Some(manifest) = fetch(client, endpoint, pairs).await? else {
        return Ok(None);
    };
    if !manifest::is_newer(&manifest.version, installed) {
        return Ok(None);
    }
    Ok(Some(Release {
        version: manifest.version.to_string(),
    }))
}

#[cfg(test)]
mod tests {
    use super::super::download::tests::{client, not_found, ok, serve};
    use super::super::dsse::Error::{Malformed, Unverified};
    use super::super::manifest::tests::{fixture, fixture_pair};
    use super::*;

    /// The pairs an app trusts.
    fn pairs() -> [Pair; 2] {
        [fixture_pair("first"), fixture_pair("second")]
    }

    fn installed() -> Version {
        Version::parse("1.0.0").unwrap()
    }

    /// Checks a server that answers with the fixture, for macOS on Apple
    /// silicon, from 1.0.0.
    async fn check_fixture(envelope: &'static str) -> Result<Option<Available>, CheckError> {
        let base = serve(move |_, stream| ok(stream, fixture(envelope))).await;
        check(&client(), &base, &pairs(), "darwin-aarch64", &installed()).await
    }

    #[tokio::test]
    async fn a_verified_newer_manifest_offers_its_bundle() {
        let available = check_fixture("first-1.2.0.json").await.unwrap().unwrap();
        assert_eq!(available.version(), "1.2.0");
        assert_eq!(available.entry.url, "https://example.invalid/bundle");

        let base = serve(|_, stream| ok(stream, fixture("first-1.2.0.json"))).await;
        let none = check(&client(), &base, &pairs(), "linux-x86_64", &installed())
            .await
            .unwrap();
        assert!(none.is_none());
    }

    /// An envelope only the list's second pair signed still updates the app:
    /// publication may have stopped signing with the first since its build.
    #[tokio::test]
    async fn an_envelope_another_listed_pair_signed_offers_its_bundle() {
        let available = check_fixture("second-1.2.0.json").await.unwrap().unwrap();
        assert_eq!(available.version(), "1.2.0");
    }

    #[tokio::test]
    async fn a_missing_envelope_offers_nothing_and_a_refused_one_fails() {
        let base = serve(|_, stream| not_found(stream)).await;
        let none = check(&client(), &base, &pairs(), "darwin-aarch64", &installed()).await;
        assert!(none.unwrap().is_none());

        let base = serve(|_, stream| ok(stream, b"{}")).await;
        let err = check(&client(), &base, &pairs(), "darwin-aarch64", &installed())
            .await
            .unwrap_err();
        assert!(
            matches!(err, CheckError::Refused(Refused::Envelope(Malformed))),
            "got {err}"
        );
    }

    #[tokio::test]
    async fn an_envelope_over_the_limit_is_refused_without_reading_it_all() {
        let base = serve(|_, stream| ok(stream, vec![b' '; MAX_ENVELOPE + 1])).await;
        let err = check(&client(), &base, &pairs(), "darwin-aarch64", &installed())
            .await
            .unwrap_err();
        assert!(
            matches!(err, CheckError::Refused(Refused::TooLarge)),
            "got {err}"
        );
    }

    #[tokio::test]
    async fn a_server_error_fails_the_check() {
        let base = serve(|_, mut stream| async move {
            use tokio::io::AsyncWriteExt;
            let _ = stream
                .write_all(b"HTTP/1.1 500 Internal Server Error\r\nContent-Length: 0\r\n\r\n")
                .await;
        })
        .await;
        let err = check(&client(), &base, &pairs(), "darwin-aarch64", &installed())
            .await
            .unwrap_err();
        assert!(
            matches!(err, CheckError::Status(StatusCode::INTERNAL_SERVER_ERROR)),
            "got {err}"
        );
    }

    /// Checks a server that answers with the fixture for a release newer than
    /// `installed`.
    async fn check_release_of(
        envelope: &'static str,
        installed: &str,
    ) -> Result<Option<Release>, CheckError> {
        let base = serve(move |_, stream| ok(stream, fixture(envelope))).await;
        let installed = Version::parse(installed).unwrap();
        check_release(&client(), &base, &pairs(), &installed).await
    }

    /// A manifest names no Linux target, so the release check reads its
    /// version alone.
    #[tokio::test]
    async fn a_release_check_offers_a_verified_newer_final_whatever_its_targets() {
        for envelope in ["first-1.2.0.json", "first-macos-only.json"] {
            let found = check_release_of(envelope, "1.0.0").await;
            assert_eq!(found.unwrap().unwrap().version(), "1.2.0", "{envelope}");
        }
    }

    #[tokio::test]
    async fn a_release_check_offers_nothing_not_newer() {
        for installed in ["1.2.0", "1.3.0"] {
            let found = check_release_of("first-1.2.0.json", installed).await;
            assert_eq!(found.unwrap(), None, "from {installed}");
        }
    }

    #[tokio::test]
    async fn a_release_check_refuses_a_manifest_with_a_bad_signature() {
        let err = check_release_of("third-1.2.0.json", "1.0.0")
            .await
            .unwrap_err();
        assert!(
            matches!(err, CheckError::Refused(Refused::Envelope(Unverified))),
            "got {err}"
        );
    }

    #[tokio::test]
    async fn a_release_check_refuses_a_prerelease() {
        let err = check_release_of("first-prerelease.json", "0.1.0")
            .await
            .unwrap_err();
        assert!(
            matches!(err, CheckError::Refused(Refused::NotFinal(_))),
            "got {err}"
        );
    }

    #[tokio::test]
    async fn a_missing_envelope_offers_no_release() {
        let base = serve(|_, stream| not_found(stream)).await;
        let found = check_release(&client(), &base, &pairs(), &installed()).await;
        assert_eq!(found.unwrap(), None);
    }
}
