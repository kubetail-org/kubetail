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

//! The updater. The app trusts two pairs of keys, each an ML-DSA-87 and an
//! ECDSA P-384 key, in `update-keys.json`: the current pair and an offline
//! standby. A release build checks each pair's envelope,
//! `https://updates.kubetail.com/desktop/stable/latest-<pair id>.json`, at
//! launch and every 12 hours by the wall clock, verifies it against that pair's
//! two keys, and offers a newer final it finds, replacing the offer when a
//! newer release appears. The offer is a tray item on macOS and Windows and a
//! notice in each app window everywhere (`offer_watch`). On macOS and Windows
//! the user's click downloads the bundle, checks its size and SHA-512 against
//! the verified manifest, installs it, stops the sidecar as a quit does and
//! restarts, so the old sidecar stops before the new one starts. On Linux the
//! notice links the release: the system's package manager owns the install.
//! An install a package manager owns and updates makes no check: a Linux
//! channel's package installs `PACKAGE_MANAGER_MARKER`, and MacPorts builds
//! without the `updater` feature. The webview is granted nothing from the
//! updater plugin.
//! → ADR
//! `docs/adr/2026-12-06-the-updater-trusts-ml-dsa-87-and-ecdsa-p384-pairs-and-a-manifest-signed-at-publication.md`,
//! `docs/adr/2026-12-11-the-host-checks-for-updates-on-every-platform-and-the-webview-shows-its-offer.md`,
//! `docs/adr/2026-12-11-an-install-a-package-manager-owns-makes-no-update-check.md`.
//!
//! This file, `manifest.rs`, `check.rs`, `download.rs` and `offer_watch.rs` are
//! the part every platform compiles and tests; `install.rs` and `platform.rs`
//! hold the plugin, and `linux.rs` the Linux wiring.

pub mod check;
#[cfg_attr(
    target_os = "linux",
    allow(dead_code, reason = "Linux installs no bundle; tested everywhere")
)]
pub mod download;
#[cfg(any(target_os = "macos", windows))]
mod install;
#[cfg(target_os = "linux")]
pub mod linux;
pub mod manifest;
mod offer_watch;
#[cfg(any(target_os = "macos", windows))]
pub mod platform;

pub use offer_watch::{UpdateAction, UpdateOffer, UpdateOfferWatch};

use std::fmt::Display;
use std::future::Future;
use std::io;
use std::path::{Path, PathBuf};
use std::sync::{Mutex, MutexGuard};
use std::time::{Duration, SystemTime};

use tauri::{AppHandle, Manager, Runtime};
use tokio_util::sync::CancellationToken;

use crate::state::AppState;

/// How long after one check the next is due, by the wall clock.
pub const CHECK_INTERVAL: Duration = Duration::from_secs(12 * 60 * 60);

/// How often the checker reads the wall clock. Tokio's timers stop while the
/// machine sleeps, so the first tick after a wake runs the check that came due
/// during the sleep.
pub const CHECK_TICK: Duration = Duration::from_secs(60 * 60);

/// How long one pair's check may take. A check that runs out fails like any
/// other, so the next pair and the next check still run.
pub const CHECK_TIMEOUT: Duration = Duration::from_secs(30);

/// How long a download may go without receiving a byte before it fails.
pub const DOWNLOAD_STALL: Duration = Duration::from_secs(60);

/// The User-Agent of the manifest check and the download, in the sidecar's
/// shape: `kubetail-desktop/<version> (<GOOS>/<GOARCH>)`, Go's platform names.
pub fn user_agent(version: impl Display) -> String {
    format!(
        "kubetail-desktop/{version} ({}/{})",
        go_name(std::env::consts::OS),
        go_name(std::env::consts::ARCH)
    )
}

/// The name Go gives a Rust OS or architecture.
fn go_name(rust: &str) -> &str {
    match rust {
        "macos" => "darwin",
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        other => other,
    }
}

/// The HTTP client of the check and the download, before it is built: the
/// sidecar's User-Agent, and `DOWNLOAD_STALL` as the read timeout, which ends
/// a stalled download.
pub fn client_builder(version: impl Display) -> reqwest::ClientBuilder {
    // reqwest is built with no TLS provider of its own, as the plugin's is;
    // this installs the same one the plugin does, unless one is installed.
    let _ = rustls::crypto::ring::default_provider().install_default();
    reqwest::Client::builder()
        .user_agent(user_agent(version))
        .read_timeout(DOWNLOAD_STALL)
}

