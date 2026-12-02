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

//! System tray menu + the gRPC watches that keep it live: the auth state for
//! the account section, the unread notifications for the icon's dot, the
//! menu's summary line and the tooltip. The pure account-section logic lives
//! in [`account_menu`], the dot's and the line's in [`dot`] and the dot's
//! drawing off macOS in [`icon`]; installing the tray icon and starting the
//! watches is wiring, in `app.rs`.

pub mod account_menu;
pub mod dot;
#[cfg(any(test, not(target_os = "macos")))]
pub mod icon;
#[cfg(target_os = "macos")]
pub mod macos;

use std::future::Future;
use std::sync::Mutex;

use tauri::async_runtime::JoinHandle;
use tauri::menu::{IsMenuItem, Menu, MenuItem, PredefinedMenuItem, SubmenuBuilder};
use tauri::{AppHandle, Manager, Runtime};

use crate::services::sidecar::{Backoff, SidecarService};
use crate::state::AppState;
use account_menu::{
    account_snapshot_from, build_account_descriptor, AccountMenuDescriptor, ACCOUNT_LOGIN_ID,
    ACCOUNT_LOGOUT_ID, ACCOUNT_SETTINGS_ID,
};
use dot::{dot_for, summary_line, Dot};

/// Latest watch snapshots; an account of `None` renders as SignedOut until the
/// stream delivers. Plain `std::sync::Mutex` — no `.await` is ever held under the
/// lock.
#[derive(Default)]
pub(crate) struct TraySnapshots {
    account: Option<account_menu::AccountSnapshot>,
    /// The version of the update on offer (`updater`), if any.
    pub update: Option<String>,
    /// The unread notifications' summary line, once the watch delivers one.
    summary_line: Option<String>,
}

/// The summary line's text until the unread watch delivers, as the webview's
/// bell reads.
const SUMMARY_LINE_UNKNOWN: &str = "Notifications";

/// The menu item holding the summary line in the menu the tray shows, so the
/// unread watch changes its text in place: a rebuilt menu would close one the
/// user has open, and no item moves as notifications arrive. `app.rs` manages
/// one.
pub struct SummaryItem<R: Runtime>(Mutex<Option<MenuItem<R>>>);

impl<R: Runtime> Default for SummaryItem<R> {
    fn default() -> Self {
        Self(Mutex::new(None))
    }
}

/// Stable tray id so the watch supervisor can swap the menu via
/// [`Manager::tray_by_id`] without owning the handle.
pub const TRAY_ID: &str = "main";

/// Accounts are not part of the MVP, so the menu leaves the account section
/// out. The auth-state watch and the menu handlers stay; set this to `true` to
/// bring the section back.
pub const SHOW_ACCOUNT_SECTION: bool = false;

const NEW_WINDOW_ID: &str = "tray_new_window";
const SHOW_MAIN_ID: &str = "tray_show_main";
const SUMMARY_ID: &str = "tray_unread_summary";
const OPEN_NOTIFICATIONS_ID: &str = "tray_open_notifications";
/// Handled in `app.rs`, with the account-settings and update items: they
/// leave the app.
pub const QUIT_ID: &str = "tray_quit";
pub const UPDATE_ID: &str = "tray_update";

/// What a tray menu item does, for the items the app handles itself.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TrayAction {
    Login,
    Logout,
    NewWindow,
    ShowMain,
    OpenNotifications,
}

impl TrayAction {
    pub fn from_id(id: &str) -> Option<Self> {
        match id {
            ACCOUNT_LOGIN_ID => Some(Self::Login),
            ACCOUNT_LOGOUT_ID => Some(Self::Logout),
            NEW_WINDOW_ID => Some(Self::NewWindow),
            SHOW_MAIN_ID => Some(Self::ShowMain),
            OPEN_NOTIFICATIONS_ID => Some(Self::OpenNotifications),
            _ => None,
        }
    }
}

