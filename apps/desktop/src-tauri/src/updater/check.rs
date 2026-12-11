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

//! One pair's check: fetch its envelope and verify it against that pair alone.
//! macOS and Windows offer the target's bundle when the version is newer; Linux,
//! which a manifest names no target for, offers the newer version alone.

use reqwest::StatusCode;
use semver::Version;

use super::manifest::{self, Entry, Manifest, Pair, Refused, MAX_ENVELOPE};
use super::{Found, CHECK_TIMEOUT};

/// An update a pair's verified manifest offers.
#[cfg_attr(
    target_os = "linux",
    allow(dead_code, reason = "Linux installs no bundle; tested everywhere")
)]
#[derive(Clone, Debug)]
pub struct Available {
    pub pair: Pair,
    pub manifest: Manifest,
    pub entry: Entry,
    version: String,
}

impl Available {
    pub fn new(pair: Pair, manifest: Manifest, entry: Entry) -> Self {
        Available {
            pair,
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

/// A newer final a pair's verified manifest names, for a platform that installs
/// no bundle: the user downloads the release.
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

/// Why a pair's check failed. A refused manifest fails like a network error,
/// so the next pair's update still gets through.
#[derive(Debug, thiserror::Error)]
pub enum CheckError {
    #[error("fetching the manifest: {0}")]
    Http(#[from] reqwest::Error),
    #[error("fetching the manifest: {0}")]
    Status(StatusCode),
    #[error("refused the manifest: {0}")]
    Refused(#[from] Refused),
}

/// Fetches one pair's envelope and verifies it against that pair alone. A pair
/// with no envelope, as the standby has until it is promoted, has no manifest:
/// S3 answers 403 for a missing object it may not list.
pub async fn fetch(client: &reqwest::Client, pair: &Pair) -> Result<Option<Manifest>, CheckError> {
    let mut response = client
        .get(&pair.endpoint)
        .timeout(CHECK_TIMEOUT)
        .send()
        .await?;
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
    Ok(Some(manifest::verify(&envelope, pair)?))
}

/// Checks one pair's endpoint for an update to `installed` on `target`.
#[cfg_attr(
    target_os = "linux",
    allow(dead_code, reason = "Linux installs no bundle; tested everywhere")
)]
pub async fn check(
    client: &reqwest::Client,
    pair: &Pair,
    target: &str,
    installed: &Version,
) -> Result<Option<Available>, CheckError> {
    let Some(manifest) = fetch(client, pair).await? else {
        return Ok(None);
    };
    let Some(entry) = manifest.update_for(target, installed).cloned() else {
        return Ok(None);
    };
    Ok(Some(Available::new(pair.clone(), manifest, entry)))
}

/// Checks one pair's endpoint for a final newer than `installed`, whatever
/// targets its manifest names.
#[cfg_attr(
    not(target_os = "linux"),
    allow(dead_code, reason = "only Linux offers a release to download")
)]
pub async fn check_release(
    client: &reqwest::Client,
    pair: &Pair,
    installed: &Version,
) -> Result<Option<Release>, CheckError> {
    let Some(manifest) = fetch(client, pair).await? else {
        return Ok(None);
    };
    if !manifest::is_newer(&manifest.version, installed) {
        return Ok(None);
    }
    Ok(Some(Release {
        version: manifest.version.to_string(),
    }))
}

/// Checks each pair in order and returns the first update found
/// (`check_each`).
#[cfg_attr(
    target_os = "linux",
    allow(dead_code, reason = "Linux installs no bundle; tested everywhere")
)]
pub async fn check_pairs(
    client: &reqwest::Client,
    pairs: &[Pair],
    target: &str,
    installed: &Version,
) -> Result<Option<Available>, CheckError> {
    // Collected first: a lazy `map` held across the await makes the future
    // fail the `Send` bound the app's runtime puts on it.
    let checks: Vec<_> = pairs
        .iter()
        .map(|pair| check(client, pair, target, installed))
        .collect();
    super::check_each(checks).await
}

