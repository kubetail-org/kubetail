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

//! The plugin's `Update` for a verified manifest. Only `Updater::check` or
//! `Updater::restore_update` makes one, and its `install` checks a minisign
//! signature, so the release signs its bundles with a throwaway minisign key
//! whose public half the signed manifest names.

use tauri_plugin_updater::{Update, UpdaterBuilder};

use super::check::Available;

/// Why no `Update` was made.
#[derive(Debug, thiserror::Error)]
pub enum PrepareError {
    #[error(transparent)]
    Plugin(#[from] tauri_plugin_updater::Error),
    #[error("the pair's endpoint is not a URL: {0}")]
    Endpoint(String),
    #[error("the release is not newer than the app")]
    NotNewer,
}

/// Makes the plugin's `Update` for an update whose manifest verified and whose
/// bundle's size and SHA-512 the download checked.
///
/// The minisign check `install` runs is not part of the trust: a quantum
/// attacker could derive the throwaway private key from its public half. What
/// binds the bundle's bytes is the SHA-512 in the manifest the pair signed,
/// checked before `install` is called.
pub fn prepare(builder: UpdaterBuilder, update: &Available) -> Result<Update, PrepareError> {
    // `restore_update` never fetches the endpoint, but `build` refuses an
    // updater without one.
    let endpoint = tauri::Url::parse(&update.pair.endpoint)
        .map_err(|err| PrepareError::Endpoint(err.to_string()))?;
    let updater = builder
        .pubkey(update.manifest.minisign_pubkey.clone())
        .endpoints(vec![endpoint])?
        .build()?;
    // The plugin's static manifest, for this target alone.
    let release = serde_json::json!({
        "version": update.manifest.version.to_string(),
        "platforms": {
            super::target(): {
                "url": update.entry.url,
                "signature": update.entry.minisign_signature,
            },
        },
    });
    updater
        .restore_update(release)?
        .ok_or(PrepareError::NotNewer)
}

#[cfg(test)]
mod tests {
    use tauri::test::{mock_builder, mock_context, noop_assets, MockRuntime};
    use tauri_plugin_updater::UpdaterExt;

    use super::super::manifest::tests::{fixture, fixture_pair};
    use super::super::manifest::verify;
    use super::*;

    /// An app, at version 0.1.0, with the plugin as `tauri.conf.json`
    /// configures it.
    fn app() -> tauri::App<MockRuntime> {
        let mut context = mock_context(noop_assets());
        context.config_mut().plugins.0.insert(
            "updater".into(),
            serde_json::json!({"pubkey": "", "windows": {"installMode": "passive"}}),
        );
        mock_builder()
            .plugin(tauri_plugin_updater::Builder::new().build())
            .build(context)
            .unwrap()
    }

    /// The fixture release, 1.2.0, verified against the current pair.
    fn available() -> Available {
        let pair = fixture_pair("current");
        let manifest = verify(&fixture("current-1.2.0.json"), &pair).unwrap();
        let entry = manifest.platforms["darwin-aarch64"].clone();
        Available::new(pair, manifest, entry)
    }

    #[test]
    fn a_verified_manifest_builds_restores_and_verifies_an_update() {
        let app = app();
        let update = prepare(app.updater_builder(), &available()).unwrap();
        assert_eq!(update.version, "1.2.0");

        let bundle = fixture("bundle");
        update.verify(&bundle).unwrap();
        let mut changed = bundle.clone();
        changed[0] ^= 1;
        assert!(update.verify(&changed).is_err());
    }

    #[test]
    fn prepare_refuses_a_release_not_newer_than_the_app() {
        let app = app();
        let mut available = available();
        available.manifest.version = semver::Version::new(0, 1, 0);
        let err = prepare(app.updater_builder(), &available)
            .err()
            .expect("no update to the app's own version");
        assert!(matches!(err, PrepareError::NotNewer), "got {err}");
    }
}