/// Carries out `action` off the main thread the tray event fires on, and
/// returns the task it started.
pub fn run_action<R: Runtime>(app: &AppHandle<R>, action: TrayAction) -> JoinHandle<()> {
    let app = app.clone();
    // Auth actions are fire-and-forget RPCs; the result comes back through the
    // watch stream and rebuilds the menu. Window builds go to the blocking
    // pool — never the main thread (WebView2 deadlock) or an async worker (see
    // `window_manager::on_blocking_pool`).
    match action {
        TrayAction::Login => tauri::async_runtime::spawn(async move {
            let started = app.state::<AppState>().sidecar.start_login().await;
            log_failure(started, "failed to start login from tray");
        }),
        TrayAction::Logout => tauri::async_runtime::spawn(async move {
            let ended = app.state::<AppState>().sidecar.logout().await;
            log_failure(ended, "failed to logout from tray");
        }),
        TrayAction::NewWindow => tauri::async_runtime::spawn_blocking(move || {
            let opened = app.state::<AppState>().window_manager.new_window(&app);
            log_failure(opened, "failed to open window from tray");
        }),
        TrayAction::ShowMain => tauri::async_runtime::spawn_blocking(move || {
            let shown = app
                .state::<AppState>()
                .window_manager
                .show_main_window(&app);
            log_failure(shown, "failed to show main window");
        }),
        TrayAction::OpenNotifications => tauri::async_runtime::spawn_blocking(move || {
            let opened = app.state::<AppState>().window_manager.open_inbox(&app);
            log_failure(opened, "failed to open the notifications from tray");
        }),
    }
}

/// Logs a menu action's failure: a menu callback has no caller to return it to.
fn log_failure(result: crate::error::Result<()>, what: &str) {
    if let Err(err) = result {
        tracing::error!(%err, "{what}");
    }
}

/// Builds the full tray menu — the account section when `account` is given,
/// the update item when `update` names a version, then the static items, with
/// `summary_line` in the disabled summary item. Used for the initial build and
/// every rebuild.
pub fn build_tray_menu<R: Runtime>(
    app: &AppHandle<R>,
    account: Option<AccountMenuDescriptor>,
    update: Option<&str>,
    summary_line: &str,
) -> tauri::Result<Menu<R>> {
    let item = |id: &str, text: &str| MenuItem::with_id(app, id, text, true, None::<&str>);
    let new_window = item(NEW_WINDOW_ID, "New Window")?;
    let show_main = item(SHOW_MAIN_ID, "Show Main Window")?;
    let summary = MenuItem::with_id(app, SUMMARY_ID, summary_line, false, None::<&str>)?;
    let open_notifications = item(OPEN_NOTIFICATIONS_ID, "Open notifications…")?;
    let quit = item(QUIT_ID, "Quit")?;

    let separator = PredefinedMenuItem::separator(app)?;
    let notifications_separator = PredefinedMenuItem::separator(app)?;

    // The version is a parsed SemVer, so it carries no control characters.
    let update = update
        .map(|version| {
            let text = format!("Update to Kubetail {version} and Restart");
            item(UPDATE_ID, &text)
        })
        .transpose()?;
    let update_separator = PredefinedMenuItem::separator(app)?;

    let mut tail: Vec<&dyn IsMenuItem<R>> = Vec::new();
    if let Some(update) = &update {
        tail.push(update);
        tail.push(&update_separator);
    }
    tail.extend_from_slice(&[
        &new_window,
        &show_main,
        &separator,
        &summary,
        &open_notifications,
        &notifications_separator,
        &quit,
    ]);

    let Some(account) = account else {
        return Menu::with_items(app, &tail);
    };

    // Account section: "Sign in / Sign up" when signed out, or a submenu
    // titled with the user's name containing "Account Settings" + "Sign out".
    let acct_menu_item: Box<dyn IsMenuItem<R>> = match account {
        AccountMenuDescriptor::SignedOut => Box::new(item(ACCOUNT_LOGIN_ID, "Sign in / Sign up")?),
        AccountMenuDescriptor::SignedIn { title } => {
            let settings = item(ACCOUNT_SETTINGS_ID, "Account Settings")?;
            let sign_out = item(ACCOUNT_LOGOUT_ID, "Sign out")?;
            let submenu = SubmenuBuilder::new(app, title)
                .item(&settings)
                .item(&sign_out)
                .build()?;
            Box::new(submenu)
        }
    };
    let account_separator = PredefinedMenuItem::separator(app)?;

    let mut items: Vec<&dyn IsMenuItem<R>> = vec![acct_menu_item.as_ref(), &account_separator];
    items.extend(tail);
    Menu::with_items(app, &items)
}