/// The file a Linux channel's package installs (the PPA, COPR, OBS, the AUR
/// and GURU), under the prefix the app is installed in: a package manager
/// owns the install and its updates, and its channel says when a release is
/// out. Its one line is the channel's id; the app reads only that it is there.
/// The release's own packages carry none.
#[cfg_attr(
    not(target_os = "linux"),
    allow(dead_code, reason = "only Linux packages carry it")
)]
pub const PACKAGE_MANAGER_MARKER: &str = "lib/kubetail-desktop/install-channel";

/// Where the marker is for the program at `exe`, in `<prefix>/bin`: the
/// sidecar finds bwrap and pasta from its own path the same way, so a package
/// under another prefix needs no patch.
#[cfg_attr(
    not(target_os = "linux"),
    allow(dead_code, reason = "only Linux packages carry the marker")
)]
pub fn package_manager_marker(exe: &Path) -> io::Result<PathBuf> {
    let prefix = exe
        .parent()
        .and_then(Path::parent)
        .ok_or_else(|| io::Error::other("the program is in no install prefix"))?;
    Ok(prefix.join(PACKAGE_MANAGER_MARKER))
}

/// Whether a package manager owns the install, by the marker its package
/// installs at `marker`. An error is a lookup that could not tell.
#[cfg_attr(
    not(target_os = "linux"),
    allow(dead_code, reason = "only Linux packages carry the marker")
)]
pub fn package_manager_owns(marker: &Path) -> io::Result<bool> {
    marker.try_exists()
}

/// The manifest's key for this platform: the plugin's `{{target}}`,
/// `<os>-<arch>` with `darwin` for macOS. A manifest names no Linux target.
#[cfg_attr(
    target_os = "linux",
    allow(dead_code, reason = "Linux installs no bundle; tested everywhere")
)]
pub fn target() -> String {
    target_of(std::env::consts::OS, std::env::consts::ARCH)
}

fn target_of(os: &str, arch: &str) -> String {
    let os = match os {
        "macos" => "darwin",
        other => other,
    };
    format!("{os}-{arch}")
}

/// Runs each pair's check in order and returns the first update found. A failed
/// check does not hide a later pair's update; when no pair finds one, the first
/// failure is returned.
pub async fn check_each<U, E, Fut>(checks: impl IntoIterator<Item = Fut>) -> Result<Option<U>, E>
where
    Fut: Future<Output = Result<Option<U>, E>>,
{
    let mut failed = None;
    for check in checks {
        match check.await {
            Ok(Some(update)) => return Ok(Some(update)),
            Ok(None) => {}
            Err(err) => {
                failed.get_or_insert(err);
            }
        }
    }
    failed.map_or(Ok(None), Err)
}

/// When checks run: at launch, then on the first `tick` after `interval` has
/// passed by `now`.
pub struct Schedule<N> {
    pub interval: Duration,
    pub tick: Duration,
    pub now: N,
}

impl Schedule<fn() -> SystemTime> {
    /// The app's schedule, by the system clock.
    pub fn wall_clock() -> Self {
        Schedule {
            interval: CHECK_INTERVAL,
            tick: CHECK_TICK,
            now: SystemTime::now,
        }
    }
}

impl<N: Fn() -> SystemTime> Schedule<N> {
    /// Whether a check is due at `now`, after the one at `last`.
    fn due(&self, last: SystemTime, now: SystemTime) -> bool {
        match now.duration_since(last) {
            Ok(elapsed) => elapsed >= self.interval,
            // The clock was set back: check rather than wait for it to catch up.
            Err(_) => true,
        }
    }
}

/// Runs `check` on `schedule` until `shutdown`, and hands each answer to
/// `found`: the update, or `None` when no pair has one. A failed check is
/// logged and never reaches `found`, so the offer stands: not knowing of an
/// update is where the user already was.
pub async fn watch<U, E, Fut>(
    shutdown: CancellationToken,
    schedule: Schedule<impl Fn() -> SystemTime>,
    mut check: impl FnMut() -> Fut,
    mut found: impl FnMut(Option<U>),
) where
    E: Display,
    Fut: Future<Output = Result<Option<U>, E>>,
{
    let watching = async {
        let mut ticks = tokio::time::interval(schedule.tick);
        let mut last = None;
        loop {
            // The first tick completes at once: the launch's check.
            ticks.tick().await;
            let now = (schedule.now)();
            if last.is_some_and(|last| !schedule.due(last, now)) {
                continue;
            }
            last = Some(now);
            match check().await {
                Ok(update) => found(update),
                Err(err) => tracing::warn!(%err, "update check failed"),
            }
        }
    };
    shutdown.run_until_cancelled(watching).await;
}

