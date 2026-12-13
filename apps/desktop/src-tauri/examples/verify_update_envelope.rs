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

//! Checks an envelope before publication with the app's own code: the current
//! pair of `<update-keys.json>` must verify it, and it must offer `<version>`.
//! `publish-desktop-updates.yml` runs it between signing and the upload, so
//! nothing an app would refuse replaces the live envelope.
//!
//!   cargo run --example verify_update_envelope -- <envelope> <update-keys.json> <version>

use std::process::ExitCode;

use kubetail_lib::updater::manifest::{self, Keys};
use semver::Version;

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let [envelope, keys, version] = args.as_slice() else {
        eprintln!("usage: verify_update_envelope <envelope> <update-keys.json> <version>");
        return ExitCode::from(2);
    };
    match verify(envelope, keys, version) {
        Ok(()) => ExitCode::SUCCESS,
        Err(err) => {
            eprintln!("{envelope}: {err}");
            ExitCode::FAILURE
        }
    }
}

fn verify(envelope: &str, keys: &str, version: &str) -> Result<(), String> {
    let want = Version::parse(version).map_err(|err| format!("not a version: {version}: {err}"))?;
    let keys: Keys = std::fs::read(keys)
        .map_err(|err| format!("reading {keys}: {err}"))
        .and_then(|json| serde_json::from_slice(&json).map_err(|err| format!("{keys}: {err}")))?;
    let envelope = std::fs::read(envelope).map_err(|err| err.to_string())?;
    let manifest = manifest::verify(&envelope, &[keys.current]).map_err(|err| err.to_string())?;
    if manifest.version != want {
        return Err(format!("offers {}, not {want}", manifest.version));
    }
    Ok(())
}
