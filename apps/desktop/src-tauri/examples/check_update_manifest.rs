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

//! Checks the live update manifest with the app's own code, against the keys
//! it pins: each pair's envelope must verify and offer `<version>`, and each
//! platform's bundle must download at its signed size and SHA-512. The current
//! pair must serve an envelope; the standby's is absent until a rotation
//! promotes it. Prints each pair that serves one and the version it offers.
//! `check-channels-desktop.yml` runs it with the latest final.
//!
//!   cargo run --example check_update_manifest -- <version>

use std::process::ExitCode;

use kubetail_lib::updater::manifest::{self, Pair};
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

    let keys = manifest::keys();
    let mut failures = Vec::new();
    for (name, pair, required) in [
        ("current", &keys.current, true),
        ("standby", &keys.standby, false),
    ] {
        let id = pair.id();
        match check_pair(&client, pair, &want).await {
            Ok(true) => println!("{name} {want}"),
            Ok(false) if required => failures.push(format!("{name} pair {id}: no envelope")),
            Ok(false) => eprintln!("{name} pair {id}: no envelope"),
            Err(errs) => {
                failures.extend(errs.into_iter().map(|e| format!("{name} pair {id}: {e}")))
            }
        }
    }
    for failure in &failures {
        eprintln!("::error::{failure}");
    }
    if failures.is_empty() {
        ExitCode::SUCCESS
    } else {
        ExitCode::FAILURE
    }
}

/// Checks one pair's envelope, and returns whether it has one.
async fn check_pair(
    client: &reqwest::Client,
    pair: &Pair,
    want: &Version,
) -> Result<bool, Vec<String>> {
    let manifest = match check::fetch(client, pair).await {
        Ok(Some(manifest)) => manifest,
        Ok(None) => return Ok(false),
        Err(err) => return Err(vec![err.to_string()]),
    };
    eprintln!("{} offers {}", pair.endpoint, manifest.version);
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
        Ok(true)
    } else {
        Err(errs)
    }
}