/// Runs `watch` once the marker at `marker` is known to be absent. A package
/// manager that owns the install (`package_manager_owns`) tells the user of a
/// release through its channel, so the app requests nothing; nor does it when
/// the lookup fails, since the marker may be there.
#[cfg_attr(
    not(target_os = "linux"),
    allow(dead_code, reason = "only Linux packages carry the marker")
)]
pub async fn watch_direct_install<U, E, Fut>(
    marker: io::Result<PathBuf>,
    shutdown: CancellationToken,
    schedule: Schedule<impl Fn() -> SystemTime>,
    check: impl FnMut() -> Fut,
    found: impl FnMut(Option<U>),
) where
    E: Display,
    Fut: Future<Output = Result<Option<U>, E>>,
{
    match marker.and_then(|marker| package_manager_owns(&marker)) {
        Ok(false) => watch(shutdown, schedule, check, found).await,
        Ok(true) => tracing::info!("a package manager owns this install; no update check"),
        Err(err) => tracing::warn!(%err, "cannot tell who owns this install; no update check"),
    }
}

/// An update a check found.
pub trait Found {
    fn version(&self) -> &str;
}

/// The update the tray offers, kept until the user takes it.
pub struct Offer<U> {
    update: Option<U>,
    installing: bool,
}

impl<U> Default for Offer<U> {
    fn default() -> Self {
        Offer {
            update: None,
            installing: false,
        }
    }
}

impl<U: Found> Offer<U> {
    /// Takes a check's answer, and returns whether the version offered
    /// changed. The offer follows the latest answer: a newer release replaces
    /// it, and a manifest put back to a final no newer than this app withdraws
    /// it. An install under way ignores the answer.
    pub fn checked(&mut self, found: Option<U>) -> bool {
        if self.installing {
            return false;
        }
        let changed = self.version() != found.as_ref().map(Found::version);
        self.update = found;
        changed
    }

    /// Takes the offered update for the tray's click. Answers are ignored
    /// until the install fails. With none on offer it changes nothing, so a
    /// second click leaves the first's install under way.
    #[cfg_attr(
        target_os = "linux",
        allow(dead_code, reason = "Linux installs nothing; tested everywhere")
    )]
    pub fn take(&mut self) -> Option<U> {
        let update = self.update.take()?;
        self.installing = true;
        Some(update)
    }

    /// Offers again the update an install failed to apply.
    #[cfg_attr(
        target_os = "linux",
        allow(dead_code, reason = "Linux installs nothing; tested everywhere")
    )]
    pub fn failed(&mut self, update: U) {
        self.installing = false;
        self.update = Some(update);
    }

    pub fn version(&self) -> Option<&str> {
        self.update.as_ref().map(Found::version)
    }
}

/// The update on offer, managed per kind of update the platform finds.
pub struct Pending<U>(Mutex<Offer<U>>);

impl<U> Default for Pending<U> {
    fn default() -> Self {
        Pending(Mutex::new(Offer::default()))
    }
}

impl<U> Pending<U> {
    pub fn lock(&self) -> MutexGuard<'_, Offer<U>> {
        self.0.lock().unwrap_or_else(|p| p.into_inner())
    }
}

/// Changes the managed `Pending<U>` and offers the version it then holds
/// (`offer`), under `Pending`'s lock: a check's answer and a click change it
/// from two threads, and the later change is the one every surface shows.
fn change_offer<R: Runtime, U: Found + Send + Sync + 'static, T>(
    app: &AppHandle<R>,
    change: impl FnOnce(&mut Offer<U>) -> T,
) -> T {
    let pending = app.state::<Pending<U>>();
    let mut pending = pending.lock();
    let result = change(&mut pending);
    offer(app, pending.version().map(str::to_owned));
    result
}

/// Takes a check's answer and offers the version it leaves. Returns whether
/// the version changed, so the caller rebuilds the tray's menu.
pub fn checked<R: Runtime, U: Found + Send + Sync + 'static>(
    app: &AppHandle<R>,
    found: Option<U>,
) -> bool {
    change_offer(app, |offer: &mut Offer<U>| {
        let changed = offer.checked(found);
        if changed {
            match offer.version() {
                Some(version) => tracing::info!(%version, "update available"),
                None => tracing::info!("update withdrawn"),
            }
        }
        changed
    })
}

