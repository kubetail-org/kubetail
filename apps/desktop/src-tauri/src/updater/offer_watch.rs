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

//! The update on offer, as a state watch each app window's notice reads.
//! `updater::offer` sets it and the tray's item together, so the two never
//! disagree.

use std::collections::HashMap;
use std::sync::{Mutex, MutexGuard};

use serde::Serialize;
use tauri::ipc::Channel;

/// What the notice's button does.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
pub enum UpdateAction {
    /// Runs the tray item's install (`install_update`).
    Install,
    /// Opens the release's page in the system browser (`open_release_page`).
    Download,
}

impl UpdateAction {
    /// This platform's: macOS and Windows install in the app; a Linux package
    /// is the system's to replace.
    pub fn for_this_platform() -> Self {
        if cfg!(any(target_os = "macos", windows)) {
            Self::Install
        } else {
            Self::Download
        }
    }
}

/// An update on offer: a final newer than the app, from a verified manifest.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct UpdateOffer {
    pub version: String,
    pub action: UpdateAction,
}

/// The release page of a desktop version, as the WinGet and Chocolatey
/// packages link it. The version is a verified manifest's SemVer final, which
/// holds nothing a URL must escape.
pub fn release_page_url(version: &str) -> String {
    format!("https://github.com/kubetail-org/kubetail/releases/tag/desktop%2Fv{version}")
}

/// The offer and each window's channel, keyed by its webview's label, so a
/// reload's subscription replaces its last.
#[derive(Default)]
pub struct UpdateOfferWatch {
    inner: Mutex<Inner>,
}

#[derive(Default)]
struct Inner {
    value: Option<UpdateOffer>,
    channels: HashMap<String, Channel<Option<UpdateOffer>>>,
}

impl UpdateOfferWatch {
    fn lock(&self) -> MutexGuard<'_, Inner> {
        self.inner.lock().unwrap_or_else(|p| p.into_inner())
    }

    /// Sends `channel` the offer, or none, at once, and each change after it.
    pub fn subscribe(&self, label: &str, channel: Channel<Option<UpdateOffer>>) {
        let mut inner = self.lock();
        send(&channel, &inner.value);
        inner.channels.insert(label.to_string(), channel);
    }

    /// Drops the channel of the webview `label`, as its window goes.
    pub fn unsubscribe(&self, label: &str) {
        self.lock().channels.remove(label);
    }

    /// Takes `value` as the offer, sending it to every channel when it changed.
    pub fn set(&self, value: Option<UpdateOffer>) {
        let mut inner = self.lock();
        if inner.value == value {
            return;
        }
        inner.value = value;
        for channel in inner.channels.values() {
            send(channel, &inner.value);
        }
    }

    /// The page of the release on offer, when there is one.
    pub fn release_page(&self) -> Option<String> {
        self.lock()
            .value
            .as_ref()
            .map(|offer| release_page_url(&offer.version))
    }
}

/// Sends a frame; a page gone since is the webview's own teardown to report.
fn send(channel: &Channel<Option<UpdateOffer>>, value: &Option<UpdateOffer>) {
    if let Err(err) = channel.send(value.clone()) {
        tracing::debug!(%err, "an update offer frame went undelivered");
    }
}

#[cfg(test)]
mod tests {
    use std::sync::{Arc, Mutex};

    use tauri::ipc::{Channel, InvokeResponseBody};

    use super::*;

    /// A channel that keeps what it is sent, as JSON text.
    fn recording() -> (Channel<Option<UpdateOffer>>, Arc<Mutex<Vec<String>>>) {
        let sent = Arc::new(Mutex::new(Vec::new()));
        let kept = sent.clone();
        let channel = Channel::new(move |body| {
            if let InvokeResponseBody::Json(json) = body {
                kept.lock().unwrap().push(json);
            }
            Ok(())
        });
        (channel, sent)
    }

    fn download(version: &str) -> Option<UpdateOffer> {
        Some(UpdateOffer {
            version: version.into(),
            action: UpdateAction::Download,
        })
    }

    #[test]
    fn only_macos_and_windows_install_in_the_app() {
        let want = if cfg!(any(target_os = "macos", windows)) {
            UpdateAction::Install
        } else {
            UpdateAction::Download
        };
        assert_eq!(UpdateAction::for_this_platform(), want);
    }

    /// A page that has just loaded learns there is no offer, not nothing.
    #[test]
    fn the_watch_sends_its_value_at_once_even_when_there_is_none() {
        let watch = UpdateOfferWatch::default();
        let (channel, sent) = recording();

        watch.subscribe("main", channel);

        assert_eq!(*sent.lock().unwrap(), ["null"]);
    }

    /// A change reaches every window; the same offer again sends no frame; a
    /// window gone, or reloaded, keeps no channel.
    #[test]
    fn the_watch_sends_a_change_alone() {
        let watch = UpdateOfferWatch::default();
        watch.set(download("1.2.0"));
        let (main, to_main) = recording();
        let (stale, to_stale) = recording();
        let (reloaded, to_reloaded) = recording();
        let (other, to_other) = recording();
        watch.subscribe("main", main);
        watch.subscribe("window-1", stale);
        watch.subscribe("window-1", reloaded);
        watch.subscribe("window-2", other);
        watch.unsubscribe("window-2");

        watch.set(download("1.2.0"));
        watch.set(Some(UpdateOffer {
            version: "1.3.0".into(),
            action: UpdateAction::Install,
        }));
        watch.set(None);

        let first = r#"{"version":"1.2.0","action":"Download"}"#;
        let second = r#"{"version":"1.3.0","action":"Install"}"#;
        assert_eq!(*to_main.lock().unwrap(), [first, second, "null"]);
        assert_eq!(*to_stale.lock().unwrap(), [first]);
        assert_eq!(*to_reloaded.lock().unwrap(), [first, second, "null"]);
        assert_eq!(*to_other.lock().unwrap(), [first]);
    }

    /// A channel whose page is gone is logged and kept no worse.
    #[test]
    fn an_undelivered_frame_is_swallowed() {
        let watch = UpdateOfferWatch::default();
        watch.subscribe("main", Channel::new(|_| Err(tauri::Error::WebviewNotFound)));
        watch.set(download("1.2.0"));
    }

    /// The host names the page from the version it offers; nothing the
    /// webview sends reaches the URL.
    #[test]
    fn the_release_page_is_the_offered_versions() {
        let watch = UpdateOfferWatch::default();
        assert_eq!(watch.release_page(), None);

        watch.set(download("1.2.0"));
        assert_eq!(
            watch.release_page().as_deref(),
            Some("https://github.com/kubetail-org/kubetail/releases/tag/desktop%2Fv1.2.0")
        );

        watch.set(None);
        assert_eq!(watch.release_page(), None);
    }
}