/// Checks each pair in order and returns the first newer final found
/// (`check_each`).
#[cfg_attr(
    not(target_os = "linux"),
    allow(dead_code, reason = "only Linux offers a release to download")
)]
pub async fn check_release_pairs(
    client: &reqwest::Client,
    pairs: &[Pair],
    installed: &Version,
) -> Result<Option<Release>, CheckError> {
    // Collected first, as in `check_pairs`.
    let checks: Vec<_> = pairs
        .iter()
        .map(|pair| check_release(client, pair, installed))
        .collect();
    super::check_each(checks).await
}

#[cfg(test)]
mod tests {
    use super::super::download::tests::{client, not_found, ok, serve};
    use super::super::manifest::tests::{fixture, fixture_pair};
    use super::*;

    /// A pair whose endpoint is `<base>/<name>`.
    fn local_pair(name: &str, base: &str) -> Pair {
        Pair {
            endpoint: format!("{base}/{name}"),
            ..fixture_pair(name)
        }
    }

    fn installed() -> Version {
        Version::parse("1.0.0").unwrap()
    }

    /// Checks the named fixture pair at `<base>/<name>`, for macOS on Apple
    /// silicon, from 1.0.0.
    async fn check_pair(name: &str, base: &str) -> Result<Option<Available>, CheckError> {
        check(
            &client(),
            &local_pair(name, base),
            "darwin-aarch64",
            &installed(),
        )
        .await
    }

    /// Checks each pair in order, as the app does, and returns the version
    /// offered and the pair that signed it.
    async fn offered(pairs: &[Pair]) -> Option<String> {
        check_pairs(&client(), pairs, "darwin-aarch64", &installed())
            .await
            .unwrap()
            .map(|available| {
                format!(
                    "{} by {}",
                    available.version(),
                    if available.pair.id() == fixture_pair("current").id() {
                        "current"
                    } else {
                        "standby"
                    }
                )
            })
    }

    #[tokio::test]
    async fn a_verified_newer_manifest_offers_its_bundle() {
        let base = serve(|_, stream| ok(stream, fixture("current-1.2.0.json"))).await;
        let pair = local_pair("current", &base);
        let available = check(&client(), &pair, "darwin-aarch64", &installed())
            .await
            .unwrap()
            .unwrap();
        assert_eq!(available.version(), "1.2.0");
        assert_eq!(available.entry.url, "https://example.invalid/bundle");

        let none = check(&client(), &pair, "linux-x86_64", &installed())
            .await
            .unwrap();
        assert!(none.is_none());
    }

    #[tokio::test]
    async fn a_missing_envelope_offers_nothing_and_a_refused_one_fails() {
        let base = serve(|path, stream| async move {
            match path.as_str() {
                "/current" => ok(stream, b"{}").await,
                _ => not_found(stream).await,
            }
        })
        .await;
        assert!(check_pair("standby", &base).await.unwrap().is_none());
        let err = check_pair("current", &base).await.unwrap_err();
        assert!(
            matches!(err, CheckError::Refused(Refused::Envelope)),
            "got {err}"
        );
    }

    #[tokio::test]
    async fn an_envelope_over_the_limit_is_refused_without_reading_it_all() {
        let base = serve(|_, stream| ok(stream, vec![b' '; MAX_ENVELOPE + 1])).await;
        let err = check_pair("current", &base).await.unwrap_err();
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
        let err = check_pair("current", &base).await.unwrap_err();
        assert!(
            matches!(err, CheckError::Status(StatusCode::INTERNAL_SERVER_ERROR)),
            "got {err}"
        );
    }