/// Takes the offered update to install and withdraws the offer. The caller
/// rebuilds the tray's menu.
#[cfg_attr(
    target_os = "linux",
    allow(dead_code, reason = "Linux installs nothing; tested everywhere")
)]
pub fn take<R: Runtime, U: Found + Send + Sync + 'static>(app: &AppHandle<R>) -> Option<U> {
    change_offer(app, Offer::take)
}

/// Offers again the update an install failed to apply. The caller rebuilds
/// the tray's menu.
#[cfg_attr(
    target_os = "linux",
    allow(dead_code, reason = "Linux installs nothing; tested everywhere")
)]
pub fn failed<R: Runtime, U: Found + Send + Sync + 'static>(app: &AppHandle<R>, update: U) {
    change_offer(app, |offer: &mut Offer<U>| offer.failed(update));
}

/// Offers `version`, or withdraws the offer, as this platform does.
fn offer<R: Runtime>(app: &AppHandle<R>, version: Option<String>) {
    offer_as(app, version, UpdateAction::for_this_platform());
}

/// Sets the offer each app window's notice reads and, where the app installs
/// it, the tray's item, together.
fn offer_as<R: Runtime>(app: &AppHandle<R>, version: Option<String>, action: UpdateAction) {
    let state = app.state::<AppState>();
    if action == UpdateAction::Install {
        state.tray.lock().unwrap_or_else(|p| p.into_inner()).update = version.clone();
    }
    state
        .update_offer
        .set(version.map(|version| UpdateOffer { version, action }));
}

/// What the notice's Restart to Update runs: the tray item's install. Only
/// macOS and Windows manage one.
pub struct Installer(Box<dyn Fn() + Send + Sync>);

impl Installer {
    #[cfg_attr(
        target_os = "linux",
        allow(dead_code, reason = "Linux installs nothing; tested everywhere")
    )]
    pub fn new(install: impl Fn() + Send + Sync + 'static) -> Self {
        Installer(Box::new(install))
    }

    pub fn install(&self) {
        (self.0)()
    }
}

#[cfg(test)]
mod tests {
    use std::cell::{Cell, RefCell};
    use std::future::ready;
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::Arc;

    use super::*;
    use crate::logging::capture_thread;
    use crate::services::sidecar::SidecarService;
    use crate::testutil::{mock_app, Scratch};

    const INTERVAL: Duration = Duration::from_secs(12 * 60);
    const TICK: Duration = Duration::from_secs(60);

    /// A wall clock that keeps pace with Tokio's paused clock, moved by
    /// `skew`: a jump forward is a sleep, which Tokio's clock does not see,
    /// and a jump back is a clock set back.
    struct Wall {
        start: tokio::time::Instant,
        skew: Cell<i64>,
    }

    impl Wall {
        fn new() -> Self {
            Wall {
                start: tokio::time::Instant::now(),
                skew: Cell::new(0),
            }
        }

        fn now(&self) -> SystemTime {
            let secs = 1_000_000_000 + self.start.elapsed().as_secs() as i64 + self.skew.get();
            SystemTime::UNIX_EPOCH + Duration::from_secs(secs as u64)
        }