/// The tray menu for the snapshots in [`AppState::tray`]: signed out until
/// the watch delivers one. Once the tray shows it, [`install_summary_item`]
/// makes its summary item the one the unread watch relabels.
pub fn current_tray_menu<R: Runtime>(app: &AppHandle<R>) -> tauri::Result<Menu<R>> {
    // Snapshot under the lock, released before the menu is built.
    let (account_snap, update) = {
        let state = app.state::<AppState>();
        let guard = state.tray.lock().unwrap_or_else(|p| p.into_inner());
        let account = guard
            .account
            .clone()
            .unwrap_or_else(account_menu::AccountSnapshot::signed_out);
        (account, guard.update.clone())
    };
    let account = SHOW_ACCOUNT_SECTION.then(|| build_account_descriptor(&account_snap));
    let line = current_summary_line(app);
    build_tray_menu(app, account, update.as_deref(), &line)
}

/// Makes `menu`'s summary item the [`SummaryItem`] the unread watch relabels.
/// Called only once the tray shows `menu`: while a failed swap leaves the old
/// menu up, the watch keeps relabelling the old item.
pub fn install_summary_item<R: Runtime>(app: &AppHandle<R>, menu: &Menu<R>) {
    if let Some(slot) = app.try_state::<SummaryItem<R>>() {
        let item = menu
            .get(SUMMARY_ID)
            .and_then(|item| item.as_menuitem().cloned());
        *slot.0.lock().unwrap_or_else(|p| p.into_inner()) = item;
    }
}

/// The tray's current summary line: the one the unread watch last delivered,
/// or a placeholder before it does.
pub fn current_summary_line<R: Runtime>(app: &AppHandle<R>) -> String {
    let state = app.state::<AppState>();
    let guard = state.tray.lock().unwrap_or_else(|p| p.into_inner());
    guard
        .summary_line
        .clone()
        .unwrap_or_else(|| SUMMARY_LINE_UNKNOWN.to_string())
}

/// Sets the menu's summary item to `line` in place: no item is added or moved.
pub fn relabel_summary_item<R: Runtime>(app: &AppHandle<R>, line: &str) {
    let Some(slot) = app.try_state::<SummaryItem<R>>() else {
        return;
    };
    let item = slot.0.lock().unwrap_or_else(|p| p.into_inner()).clone();
    if let Some(Err(err)) = item.map(|item| item.set_text(line)) {
        // coverage:ignore-start muda fails to set a text only on a real window system
        tracing::error!(%err, "failed to set the tray's summary line");
        // coverage:ignore-stop
    }
}

/// Supervises the gRPC auth-state watch for the app's lifetime, until
/// [`AppState::shutdown`] is cancelled, as [`follow`] does. `rebuild` redraws
/// the menu after each snapshot: `app.rs` swaps it on the real tray.
pub fn watch_auth_state<R: Runtime>(
    app: AppHandle<R>,
    rebuild: impl Fn(&AppHandle<R>) + Send + 'static,
) -> impl Future<Output = ()> {
    let open = SidecarService::watch_auth_state;
    follow(app, "auth-state tray", open, move |app, auth_state| {
        app.state::<AppState>()
            .tray
            .lock()
            .unwrap_or_else(|p| p.into_inner())
            .account = Some(account_snapshot_from(&auth_state));
        rebuild(app);
    })
}

