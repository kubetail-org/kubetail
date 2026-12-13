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

//! Checks the live update manifest with the app's own code: the current pair
//! must verify the envelope, which must offer `<version>`, and each platform's
//! bundle must download at its signed size and SHA-512. Prints the version it
//! offers. An app also accepts the standby pair, but the standby is offline
//! and signs nothing, so an envelope only it verifies is a failure here. `check-channels-desktop.yml` runs it with the latest
//! final.
//!
//!   cargo run --example check_update_manifest -- <version>

use std::process::ExitCode;

use kubetail_lib::updater::manifest::{self, ENDPOINT};
use kubetail_lib::updater::{check, client_builder, download};
use semver::Version;

#[tokio::main(flavor = "current_thread")]
async fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let [want] = args.as_slice() else {
        eprintln!("usage: check_update_manifest <version>");
        return ExitCode::from(2);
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

    let failures = match check_envelope(&client, &want).await {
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
async fn check_envelope(client: &reqwest::Client, want: &Version) -> Result<(), Vec<String>> {
    let manifest = match check::fetch(client, ENDPOINT, &[manifest::keys().current]).await {
        Ok(Some(manifest)) => manifest,
        Ok(None) => return Err(vec![format!("{ENDPOINT}: no envelope")]),
        Err(err) => return Err(vec![err.to_string()]),
    };
    eprintln!("{ENDPOINT} offers {}", manifest.version);
    let mut errs = Vec::new();
    if manifest.version != *want {
        errs.push(format!(
            "offers {}, not the latest final, {want}",
            manifest.version
        ));
    }
    if manifest.platforms.is_empty() {
        errs.push("names no platform".to_owned());
    }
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
