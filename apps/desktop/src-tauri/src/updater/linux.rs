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

//! The Linux updater's wiring: the check and the offer, on the real runtime
//! against a real release. Wiring alone; what it decides is in `mod.rs` and
//! `check.rs`. Listed in `.github/codecov.yml`'s `ignore`.

use tauri::{AppHandle, Manager};

use super::check::Release;
use super::Pending;
use crate::state::AppState;

/// Checks for a newer final until the app quits, and keeps the notice's offer
/// to the latest answer. A debug build checks nothing, nor does a build without
/// the `updater` feature, nor an install a package manager owns
/// (`watch_direct_install`).
pub fn spawn_update_checker(app: &AppHandle) {
    app.manage(Pending::<Release>::default());
    if cfg!(debug_assertions) || cfg!(not(feature = "updater")) {
        return;
    }
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        let client = match super::client_builder(&app.package_info().version).build() {
            Ok(client) => client,
            Err(err) => {
                tracing::error!(%err, "failed to build the updater's client");
                return;
            }
        };
        let keys = super::manifest::keys();
        let pairs = [keys.current, keys.standby];
        let installed = app.package_info().version.clone();
        let shutdown = app.state::<AppState>().shutdown.clone();
        let marker = std::env::current_exe().and_then(|exe| super::package_manager_marker(&exe));
        super::watch_direct_install(
            marker,
            shutdown,
            super::Schedule::wall_clock(),
            || super::check::check_release(&client, super::manifest::ENDPOINT, &pairs, &installed),
            |found| {
                super::checked(&app, found);
            },
        )
        .await;
    });
}
