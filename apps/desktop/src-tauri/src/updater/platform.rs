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

//! The updater's wiring: the check, the offer and the install, on the real
//! runtime against a real release. Wiring alone; what it decides is in
//! `mod.rs`, `check.rs`, `download.rs`, `install.rs` and `lib.rs`. Listed in
//! `.github/codecov.yml`'s `ignore`.

use std::sync::{Mutex, MutexGuard};

use tauri::plugin::TauriPlugin;
use tauri::{AppHandle, Manager, Runtime};
use tauri_plugin_updater::{Config, UpdaterExt};

use super::check::Available;
use super::{Found, Offer};
use crate::state::AppState;

/// The update the tray offers.
#[derive(Default)]
struct Pending(Mutex<Offer<Available>>);

impl Pending {
    fn lock(&self) -> MutexGuard<'_, Offer<Available>> {
        self.0.lock().unwrap_or_else(|p| p.into_inner())
    }
}

/// The plugin, configured by `plugins.updater` in `tauri.conf.json`, which
/// names no endpoint: the host checks the manifests itself, and the plugin
/// installs a verified bundle. It registers commands, but no capability
/// grants them.
pub fn plugin<R: Runtime>() -> TauriPlugin<R, Config> {
    tauri_plugin_updater::Builder::new().build()
}

/// The HTTP client of the check and the download.
fn client(app: &AppHandle) -> reqwest::Result<reqwest::Client> {
    super::client_builder(&app.package_info().version).build()
}

/// Checks for an update until the app quits, and keeps the tray's offer to the
/// latest answer. A debug build checks nothing: it is not an installed app.
/// Nor does a build without the `updater` feature: a package manager that
/// builds the app, MacPorts, owns the install and its updates.
pub fn spawn_update_checker(app: &AppHandle, rebuild: fn(&AppHandle)) {
    app.manage(Pending::default());
    if cfg!(debug_assertions) || cfg!(not(feature = "updater")) {
        return;
    }
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        let client = match client(&app) {
            Ok(client) => client,
            Err(err) => {
                tracing::error!(%err, "failed to build the updater's client");
                return;
            }
        };
        let keys = super::manifest::keys();
        let pairs = [keys.current, keys.standby];
        let target = super::target();
        let installed = app.package_info().version.clone();
        let shutdown = app.state::<AppState>().shutdown.clone();
        super::watch(
            shutdown,
            super::Schedule::wall_clock(),
            || super::check::check_pairs(&client, &pairs, &target, &installed),
            |found| {
                let pending = app.state::<Pending>();
                let mut offer = pending.lock();
                if !offer.checked(found) {
                    return;
                }
                let version = offer.version().map(str::to_owned);
                drop(offer);
                match &version {
                    Some(version) => tracing::info!(%version, "update available"),
                    None => tracing::info!("update withdrawn"),
                }
                super::offer(&app, version);
                rebuild(&app);
            },
        )
        .await;
    });
}

/// The tray's update item: downloads the offered bundle, checks its size and
/// SHA-512 against the verified manifest, installs it, stops the sidecar and
/// restarts. The offer is withdrawn while it runs and comes back if it fails
/// before the sidecar is stopped.
pub fn install(app: &AppHandle, rebuild: fn(&AppHandle)) {
    let Some(update) = app.state::<Pending>().lock().take() else {
        return;
    };
    super::offer(app, None);
    rebuild(app);

    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        let version = update.version().to_owned();
        tracing::info!(%version, "downloading update");
        let downloaded = match client(&app) {
            Ok(client) => super::download::download(&client, &update.entry).await,
            Err(err) => Err(err.into()),
        };
        let bytes = match downloaded {
            Ok(bytes) => bytes,
            Err(err) => {
                tracing::error!(%err, "update download failed");
                offer_again(&app, update, rebuild);
                return;
            }
        };
        if app.state::<AppState>().shutdown.is_cancelled() {
            return;
        }
        let prepared = match super::install::prepare(builder(&app), &update) {
            Ok(prepared) => prepared,
            Err(err) => {
                tracing::error!(%err, "update install failed");
                offer_again(&app, update, rebuild);
                return;
            }
        };

        // Blocking: on macOS `install` swaps the app bundle, and `stop_for_install`
        // waits for the sidecar. On Windows `install` stops the sidecar through
        // `builder`'s `on_before_exit`, then ends the process itself.
        let installing_app = app.clone();
        let installed = tauri::async_runtime::spawn_blocking(move || {
            prepared.install(bytes)?;
            tauri_plugin_updater::Result::Ok(crate::stop_for_install(&installing_app))
        })
        .await;
        match installed {
            // The restart's `ExitRequested` cannot be prevented, so the sidecar
            // is stopped before it is raised.
            Ok(Ok(true)) => {
                tracing::info!(%version, "update installed; restarting");
                app.request_restart();
            }
            Ok(Ok(false)) => {
                tracing::info!(%version, "update installed; a quit is under way");
            }
            Ok(Err(err)) => {
                tracing::error!(%err, "update install failed");
                if app.state::<AppState>().shutdown.is_cancelled() {
                    // The sidecar was stopped for an installer that did not start.
                    app.exit(0);
                } else {
                    offer_again(&app, update, rebuild);
                }
            }
            Err(err) => tracing::error!(%err, "update install did not finish"),
        }
    });
}

fn offer_again(app: &AppHandle, update: Available, rebuild: fn(&AppHandle)) {
    super::offer(app, Some(update.version().to_owned()));
    app.state::<Pending>().lock().failed(update);
    rebuild(app);
}

/// The builder, with the stop the Windows installer runs before it starts
/// `msiexec` and ends the process: that path raises no `ExitRequested` and no
/// `RunEvent::Exit`, so it stops the sidecar, releases the plugins and runs
/// `exited` itself, whose kill ends a sidecar the stop left running before
/// the installer finds its executable locked.
fn builder(app: &AppHandle) -> tauri_plugin_updater::UpdaterBuilder {
    let hook = app.clone();
    app.updater_builder().on_before_exit(move || {
        crate::stop_for_install(&hook);
        hook.cleanup_before_exit();
        crate::exited(&hook);
    })
}