    #[tokio::test]
    async fn a_retired_keys_withdrawn_manifest_lets_the_next_key_offer() {
        // The app trusts A (current) then B (standby). B is now in service and
        // its endpoint holds a good final; A's was deleted.
        let base = serve(|path, stream| async move {
            match path.as_str() {
                "/standby" => ok(stream, fixture("standby-1.2.0.json")).await,
                _ => not_found(stream).await,
            }
        })
        .await;
        let pairs = [local_pair("current", &base), local_pair("standby", &base)];
        assert_eq!(offered(&pairs).await.as_deref(), Some("1.2.0 by standby"));

        // Had A's endpoint kept the bad release A signed, the app would take
        // it first: the case the delete exists for.
        let base = serve(|path, stream| async move {
            match path.as_str() {
                "/standby" => ok(stream, fixture("standby-1.2.0.json")).await,
                _ => ok(stream, fixture("current-1.3.0.json")).await,
            }
        })
        .await;
        let pairs = [local_pair("current", &base), local_pair("standby", &base)];
        assert_eq!(offered(&pairs).await.as_deref(), Some("1.3.0 by current"));
    }

    /// Checks the named fixture pair for a release newer than `installed`.
    async fn check_release_of(
        name: &str,
        envelope: &'static str,
        installed: &str,
    ) -> Result<Option<Release>, CheckError> {
        let base = serve(move |_, stream| ok(stream, fixture(envelope))).await;
        check_release(
            &client(),
            &local_pair(name, &base),
            &Version::parse(installed).unwrap(),
        )
        .await
    }

    /// A manifest names no Linux target, so the release check reads its
    /// version alone.
    #[tokio::test]
    async fn a_release_check_offers_a_verified_newer_final_whatever_its_targets() {
        let found = check_release_of("current", "current-1.2.0.json", "1.0.0").await;
        assert_eq!(found.unwrap().unwrap().version(), "1.2.0");

        let found = check_release_of("current", "current-macos-only.json", "1.0.0").await;
        assert_eq!(found.unwrap().unwrap().version(), "1.2.0");
    }

    #[tokio::test]
    async fn a_release_check_offers_nothing_not_newer() {
        for installed in ["1.2.0", "1.3.0"] {
            let found = check_release_of("current", "current-1.2.0.json", installed).await;
            assert_eq!(found.unwrap(), None, "from {installed}");
        }
    }

    #[tokio::test]
    async fn a_release_check_refuses_a_manifest_with_a_bad_signature() {
        let err = check_release_of("current", "third-naming-current.json", "1.0.0")
            .await
            .unwrap_err();
        assert!(
            matches!(err, CheckError::Refused(Refused::Signature)),
            "got {err}"
        );

        // A pair's envelope signed by the other pair offers nothing either.
        let base = serve(|_, stream| ok(stream, fixture("standby-1.2.0.json"))).await;
        let pairs = [local_pair("current", &base)];
        let err = check_release_pairs(&client(), &pairs, &installed())
            .await
            .unwrap_err();
        assert!(
            matches!(err, CheckError::Refused(Refused::Signature)),
            "got {err}"
        );
    }

    #[tokio::test]
    async fn a_release_check_refuses_a_prerelease() {
        let err = check_release_of("current", "current-prerelease.json", "0.1.0")
            .await
            .unwrap_err();
        assert!(
            matches!(err, CheckError::Refused(Refused::NotFinal(_))),
            "got {err}"
        );
    }

    #[tokio::test]
    async fn a_release_check_takes_the_first_pair_to_find_one() {
        let base = serve(|path, stream| async move {
            match path.as_str() {
                "/standby" => ok(stream, fixture("standby-1.2.0.json")).await,
                _ => not_found(stream).await,
            }
        })
        .await;
        let pairs = [local_pair("current", &base), local_pair("standby", &base)];
        let found = check_release_pairs(&client(), &pairs, &installed())
            .await
            .unwrap();
        assert_eq!(found.unwrap().version(), "1.2.0");
    }

    #[tokio::test]
    async fn a_manifest_that_fails_to_verify_lets_the_next_pair_offer() {
        // A's endpoint serves B's envelope, which A's keys refuse.
        let base = serve(|_, stream| ok(stream, fixture("standby-1.2.0.json"))).await;
        let pairs = [local_pair("current", &base), local_pair("standby", &base)];
        assert_eq!(offered(&pairs).await.as_deref(), Some("1.2.0 by standby"));
    }
}