/// Supervises the gRPC unread notifications' state watch for the app's
/// lifetime, as [`follow`] does. `redraw` draws the icon with a dot, or none,
/// and answers whether it drew; `relabel` sets the summary line in the menu and
/// the tooltip. `app.rs` does both on the real tray. Both stay as they were
/// while the watch is down.
pub fn watch_unread_notifications<R: Runtime>(
    app: AppHandle<R>,
    redraw: impl Fn(&AppHandle<R>, Option<Dot>) -> bool + Send + 'static,
    relabel: impl Fn(&AppHandle<R>, &str) + Send + 'static,
) -> impl Future<Output = ()> {
    let open = SidecarService::watch_unread_notifications_state;
    // The icon starts with no dot. A draw that failed is tried again on the
    // next frame, since only a drawn dot is recorded.
    let mut drawn = None;
    follow(
        app,
        "unread-notifications tray",
        open,
        move |app, unread| {
            let dot = dot_for(&unread);
            if dot != drawn && redraw(app, dot) {
                drawn = dot;
            }
            let line = summary_line(&unread);
            let changed = {
                let state = app.state::<AppState>();
                let mut guard = state.tray.lock().unwrap_or_else(|p| p.into_inner());
                let changed = guard.summary_line.as_deref() != Some(line.as_str());
                guard.summary_line = Some(line.clone());
                changed
            };
            if changed {
                relabel(app, &line);
            }
        },
    )
}