        fn schedule(&self) -> Schedule<impl Fn() -> SystemTime + '_> {
            Schedule {
                interval: INTERVAL,
                tick: TICK,
                now: || self.now(),
            }
        }
    }

    /// Runs `watch` on `wall` until `n` checks have run, calling `then` after
    /// the first, and returns when each ran on Tokio's clock.
    async fn check_times(wall: &Wall, n: usize, then: impl Fn()) -> Vec<Duration> {
        let shutdown = CancellationToken::new();
        let times = RefCell::new(Vec::new());
        let check = || {
            times.borrow_mut().push(wall.start.elapsed());
            match times.borrow().len() {
                1 => then(),
                len if len == n => shutdown.cancel(),
                _ => {}
            }
            ready(Ok::<Option<&str>, &str>(None))
        };
        watch(shutdown.clone(), wall.schedule(), check, |_| {}).await;
        times.into_inner()
    }

    #[test]
    fn the_app_checks_every_12_hours_by_the_system_clock() {
        let schedule = Schedule::wall_clock();
        assert_eq!(schedule.interval, Duration::from_secs(12 * 60 * 60));
        assert_eq!(schedule.tick, Duration::from_secs(60 * 60));

        let before = SystemTime::now();
        let now = (schedule.now)();
        assert!(now >= before && now <= SystemTime::now());
    }

    #[tokio::test(start_paused = true)]
    async fn a_check_runs_at_launch_and_again_once_the_interval_has_passed() {
        let wall = Wall::new();
        let times = check_times(&wall, 3, || {}).await;
        assert_eq!(times, [Duration::ZERO, INTERVAL, INTERVAL * 2]);
    }

    #[tokio::test(start_paused = true)]
    async fn the_first_tick_after_a_sleep_runs_the_overdue_check() {
        let wall = Wall::new();
        let slept = || wall.skew.set(INTERVAL.as_secs() as i64);
        let times = check_times(&wall, 2, slept).await;
        assert_eq!(times, [Duration::ZERO, TICK]);
    }

    #[tokio::test(start_paused = true)]
    async fn a_clock_set_back_makes_a_check_due() {
        let wall = Wall::new();
        let set_back = || wall.skew.set(-24 * 60 * 60);
        let times = check_times(&wall, 2, set_back).await;
        assert_eq!(times, [Duration::ZERO, TICK]);
    }

    #[tokio::test(start_paused = true)]
    async fn checks_go_on_after_an_update_is_found_and_a_failure_reaches_only_the_log() {
        let wall = Wall::new();
        let shutdown = CancellationToken::new();
        let mut answers = [
            Ok(None),
            Err("offline"),
            Ok(Some("1.2.3")),
            Ok(Some("1.3.0")),
        ]
        .into_iter();
        let mut found = Vec::new();

        let (capture, guard) = capture_thread();
        watch(
            shutdown.clone(),
            wall.schedule(),
            || ready(answers.next().unwrap()),
            |update| {
                found.push(update);
                if found.len() == 3 {
                    shutdown.cancel();
                }
            },
        )
        .await;
        drop(guard);

        assert_eq!(found, [None, Some("1.2.3"), Some("1.3.0")]);
        let out = capture.text();
        assert!(out.contains("update check failed"), "got: {out}");
        assert!(out.contains("offline"), "got: {out}");
    }

    #[tokio::test(start_paused = true)]
    async fn a_shutdown_ends_the_wait_between_checks() {
        let wall = Wall::new();
        let shutdown = CancellationToken::new();
        let checks = Cell::new(0);
        let check = || {
            checks.set(checks.get() + 1);
            // The first check's answer arrives with the quit.
            shutdown.cancel();
            ready(Ok::<Option<&str>, &str>(None))
        };

        watch(shutdown.clone(), wall.schedule(), check, |_| {}).await;
        assert_eq!(checks.get(), 1);
    }

    #[tokio::test]
    async fn a_shutdown_ends_a_check_in_flight() {
        let wall = Wall::new();
        let shutdown = CancellationToken::new();
        shutdown.cancel();
        let check = || std::future::pending::<Result<Option<&str>, &str>>();

        watch(shutdown, wall.schedule(), check, |_| panic!("no answer")).await;
    }

    impl Found for &str {
        fn version(&self) -> &str {
            self
        }
    }

    #[test]
    fn a_newer_release_replaces_the_offer_and_no_update_withdraws_it() {
        let mut offer = Offer::default();

        assert!(offer.checked(Some("1.2.3")));
        assert_eq!(offer.version(), Some("1.2.3"));

        assert!(!offer.checked(Some("1.2.3")), "the same version");
        assert!(offer.checked(Some("1.3.0")));
        assert_eq!(offer.version(), Some("1.3.0"));

        assert!(offer.checked(None));
        assert_eq!(offer.version(), None);
        assert!(!offer.checked(None));
    }

    #[test]
    fn an_install_under_way_ignores_answers_until_it_fails() {
        let mut offer = Offer::default();
        offer.checked(Some("1.2.3"));

        assert_eq!(offer.take(), Some("1.2.3"));
        assert!(!offer.checked(Some("1.3.0")));
        assert!(!offer.checked(None));
        assert_eq!(offer.version(), None);

        offer.failed("1.2.3");
        assert_eq!(offer.version(), Some("1.2.3"));
        assert!(offer.checked(Some("1.3.0")));
    }

    #[test]
    fn taking_no_offer_starts_no_install() {
        let mut offer = Offer::<&str>::default();
        assert_eq!(offer.take(), None);
        assert!(offer.checked(Some("1.2.3")));
    }

    /// Two windows' clicks: the second finds nothing to take and leaves the
    /// first's install under way.
    #[test]
    fn a_second_take_leaves_the_install_under_way() {
        let mut offer = Offer::default();
        offer.checked(Some("1.2.3"));

        assert_eq!(offer.take(), Some("1.2.3"));
        assert_eq!(offer.take(), None);
        assert!(!offer.checked(Some("1.2.3")));
        assert_eq!(offer.version(), None);
    }

    #[tokio::test]
    async fn the_first_key_to_find_an_update_wins() {
        let checks = [ready(Ok::<_, &str>(None)), ready(Ok(Some("standby")))];
        assert_eq!(check_each(checks).await, Ok(Some("standby")));

        let checks = [
            ready(Ok::<_, &str>(Some("current"))),
            ready(Ok(Some("standby"))),
        ];
        assert_eq!(check_each(checks).await, Ok(Some("current")));
    }

    #[tokio::test]
    async fn a_failed_check_does_not_hide_another_keys_update() {
        let checks = [ready(Err("offline")), ready(Ok(Some("standby")))];
        assert_eq!(check_each(checks).await, Ok(Some("standby")));

        let checks = [
            ready(Err("offline")),
            ready(Ok::<Option<()>, _>(None)),
            ready(Err("refused")),
        ];
        assert_eq!(check_each(checks).await, Err("offline"));

        let checks = [ready(Ok::<Option<()>, &str>(None)), ready(Ok(None))];
        assert_eq!(check_each(checks).await, Ok(None));
    }

    /// The id a pair's envelope is named after; a placeholder until the keys
    /// exist, which `scripts/check-update-keys.sh` refuses to release.
    fn expected_id(pair: &manifest::Pair) -> String {
        if pair.ml_dsa_87.is_empty() {
            "0000000000000000".to_owned()
        } else {
            pair.id()
        }
    }

    /// The id an envelope URL names: `latest-<id>.json` in the desktop's stable
    /// channel.
    fn endpoint_id(endpoint: &str) -> &str {
        endpoint
            .strip_prefix("https://updates.kubetail.com/desktop/stable/latest-")
            .and_then(|name| name.strip_suffix(".json"))
            .expect("updates.kubetail.com's latest-<pair id>.json")
    }

    /// Fails unless each pair's endpoint names its id and the standby is a
    /// second pair. Placeholder keys, until they exist, pass.
    fn assert_pinned(keys: &manifest::Keys) {
        for (name, pair) in [("current", &keys.current), ("standby", &keys.standby)] {
            assert_eq!(
                endpoint_id(&pair.endpoint),
                expected_id(pair),
                "the {name} endpoint names the {name} pair"
            );
            assert_eq!(
                pair.ml_dsa_87.is_empty(),
                pair.ecdsa_p384.is_empty(),
                "the {name} pair is both keys or a placeholder"
            );
        }
        let placeholders = keys.current.ml_dsa_87.is_empty() && keys.standby.ml_dsa_87.is_empty();
        assert!(
            placeholders
                || (keys.current.ml_dsa_87 != keys.standby.ml_dsa_87
                    && keys.current.ecdsa_p384 != keys.standby.ecdsa_p384),
            "the standby is a second pair"
        );
    }

    /// A fixture pair with the endpoint `update-keys.json` would give it.
    fn pinned_fixture(name: &str) -> manifest::Pair {
        let pair = manifest::tests::fixture_pair(name);
        manifest::Pair {
            endpoint: format!(
                "https://updates.kubetail.com/desktop/stable/latest-{}.json",
                pair.id()
            ),
            ..pair
        }
    }

    /// The app trusts what `update-keys.json` names: the current pair and the
    /// standby, each with the envelope named after its id. The plugin's own
    /// check is unused: it has no endpoint, and its key is unset.
    #[test]
    fn the_updater_pins_its_keys_and_manifests() {
        assert_pinned(&manifest::keys());
        assert_pinned(&manifest::Keys {
            current: pinned_fixture("current"),
            standby: pinned_fixture("standby"),
        });

        let config: serde_json::Value =
            serde_json::from_str(include_str!("../../tauri.conf.json")).unwrap();
        let updater = &config["plugins"]["updater"];
        assert_eq!(updater["pubkey"], "");
        assert!(updater.get("endpoints").is_none());
        assert!(updater.get("dangerousInsecureTransportProtocol").is_none());
        assert!(updater.get("dangerousAcceptInvalidCerts").is_none());
        assert!(updater.get("dangerousAcceptInvalidHostnames").is_none());
    }

    #[test]
    fn the_target_is_the_plugins() {
        assert_eq!(target_of("macos", "aarch64"), "darwin-aarch64");
        assert_eq!(target_of("macos", "x86_64"), "darwin-x86_64");
        assert_eq!(target_of("windows", "x86_64"), "windows-x86_64");
        assert_eq!(target_of("windows", "aarch64"), "windows-aarch64");
        assert_eq!(
            target(),
            target_of(std::env::consts::OS, std::env::consts::ARCH)
        );
    }

    /// An update's MSI replaces the installed one only under the same upgrade
    /// code, and WinGet finds an install the updater moved on by it. It is the
    /// code Tauri derived from the product name before it was pinned.
    #[test]
    fn the_msi_keeps_its_upgrade_code() {
        let config: serde_json::Value =
            serde_json::from_str(include_str!("../../tauri.conf.json")).unwrap();
        assert_eq!(
            config["bundle"]["windows"]["wix"]["upgradeCode"],
            "48697836-5fe4-57f7-b31a-290a377947ca"
        );
    }

    #[test]
    fn the_user_agent_names_the_desktop_app_as_the_sidecar_does() {
        let platform = format!(
            "{}/{}",
            go_name(std::env::consts::OS),
            go_name(std::env::consts::ARCH)
        );
        assert_eq!(
            user_agent("1.2.3"),
            format!("kubetail-desktop/1.2.3 ({platform})")
        );
        assert_eq!(go_name("macos"), "darwin");
        assert_eq!(go_name("windows"), "windows");
        assert_eq!(go_name("x86_64"), "amd64");
        assert_eq!(go_name("aarch64"), "arm64");
    }

    /// The notice and the tray's item are set together, so they never name
    /// different versions; the tray offers only an install.
    #[test]
    fn an_offer_reaches_the_notice_and_the_tray_where_the_app_installs() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));
        let state = app.state::<AppState>();
        let tray = || state.tray.lock().unwrap().update.clone();
        let page = || state.update_offer.release_page();

        offer_as(app.handle(), Some("1.2.3".into()), UpdateAction::Install);
        assert_eq!(tray().as_deref(), Some("1.2.3"));
        assert!(page().is_some_and(|url| url.ends_with("v1.2.3")));

        offer_as(app.handle(), None, UpdateAction::Install);
        assert_eq!(tray(), None);
        assert_eq!(page(), None);

        offer_as(app.handle(), Some("1.2.3".into()), UpdateAction::Download);
        assert_eq!(tray(), None);
        assert!(page().is_some_and(|url| url.ends_with("v1.2.3")));

        offer(app.handle(), Some("1.3.0".into()));
        let installs = UpdateAction::for_this_platform() == UpdateAction::Install;
        assert_eq!(tray().is_some(), installs);
        assert!(page().is_some_and(|url| url.ends_with("v1.3.0")));
    }

    #[test]
    fn an_answer_is_offered_only_when_the_version_changes() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));
        app.manage(Pending::<&'static str>::default());
        let page = || app.state::<AppState>().update_offer.release_page();

        assert!(checked(app.handle(), Some("1.2.3")));
        assert!(page().is_some_and(|url| url.ends_with("v1.2.3")));
        assert!(!checked(app.handle(), Some("1.2.3")));

        assert!(checked::<_, &str>(app.handle(), None));
        assert_eq!(page(), None);
        assert!(!checked::<_, &str>(app.handle(), None));
    }

    /// A take withdraws the offer from the notice with the update it takes, and
    /// a failed install puts both back; a check that answers meanwhile offers
    /// nothing.
    #[test]
    fn a_take_withdraws_the_offer_until_the_install_fails() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));
        app.manage(Pending::<&'static str>::default());
        let page = || app.state::<AppState>().update_offer.release_page();
        checked(app.handle(), Some("1.2.3"));

        assert_eq!(take::<_, &str>(app.handle()), Some("1.2.3"));
        assert_eq!(page(), None);
        assert_eq!(take::<_, &str>(app.handle()), None);
        assert!(!checked(app.handle(), Some("1.2.3")));
        assert_eq!(page(), None);

        failed(app.handle(), "1.2.3");
        assert!(page().is_some_and(|url| url.ends_with("v1.2.3")));
    }

    /// A change publishes while it holds `Pending`'s lock, so a slower change
    /// cannot publish over a later one. The frame sent on subscribing is the
    /// watch's own.
    #[test]
    fn an_offer_is_published_under_the_pending_lock() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));
        app.manage(Pending::<&'static str>::default());
        let locked = Arc::new(Mutex::new(Vec::new()));
        let (seen, handle) = (locked.clone(), app.handle().clone());
        let channel = tauri::ipc::Channel::new(move |_| {
            let pending = handle.state::<Pending<&'static str>>();
            seen.lock().unwrap().push(pending.0.try_lock().is_err());
            Ok(())
        });
        app.state::<AppState>()
            .update_offer
            .subscribe("main", channel);

        checked(app.handle(), Some("1.2.3"));
        take::<_, &str>(app.handle());
        failed(app.handle(), "1.2.3");

        assert_eq!(*locked.lock().unwrap(), [false, true, true, true]);
    }

    /// The webview's Restart to Update runs what it was given: the tray's install.
    #[test]
    fn the_installer_runs_its_install() {
        let runs = Arc::new(AtomicUsize::new(0));
        let counted = runs.clone();
        let installer = Installer::new(move || {
            counted.fetch_add(1, Ordering::SeqCst);
        });
        installer.install();
        assert_eq!(runs.load(Ordering::SeqCst), 1);
    }

    /// Runs `watch_direct_install` against a server that counts its requests,
    /// until one answer arrives or the marker stops it, and returns the count.
    async fn requests_with_marker(marker: io::Result<PathBuf>) -> usize {
        use download::tests::{client, ok, serve};

        let requests = Arc::new(AtomicUsize::new(0));
        let counted = requests.clone();
        let base = serve(move |_, stream| {
            counted.fetch_add(1, Ordering::SeqCst);
            ok(stream, manifest::tests::fixture("current-1.2.0.json"))
        })
        .await;
        let pairs = [manifest::Pair {
            endpoint: format!("{base}/current"),
            ..manifest::tests::fixture_pair("current")
        }];
        let installed = semver::Version::new(1, 0, 0);
        let client = client();
        let shutdown = CancellationToken::new();
        let mut found = Vec::new();

        watch_direct_install(
            marker,
            shutdown.clone(),
            Schedule::wall_clock(),
            || check::check_release_pairs(&client, &pairs, &installed),
            |release| {
                found.push(release);
                shutdown.cancel();
            },
        )
        .await;

        assert_eq!(found.len(), requests.load(Ordering::SeqCst));
        requests.load(Ordering::SeqCst)
    }

    /// An install a package manager owns asks `updates.kubetail.com` nothing:
    /// its channel tells the user of a release.
    #[tokio::test]
    async fn a_package_manager_install_makes_no_update_request() {
        let scratch = Scratch::new();
        let marker = scratch.path().join("install-channel");
        std::fs::write(&marker, "ppa:kubetail/kubetail\n").unwrap();
        assert!(package_manager_owns(&marker).unwrap());
        assert_eq!(requests_with_marker(Ok(marker)).await, 0);
    }

    /// A lookup that fails has not shown the marker absent, so the app asks
    /// nothing: a program with no path to look from, and a marker it cannot
    /// look up.
    #[tokio::test]
    async fn an_install_of_unknown_owner_makes_no_update_request() {
        let no_exe = io::Error::other("no path to the program");
        assert_eq!(requests_with_marker(Err(no_exe)).await, 0);

        let scratch = Scratch::new();
        let marker = scratch.path().join("install\0channel");
        assert!(package_manager_owns(&marker).is_err());
        assert_eq!(requests_with_marker(Ok(marker)).await, 0);
    }

    #[tokio::test]
    async fn a_direct_install_checks_at_launch() {
        let scratch = Scratch::new();
        let marker = scratch.path().join("install-channel");
        assert!(!package_manager_owns(&marker).unwrap());
        assert_eq!(requests_with_marker(Ok(marker)).await, 1);
    }

    /// No marker means a direct install, so the release's own packages carry
    /// none: only a channel's package does.
    #[test]
    fn the_release_packages_carry_no_package_manager_marker() {
        let linux: serde_json::Value =
            serde_json::from_str(include_str!("../../tauri.linux.conf.json")).unwrap();
        for format in ["deb", "rpm"] {
            let files = linux["bundle"]["linux"][format]["files"]
                .as_object()
                .unwrap();
            assert!(
                !files.contains_key("/usr/lib/kubetail-desktop/install-channel"),
                "the release's {format} carries the marker"
            );
        }
    }

    /// The marker sits under the prefix the program is installed in, where
    /// each channel's package writes it.
    #[test]
    fn the_marker_is_found_from_the_programs_own_prefix() {
        assert_eq!(
            package_manager_marker(Path::new("/usr/bin/kubetail-desktop")).unwrap(),
            PathBuf::from("/usr/lib/kubetail-desktop/install-channel")
        );
        assert_eq!(
            package_manager_marker(Path::new("/opt/kubetail/bin/kubetail-desktop")).unwrap(),
            PathBuf::from("/opt/kubetail/lib/kubetail-desktop/install-channel")
        );
        assert!(package_manager_marker(Path::new("/")).is_err());
    }
}
