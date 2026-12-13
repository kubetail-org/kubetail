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

//! Checks the live update manifest with the app's own code. A pair
//! `update-keys.json` lists must verify the envelope, which must offer
//! `<version>`. Its payload, less `channel`, must be `<unsigned manifest>`, the
//! release's own, which the caller has checked against the release key pair's
//! signatures: a forged envelope then needs the release key pair as well as an
//! update pair. Each platform's bundle must download at its signed size and
//! SHA-512. Prints the version it offers. `check-channels-desktop.yml` runs it
//! with the latest final.
//!
//! Without `<unsigned manifest>`, when the caller could not verify one, it
//! checks the signatures and reports the version offered, then fails without
//! downloading a bundle (`updater::live_check`).
//!
//!   cargo run --example check_update_manifest -- <version> [<unsigned manifest>]

use std::process::ExitCode;

use kubetail_lib::updater::manifest::{self, ENDPOINT};
use kubetail_lib::updater::{check, client_builder, download, live_check};
use semver::Version;

#[tokio::main(flavor = "current_thread")]
async fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let (want, unsigned) = match args.as_slice() {
        [want] => (want, None),
        [want, unsigned] => (want, Some(unsigned)),
        _ => {
            eprintln!("usage: check_update_manifest <version> [<unsigned manifest>]");
            return ExitCode::from(2);
        }
    };
    let want = match Version::parse(want) {
        Ok(want) => want,
        Err(err) => {
            eprintln!("not a version: {want}: {err}");
            return ExitCode::from(2);
        }
    };
    let client = match client_builder("channel-check").build() {
        Ok(client) => client,
        Err(err) => {
            eprintln!("building the client: {err}");
            return ExitCode::FAILURE;
        }
    };

    let unsigned = match unsigned
        .map(|path| read_json(path).map_err(|err| format!("reading {path}: {err}")))
        .transpose()
    {
        Ok(unsigned) => unsigned,
        Err(err) => {
            eprintln!("{err}");
            return ExitCode::from(2);
        }
    };

    let failures = match check_envelope(&client, &want, unsigned.as_ref()).await {
        Ok(()) => {
            println!("{want}");
            Vec::new()
        }
        Err(errs) => errs,
    };
    for failure in &failures {
        eprintln!("::error::{failure}");
    }
    if failures.is_empty() {
        ExitCode::SUCCESS
    } else {
        ExitCode::FAILURE
    }
}

/// Checks the live envelope and every bundle it names.
async fn check_envelope(
    client: &reqwest::Client,
    want: &Version,
    unsigned: Option<&serde_json::Value>,
) -> Result<(), Vec<String>> {
    let envelope = match check::fetch_envelope(client, ENDPOINT).await {
        Ok(Some(envelope)) => envelope,
        Ok(None) => return Err(vec![format!("{ENDPOINT}: no envelope")]),
        Err(err) => return Err(vec![err.to_string()]),
    };
    let payload = manifest::verify_payload(&envelope, &manifest::keys().pairs)
        .map_err(|err| vec![format!("{ENDPOINT}: refused the manifest: {err}")])?;
    let manifest = live_check::bundles_to_check(&payload, want, unsigned)
        .map_err(|err| vec![format!("{ENDPOINT}: {err}")])?;
    eprintln!("{ENDPOINT} offers {}", manifest.version);
    let mut errs = Vec::new();
    for (target, entry) in &manifest.platforms {
        match download::download(client, entry).await {
            Ok(_) => eprintln!(
                "{target}: {} matches its signed size and SHA-512",
                entry.url
            ),
            Err(err) => errs.push(format!("{target}: {}: {err}", entry.url)),
        }
    }
    if errs.is_empty() {
        Ok(())
    } else {
        Err(errs)
    }
}

fn read_json(path: &str) -> Result<serde_json::Value, String> {
    let json = std::fs::read(path).map_err(|err| err.to_string())?;
    serde_json::from_slice(&json).map_err(|err| err.to_string())
}