/// Follows a server-streamed watch the sidecar serves, handing each frame to
/// `take`, until [`AppState::shutdown`] is cancelled. Failed opens retry with
/// capped backoff; a stream that ends after delivering data reconnects
/// promptly, one that ends without data backs off (no busy-loop). `name` leads
/// each log line.
async fn follow<R: Runtime, T>(
    app: AppHandle<R>,
    name: &'static str,
    open: impl AsyncFn(&SidecarService) -> crate::error::Result<tonic::Streaming<T>>,
    mut take: impl FnMut(&AppHandle<R>, T),
) {
    let state = app.state::<AppState>();
    let mut backoff = Backoff::default();
    loop {
        let opened = tokio::select! {
            biased;
            _ = state.shutdown.cancelled() => return,
            opened = open(&state.sidecar) => opened,
        };

        let delay = match opened {
            Ok(mut stream) => {
                let mut saw_snapshot = false;
                loop {
                    let msg = tokio::select! {
                        biased;
                        _ = state.shutdown.cancelled() => return,
                        msg = stream.message() => msg,
                    };
                    match msg {
                        Ok(Some(frame)) => {
                            saw_snapshot = true;
                            take(&app, frame);
                        }
                        Ok(None) => break,
                        Err(err) => {
                            tracing::warn!(%err, "{name} watch stream error");
                            break;
                        }
                    }
                }
                if saw_snapshot {
                    tracing::info!("{name} watch ended; reconnecting");
                    backoff.reset()
                } else {
                    let delay = backoff.failed();
                    tracing::warn!(
                        backoff = ?delay,
                        "{name} watch ended before any snapshot; backing off"
                    );
                    delay
                }
            }
            Err(err) => {
                let delay = backoff.failed();
                tracing::warn!(%err, backoff = ?delay, "{name} watch failed; retrying");
                delay
            }
        };

        tokio::select! {
            biased;
            _ = state.shutdown.cancelled() => return,
            _ = tokio::time::sleep(delay) => {}
        }
    }
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use super::*;
    use crate::logging::{capture_thread, captured};
    use crate::services::sidecar::testutil::FakeGrpc;
    use crate::services::sidecar::{AuthState, Identity, UnreadNotificationsState};
    use crate::testutil::{mock_app, window, Scratch};
    use crate::window_manager::Press;

    #[test]
    fn each_menu_id_the_app_handles_names_its_action() {
        for (id, action) in [
            (ACCOUNT_LOGIN_ID, TrayAction::Login),
            (ACCOUNT_LOGOUT_ID, TrayAction::Logout),
            (NEW_WINDOW_ID, TrayAction::NewWindow),
            (SHOW_MAIN_ID, TrayAction::ShowMain),
            (OPEN_NOTIFICATIONS_ID, TrayAction::OpenNotifications),
        ] {
            assert_eq!(TrayAction::from_id(id), Some(action), "{id}");
        }
        // `app.rs` handles these before asking.
        assert_eq!(TrayAction::from_id(ACCOUNT_SETTINGS_ID), None);
        assert_eq!(TrayAction::from_id(QUIT_ID), None);
        assert_eq!(TrayAction::from_id(UPDATE_ID), None);
        assert_eq!(TrayAction::from_id(SUMMARY_ID), None, "it is disabled");
    }

    #[test]
    fn a_failed_action_is_logged_and_a_done_one_is_not() {
        let failed = std::io::Error::other("no sidecar");
        let out = captured(|| {
            log_failure(Err(failed.into()), "failed to start login from tray");
            log_failure(Ok(()), "never written");
        });

        assert!(
            out.contains("failed to start login from tray"),
            "got: {out}"
        );
        assert!(out.contains("no sidecar"), "got: {out}");
        assert!(!out.contains("never written"), "got: {out}");
    }

    /// Opening the watch fails at once with no sidecar, so each attempt waits
    /// out the next backoff; the shutdown ends the task in the middle of one.
    #[tokio::test(start_paused = true)]
    async fn the_auth_state_watch_backs_off_until_shutdown() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));
        let shutdown = app.state::<AppState>().shutdown.clone();
        let (capture, _guard) = capture_thread();

        let watch = tokio::spawn(watch_auth_state(app.handle().clone(), |_| {}));
        // Paused time jumps through the backoffs: 0.5 + 1 + 2 + 4 seconds, then
        // into the fifth wait.
        tokio::time::sleep(Duration::from_secs(8)).await;
        shutdown.cancel();
        watch.await.unwrap();

        let out = capture.text();
        assert_eq!(
            out.matches("auth-state tray watch failed").count(),
            5,
            "{out}"
        );
        assert!(out.contains("backoff=8s"), "the fifth waits 8s: {out}");
    }

    /// Each snapshot is stored and redrawn; a watch that ends after one
    /// reconnects.
    #[tokio::test]
    async fn a_snapshot_redraws_the_menu_and_an_ended_watch_reconnects() {
        let fake = FakeGrpc {
            watch: vec![Ok(AuthState {
                authenticated: true,
                identity: Some(Identity {
                    name: "Ada".into(),
                    ..Identity::default()
                }),
                restoring: false,
            })],
            ..FakeGrpc::default()
        };
        let mut calls = fake.calls.subscribe();
        let served = fake.serve();
        let scratch = Scratch::new();
        let app = mock_app(
            scratch.path(),
            SidecarService::dialing(served.endpoint.clone()),
        );
        let (redrawn, mut redraws) = tokio::sync::mpsc::unbounded_channel();

        let watch = tokio::spawn(watch_auth_state(app.handle().clone(), move |_| {
            redrawn.send(()).unwrap();
        }));
        redraws.recv().await.unwrap();
        calls.wait_for(|calls| *calls >= 2).await.unwrap();
        app.state::<AppState>().shutdown.cancel();
        watch.await.unwrap();

        let tray = app.state::<AppState>().tray.lock().unwrap().account.clone();
        assert_eq!(tray.unwrap().name.as_deref(), Some("Ada"));
    }

    /// A watch that breaks before any snapshot backs off before the next.
    #[tokio::test]
    async fn a_watch_broken_before_a_snapshot_backs_off() {
        let fake = FakeGrpc {
            watch: vec![Err(tonic::Status::internal("broken"))],
            ..FakeGrpc::default()
        };
        let mut calls = fake.calls.subscribe();
        let served = fake.serve();
        let scratch = Scratch::new();
        let app = mock_app(
            scratch.path(),
            SidecarService::dialing(served.endpoint.clone()),
        );
        let (capture, _guard) = capture_thread();

        let watch = tokio::spawn(watch_auth_state(app.handle().clone(), |_| {}));
        calls.wait_for(|calls| *calls >= 2).await.unwrap();
        app.state::<AppState>().shutdown.cancel();
        watch.await.unwrap();

        let out = capture.text();
        assert!(out.contains("auth-state tray watch stream error"), "{out}");
        assert!(out.contains("ended before any snapshot"), "{out}");
    }

    /// An unread state frame counting `critical` and `info`.
    fn unread(critical: i32, info: i32) -> Result<UnreadNotificationsState, tonic::Status> {
        Ok(UnreadNotificationsState {
            total: critical + info,
            critical,
            warning: 0,
            info,
        })
    }

    /// The next value a watch's callback sent on `calls`, with a deadline as
    /// the failsafe.
    async fn next<T>(calls: &mut tokio::sync::mpsc::UnboundedReceiver<T>) -> T {
        tokio::time::timeout(Duration::from_secs(30), calls.recv())
            .await
            .expect("the watch's next call")
            .unwrap()
    }

    /// The icon is redrawn when the dot changes, and not for a frame that
    /// leaves the drawn dot as it was; a draw that failed is tried again on the
    /// next frame. The line is relabelled when it changes, and kept for the
    /// next menu.
    #[tokio::test]
    async fn the_unread_watch_redraws_the_dot_and_relabels_the_line_as_they_change() {
        let frames = vec![unread(1, 3), unread(1, 3), unread(1, 3), unread(0, 0)];
        let served = FakeGrpc {
            unread: frames,
            ..FakeGrpc::default()
        }
        .serve();
        let scratch = Scratch::new();
        let app = mock_app(
            scratch.path(),
            SidecarService::dialing(served.endpoint.clone()),
        );
        let (redrawn, mut redraws) = tokio::sync::mpsc::unbounded_channel();
        let (relabelled, mut relabels) = tokio::sync::mpsc::unbounded_channel();
        let failed_once = std::sync::atomic::AtomicBool::new(false);

        let watch = tokio::spawn(watch_unread_notifications(
            app.handle().clone(),
            move |_, dot| {
                redrawn.send(dot).unwrap();
                // The first draw fails.
                failed_once.swap(true, std::sync::atomic::Ordering::Relaxed)
            },
            move |_, line| relabelled.send(line.to_string()).unwrap(),
        ));
        let drawn = [
            next(&mut redraws).await,
            next(&mut redraws).await,
            next(&mut redraws).await,
        ];
        let lines = [next(&mut relabels).await, next(&mut relabels).await];
        app.state::<AppState>().shutdown.cancel();
        watch.await.unwrap();

        assert_eq!(
            drawn,
            [Some(Dot::Critical), Some(Dot::Critical), None],
            "the failed draw is tried again, then the third frame draws nothing"
        );
        assert_eq!(
            lines,
            ["4 unread · 1 critical · 3 info", "No unread notifications"]
        );
        assert!(
            relabels.try_recv().is_err(),
            "an unchanged line is not set again"
        );
        assert_eq!(
            current_summary_line(app.handle()),
            "No unread notifications"
        );
    }

    /// *Open notifications…* with the main window closed builds it, its press
    /// waiting with no notification, which opens the inbox.
    #[test]
    fn open_notifications_builds_the_closed_main_window_with_a_press_for_the_inbox() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));

        tauri::async_runtime::block_on(run_action(app.handle(), TrayAction::OpenNotifications))
            .unwrap();

        let labels: Vec<String> = app.webview_windows().into_keys().collect();
        assert_eq!(labels, ["main"]);
        assert_eq!(
            app.state::<AppState>().window_manager.take_press("main"),
            Some(Press {
                notification_id: None
            })
        );
    }

    /// With the main window open, *Open notifications…* opens no other window
    /// and tells its page a press waits.
    #[test]
    fn open_notifications_surfaces_the_open_main_window() {
        use tauri::Listener;

        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));
        let main = window(&app, "main");
        let (tx, rx) = std::sync::mpsc::channel();
        main.listen(crate::window_manager::PRESS_WAITING_EVENT, move |_| {
            tx.send(()).unwrap();
        });

        tauri::async_runtime::block_on(run_action(app.handle(), TrayAction::OpenNotifications))
            .unwrap();

        rx.recv_timeout(Duration::from_secs(5)).unwrap();
        assert_eq!(app.webview_windows().len(), 1);
        assert!(app
            .state::<AppState>()
            .window_manager
            .take_press("main")
            .is_some());
    }

    /// Once a quit has begun, *Open notifications…* opens nothing and leaves no
    /// press.
    #[test]
    fn open_notifications_opens_nothing_once_a_quit_has_begun() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));
        app.state::<AppState>().shutdown.cancel();

        tauri::async_runtime::block_on(run_action(app.handle(), TrayAction::OpenNotifications))
            .unwrap();

        assert!(app.webview_windows().is_empty());
        assert_eq!(
            app.state::<AppState>().window_manager.take_press("main"),
            None
        );
    }

    #[test]
    fn a_login_or_logout_with_no_sidecar_fails_quietly() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));

        for action in [TrayAction::Login, TrayAction::Logout] {
            tauri::async_runtime::block_on(run_action(app.handle(), action)).unwrap();
        }
    }

    #[test]
    fn show_main_surfaces_the_open_main_window() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));
        window(&app, "main");

        tauri::async_runtime::block_on(run_action(app.handle(), TrayAction::ShowMain)).unwrap();

        assert_eq!(app.webview_windows().len(), 1);
    }

    #[test]
    fn new_window_opens_nothing_once_a_quit_has_begun() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), SidecarService::without_process(None));
        app.state::<AppState>().shutdown.cancel();

        tauri::async_runtime::block_on(run_action(app.handle(), TrayAction::NewWindow)).unwrap();

        assert!(app.webview_windows().is_empty());
    }

    // AppKit builds menus on the main thread alone, which no test runs on.
    #[cfg(not(target_os = "macos"))]
    mod menu {
        use tauri::menu::MenuItemKind;
        use tauri::test::MockRuntime;

        use super::*;

        /// The ids of `items`, separators left out.
        fn ids(items: &[MenuItemKind<MockRuntime>]) -> Vec<String> {
            items
                .iter()
                .filter(|item| item.as_predefined_menuitem().is_none())
                .map(|item| item.id().0.clone())
                .collect()
        }

        /// The section is hidden for the MVP, so the current menu is the
        /// static items whatever the snapshot.
        #[test]
        fn without_the_account_section_the_menu_is_the_static_items() {
            let scratch = Scratch::new();
            let app = mock_app(scratch.path(), SidecarService::without_process(None));

            let menu = current_tray_menu(app.handle()).unwrap();

            let items = menu.items().unwrap();
            let expected = [
                NEW_WINDOW_ID,
                SHOW_MAIN_ID,
                SUMMARY_ID,
                OPEN_NOTIFICATIONS_ID,
                QUIT_ID,
            ];
            assert_eq!(ids(&items), expected);
        }

        #[test]
        fn signed_out_the_section_offers_sign_in() {
            let scratch = Scratch::new();
            let app = mock_app(scratch.path(), SidecarService::without_process(None));

            let signed_out = Some(AccountMenuDescriptor::SignedOut);
            let menu = build_tray_menu(app.handle(), signed_out, None, "");

            let items = menu.unwrap().items().unwrap();
            let expected = [
                ACCOUNT_LOGIN_ID,
                NEW_WINDOW_ID,
                SHOW_MAIN_ID,
                SUMMARY_ID,
                OPEN_NOTIFICATIONS_ID,
                QUIT_ID,
            ];
            assert_eq!(ids(&items), expected);
        }

        #[test]
        fn signed_in_the_section_is_a_submenu_titled_by_the_user() {
            let scratch = Scratch::new();
            let app = mock_app(scratch.path(), SidecarService::without_process(None));
            let account = AccountMenuDescriptor::SignedIn {
                title: "Ada".into(),
            };

            let menu = build_tray_menu(app.handle(), Some(account), None, "").unwrap();

            let items = menu.items().unwrap();
            let submenu = items[0].as_submenu().unwrap();
            assert_eq!(submenu.text().unwrap(), "Ada");
            let inner = submenu.items().unwrap();
            assert_eq!(ids(&inner), [ACCOUNT_SETTINGS_ID, ACCOUNT_LOGOUT_ID]);
        }

        #[test]
        fn an_update_on_offer_comes_first_and_names_its_version() {
            let scratch = Scratch::new();
            let app = mock_app(scratch.path(), SidecarService::without_process(None));
            let state = app.state::<AppState>();
            state.tray.lock().unwrap().update = Some("1.2.3".into());

            let menu = current_tray_menu(app.handle()).unwrap();

            let items = menu.items().unwrap();
            let expected = [
                UPDATE_ID,
                NEW_WINDOW_ID,
                SHOW_MAIN_ID,
                SUMMARY_ID,
                OPEN_NOTIFICATIONS_ID,
                QUIT_ID,
            ];
            assert_eq!(ids(&items), expected);
            let update = items[0].as_menuitem().unwrap();
            assert_eq!(
                update.text().unwrap(),
                "Update to Kubetail 1.2.3 and Restart"
            );
        }

        /// The summary line is a disabled item, its text a placeholder until
        /// the watch delivers, then the line, changed in place: no item is
        /// added or moved.
        #[test]
        fn the_summary_line_is_a_disabled_item_relabelled_in_place() {
            let scratch = Scratch::new();
            let app = mock_app(scratch.path(), SidecarService::without_process(None));
            app.manage(SummaryItem::<MockRuntime>::default());

            let menu = current_tray_menu(app.handle()).unwrap();
            install_summary_item(app.handle(), &menu);
            let summary = menu.get(SUMMARY_ID).unwrap();
            let summary = summary.as_menuitem().unwrap();
            assert!(!summary.is_enabled().unwrap());
            assert_eq!(summary.text().unwrap(), "Notifications");
            let before = ids(&menu.items().unwrap());

            relabel_summary_item(app.handle(), "4 unread · 1 critical · 3 info");

            assert_eq!(summary.text().unwrap(), "4 unread · 1 critical · 3 info");
            assert_eq!(ids(&menu.items().unwrap()), before);
        }

        /// A menu built but never installed leaves the installed one's
        /// summary item the one relabelled.
        #[test]
        fn a_menu_not_installed_leaves_the_shown_summary_item_relabelled() {
            let scratch = Scratch::new();
            let app = mock_app(scratch.path(), SidecarService::without_process(None));
            app.manage(SummaryItem::<MockRuntime>::default());
            let shown = current_tray_menu(app.handle()).unwrap();
            install_summary_item(app.handle(), &shown);

            let unshown = current_tray_menu(app.handle()).unwrap();
            relabel_summary_item(app.handle(), "2 unread · 2 warning");

            let text = |menu: &Menu<MockRuntime>| {
                let item = menu.get(SUMMARY_ID).unwrap();
                item.as_menuitem().unwrap().text().unwrap()
            };
            assert_eq!(text(&shown), "2 unread · 2 warning");
            assert_eq!(text(&unshown), "Notifications");
        }

        /// A rebuilt menu carries the latest line.
        #[test]
        fn a_rebuilt_menu_carries_the_latest_line() {
            let scratch = Scratch::new();
            let app = mock_app(scratch.path(), SidecarService::without_process(None));
            let state = app.state::<AppState>();
            state.tray.lock().unwrap().summary_line = Some("No unread notifications".into());

            let menu = current_tray_menu(app.handle()).unwrap();
            // With no summary slot managed, installing sets nothing.
            install_summary_item(app.handle(), &menu);

            let summary = menu.get(SUMMARY_ID).unwrap();
            let text = summary.as_menuitem().unwrap().text().unwrap();
            assert_eq!(text, "No unread notifications");
            assert_eq!(
                current_summary_line(app.handle()),
                "No unread notifications"
            );
        }

        /// Without a summary item managed, a relabel sets nothing.
        #[test]
        fn a_relabel_with_no_summary_item_sets_nothing() {
            let scratch = Scratch::new();
            let app = mock_app(scratch.path(), SidecarService::without_process(None));

            relabel_summary_item(app.handle(), "1 unread · 1 info");
        }
    }
}
