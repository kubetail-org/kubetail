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

//! The notifications the Local Server marks for the OS, shown as OS notifications.
//! The Local Server decides which; the host words them, with a window open or none.
//! Each body is fixed text per event type around labels a producer read,
//! stripped and bounded here. macOS sends through its notification center
//! (`macos.rs`), Windows and Linux through `tauri-plugin-notification`, which
//! no window is granted. Each reports a press, which [`pressed`] hands a
//! window. The highest delivery `seq` handled is kept in
//! `<state>/desktop/os-notifications.json` (`handled.rs`), so a launch shows what
//! committed while the app was closed or quitting.

pub mod handled;
#[cfg(target_os = "macos")]
pub mod macos;
mod permission;

use std::collections::{BTreeSet, VecDeque};
use std::path::{Path, PathBuf};
#[cfg(not(target_os = "macos"))]
use std::sync::Mutex;
use std::time::Duration;

use futures_util::{Stream, StreamExt};
use tauri::{AppHandle, Manager, Runtime};
use tokio::time::Instant;
use tokio_util::sync::CancellationToken;

pub use permission::{OsNotificationPermission, OsNotificationPermissionWatch};

use crate::services::server::os_notification_event_feed_frame::Type as FrameType;
use crate::services::server::{Backoff, OsNotificationDelivery, OsNotificationEventFeedFrame};
use crate::state::AppState;
use crate::window_manager::WindowManager;
use crate::window_title::visible;

/// Every notification's title.
pub const TITLE: &str = "Kubetail";

/// How long a live group takes notifications after its first.
const GROUP_WINDOW: Duration = Duration::from_secs(2);

/// The most notifications a group shows; the rest are counted in one more.
const MAX_SHOWN: usize = 5;

/// The most notifications a snapshot holds: the host neither shows nor
/// withdraws an older one.
const MAX_SNAPSHOT: usize = 100;

/// The event type whose body names an incident's subject, target and signal.
const INCIDENT_ALERTED: &str = "incident_alerted";

/// The body of an event type this build lacks. It carries no label, since the
/// host knows no wording around them.
const UNKNOWN_BODY: &str = "New notification";

/// The most characters of each label a body keeps.
const MAX_SUBJECT_CHARS: usize = 120;
const MAX_TARGET_CHARS: usize = 60;
const MAX_SIGNAL_CHARS: usize = 60;

/// The prefix of a summary's identifier on macOS. A notification's own
/// identifier is its id, which the Local Server mints without it.
#[cfg(any(test, target_os = "macos"))]
const SUMMARY_PREFIX: &str = "summary/";

/// How many of the newest notifications the plugin showed a press still names.
#[cfg(not(target_os = "macos"))]
const MAX_PRESSABLE: usize = 64;

/// One OS notification to show.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Notice {
    pub kind: NoticeKind,
    pub body: String,
}

/// What a notice shows, and so what its press names.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum NoticeKind {
    /// One notification: its id, and its delivery's `seq`, the integer the
    /// plugin shows it under.
    Notification { id: String, seq: i64 },
    /// The count of the notifications a group does not show, named by the
    /// group's highest `seq`: no run gives one twice, so a summary never
    /// replaces an earlier run's still in the notification center.
    Summary(i64),
}

impl NoticeKind {
    /// The identifier macOS shows the notice under and reports its press by:
    /// the notification's id, or `summary/<n>`.
    #[cfg(any(test, target_os = "macos"))]
    pub fn identifier(&self) -> String {
        match self {
            NoticeKind::Notification { id, .. } => id.clone(),
            NoticeKind::Summary(n) => format!("{SUMMARY_PREFIX}{n}"),
        }
    }

    /// The integer the plugin shows the notice under: a notification's `seq`,
    /// or a summary's negated, so neither names the other. `None` past 32 bits.
    #[cfg(not(target_os = "macos"))]
    fn plugin_id(&self) -> Option<i32> {
        match self {
            NoticeKind::Notification { seq, .. } => i32::try_from(*seq).ok().filter(|id| *id > 0),
            NoticeKind::Summary(n) => i32::try_from(*n).ok().filter(|id| *id > 0).map(|id| -id),
        }
    }
}

impl Notice {
    #[cfg(any(test, target_os = "macos"))]
    pub fn identifier(&self) -> String {
        self.kind.identifier()
    }
}

/// The notification the notice shown under `identifier` names; none for a
/// summary.
#[cfg(any(test, target_os = "macos"))]
pub fn notification_of(identifier: &str) -> Option<&str> {
    (!identifier.starts_with(SUMMARY_PREFIX)).then_some(identifier)
}

/// The body of the OS notification for `delivery`: fixed text per event type
/// around its labels, each stripped of what draws as nothing and cut to its
/// bound.
pub fn body(delivery: &OsNotificationDelivery) -> String {
    let label = |key: &str, max: usize| {
        let text = delivery.labels.get(key).map_or("", String::as_str);
        visible(text, max)
    };
    match delivery.event_type.as_str() {
        INCIDENT_ALERTED => format!(
            "{} on {}: {}",
            label("subject", MAX_SUBJECT_CHARS),
            label("target", MAX_TARGET_CHARS),
            label("signal", MAX_SIGNAL_CHARS),
        ),
        _ => UNKNOWN_BODY.to_string(),
    }
}

/// Where the relay shows what it decides: the OS, or a test's record.
pub trait Surface {
    /// Whether a Kubetail window has focus, read as each group is shown.
    fn focused(&self) -> bool;
    fn show(&self, notice: Notice);
    /// Takes back the notice of `kind`, read, where the platform can.
    fn withdraw(&self, kind: NoticeKind);
}

/// What the listener keeps across its streams: when the host launched, the
/// highest `seq` an earlier run handled, the highest this run has seen, and the
/// group it is filling.
struct Groups {
    launched_at_ms: i64,
    /// Read from `os-notifications.json` at launch; `None` on a first launch,
    /// which cuts at the launch instead.
    earlier: Option<i64>,
    seen: i64,
    /// The highest `seq` of the snapshot being read, 0 for none. It counts as
    /// seen only once the snapshot's Bookmark arrives.
    snapshot_highest: i64,
    /// What `os-notifications.json` holds, as far as this run knows.
    saved: Option<i64>,
    group: Vec<OsNotificationDelivery>,
    /// The newest `seq`s whose withdrawal was asked, at most [`MAX_SNAPSHOT`],
    /// so a snapshot that sends one again asks none.
    withdrawn: BTreeSet<i64>,
    /// Each summary this run made, by its `seq`, with the `seq`s it counts
    /// that are still unread; the newest [`MAX_SNAPSHOT`].
    summaries: VecDeque<(i64, BTreeSet<i64>)>,
}

impl Groups {
    fn new(launched_at_ms: i64, earlier: Option<i64>) -> Self {
        Self {
            launched_at_ms,
            earlier,
            seen: 0,
            snapshot_highest: 0,
            saved: earlier,
            group: Vec::new(),
            withdrawn: BTreeSet::new(),
            summaries: VecDeque::new(),
        }
    }

    /// Stores [`Groups::handled_seq`] at `path` when it differs from what was
    /// last stored. A failed write is retried at the next group.
    fn save(&mut self, path: &Path) {
        let seq = self.handled_seq();
        if self.saved == Some(seq) {
            return;
        }
        match handled::write(path, seq) {
            Ok(()) => self.saved = Some(seq),
            Err(err) => tracing::warn!(%err, "failed to store the handled OS notification"),
        }
    }

    /// Marks `delivery` seen, `false` for one seen already. A stream sends
    /// new notifications in commit order, so every one at or below the highest
    /// seen was seen, on this stream or an earlier one.
    fn see(&mut self, delivery: &OsNotificationDelivery) -> bool {
        if delivery.seq <= self.seen {
            return false;
        }
        self.seen = delivery.seq;
        true
    }

    /// Takes a snapshot's unread `delivery` into the group, unless seen
    /// already or handled by an earlier run. Nothing counts as seen until
    /// [`Groups::end_snapshot`].
    fn take_snapshot(&mut self, delivery: OsNotificationDelivery) {
        self.snapshot_highest = self.snapshot_highest.max(delivery.seq);
        if delivery.seq > self.seen && !self.handled_earlier(&delivery) {
            self.group.push(delivery);
        }
    }

    /// Takes a live unread `delivery` into the group, `false` for one seen
    /// already or handled by an earlier run.
    fn take(&mut self, delivery: OsNotificationDelivery) -> bool {
        if !self.see(&delivery) || self.handled_earlier(&delivery) {
            return false;
        }
        self.group.push(delivery);
        true
    }

    /// Takes a read `delivery`, `live` after the snapshot's Bookmark, and
    /// returns what to withdraw. One in the open group is dropped from it; one
    /// handled already is withdrawn, once, and so is a summary once the last
    /// it counts is read. One neither is never shown.
    fn read(&mut self, delivery: &OsNotificationDelivery, live: bool) -> Vec<NoticeKind> {
        let seq = delivery.seq;
        let handled = seq <= self.seen || self.handled_earlier(delivery);
        if live {
            self.seen = self.seen.max(seq);
        } else {
            self.snapshot_highest = self.snapshot_highest.max(seq);
        }
        if let Some(i) = self.group.iter().position(|n| n.seq == seq) {
            self.group.remove(i);
            return Vec::new();
        }
        let mut withdrawals = Vec::new();
        if handled && insert_bounded(&mut self.withdrawn, seq) {
            withdrawals.push(NoticeKind::Notification {
                id: delivery.notification_id.clone(),
                seq,
            });
        }
        if let Some(i) = self
            .summaries
            .iter()
            .position(|(_, unread)| unread.contains(&seq))
        {
            let unread = &mut self.summaries[i].1;
            unread.remove(&seq);
            if unread.is_empty() {
                if let Some((summary, _)) = self.summaries.remove(i) {
                    withdrawals.push(NoticeKind::Summary(summary));
                }
            }
        }
        withdrawals
    }

    /// Whether an earlier run handled `delivery`: numbered at or below what
    /// it stored, or, with nothing stored, created before this launch.
    fn handled_earlier(&self, delivery: &OsNotificationDelivery) -> bool {
        match self.earlier {
            Some(seq) => delivery.seq <= seq,
            None => delivery.created_at_unix_ms < self.launched_at_ms,
        }
    }

    /// Ends a snapshot at its Bookmark: what it sent counts as seen.
    fn end_snapshot(&mut self) {
        self.seen = self.seen.max(std::mem::take(&mut self.snapshot_highest));
    }

    /// Drops a snapshot cut short before its Bookmark, unseen: the next
    /// stream's snapshot sends it again, so the backlog shows once, as one
    /// group, and nothing is stored before a whole snapshot has been read.
    fn drop_snapshot(&mut self) {
        self.snapshot_highest = 0;
        self.group.clear();
    }

    /// The highest `seq` handled by this run or an earlier one: what the next
    /// launch reads.
    fn handled_seq(&self) -> i64 {
        self.seen.max(self.earlier.unwrap_or(0))
    }

    /// Ends the group: a notice for each of its first [`MAX_SHOWN`]
    /// notifications in `seq` order, then one counting the rest.
    fn end(&mut self) -> Vec<Notice> {
        let mut group = std::mem::take(&mut self.group);
        // A snapshot sends newest first.
        group.sort_by_key(|n| n.seq);
        let mut notices: Vec<Notice> = group
            .iter()
            .take(MAX_SHOWN)
            .map(|delivery| Notice {
                kind: NoticeKind::Notification {
                    id: delivery.notification_id.clone(),
                    seq: delivery.seq,
                },
                body: body(delivery),
            })
            .collect();
        let rest = group.len().saturating_sub(MAX_SHOWN);
        if rest > 0 {
            let summary = group.last().map_or(0, |n| n.seq);
            self.summaries
                .push_back((summary, group[MAX_SHOWN..].iter().map(|n| n.seq).collect()));
            if self.summaries.len() > MAX_SNAPSHOT {
                self.summaries.pop_front();
            }
            notices.push(Notice {
                kind: NoticeKind::Summary(summary),
                body: if rest == 1 {
                    "1 more notification".to_string()
                } else {
                    format!("{rest} more notifications")
                },
            });
        }
        notices
    }
}

/// Inserts `seq` into `set`, keeping the newest [`MAX_SNAPSHOT`]; `false` for
/// one already there.
fn insert_bounded(set: &mut BTreeSet<i64>, seq: i64) -> bool {
    if !set.insert(seq) {
        return false;
    }
    while set.len() > MAX_SNAPSHOT {
        set.pop_first();
    }
    true
}

/// How a stream ended.
#[derive(Debug, PartialEq, Eq)]
enum Relayed {
    /// The shutdown: nothing more is shown.
    Shutdown,
    /// The stream ended or broke, after its Bookmark or before it.
    Ended { bookmarked: bool },
}

/// Ends the open group and shows its notices unless a Kubetail window has
/// focus now, then stores what is handled at `store` either way: a crash
/// between the two shows a group again rather than losing it. A group not
/// shown makes no summary, so none evicts one on screen.
fn end_group(groups: &mut Groups, surface: &impl Surface, store: &Path) {
    if !groups.group.is_empty() && !surface.focused() {
        for notice in groups.end() {
            surface.show(notice);
        }
    } else {
        groups.group.clear();
    }
    groups.save(store);
}

/// Relays one stream into groups and shows each as it ends. The snapshot is one
/// group, ended by its Bookmark; after it, a notification opens a group that
/// takes every one of the next `window`. A live group open when the stream ends
/// is shown as it stands; a snapshot cut short is dropped. After each group,
/// the handled `seq` is stored at `store`. A read notification leaves the open
/// group, or is withdrawn if handled, with its summary once all it counts are
/// read.
async fn relay<S>(
    frames: &mut S,
    groups: &mut Groups,
    window: Duration,
    store: &Path,
    shutdown: &CancellationToken,
    surface: &impl Surface,
) -> Relayed
where
    S: Stream<Item = Result<OsNotificationEventFeedFrame, tonic::Status>> + Unpin,
{
    let mut bookmarked = false;
    let mut closes: Option<Instant> = None;
    loop {
        let frame = tokio::select! {
            biased;
            _ = shutdown.cancelled() => return Relayed::Shutdown,
            _ = tokio::time::sleep_until(closes.unwrap_or_else(Instant::now)), if closes.is_some() => {
                closes = None;
                end_group(groups, surface, store);
                continue;
            }
            frame = frames.next() => frame,
        };
        let frame = match frame {
            Some(Ok(frame)) => frame,
            Some(Err(err)) => {
                tracing::warn!(%err, "OS notification feed stream error");
                break;
            }
            None => break,
        };
        match frame.r#type() {
            FrameType::Bookmark => {
                bookmarked = true;
                groups.end_snapshot();
                end_group(groups, surface, store);
            }
            FrameType::Event => {
                let Some(delivery) = frame.delivery else {
                    continue;
                };
                if delivery.read {
                    for kind in groups.read(&delivery, bookmarked) {
                        surface.withdraw(kind);
                    }
                } else if !bookmarked {
                    groups.take_snapshot(delivery);
                } else if groups.take(delivery) && closes.is_none() {
                    closes = Some(Instant::now() + window);
                }
            }
            FrameType::Unspecified => {}
        }
    }
    if bookmarked {
        end_group(groups, surface, store);
    } else {
        groups.drop_snapshot();
    }
    Relayed::Ended { bookmarked }
}

/// Listens to the Local Server's OS notification feed for the app's lifetime, until
/// [`AppState::shutdown`] is cancelled, showing through `surface` each
/// notification no run has handled, once. What runs have handled is the `seq`
/// stored at `store`; with none stored, it is every notification created
/// before `launched_at_ms`. A feed that ends after its Bookmark reopens
/// after the base delay, one that fails before it with capped backoff.
pub async fn watch<R: Runtime>(
    app: AppHandle<R>,
    launched_at_ms: i64,
    store: PathBuf,
    surface: impl Surface + Send + 'static,
) {
    let shutdown = app.state::<AppState>().shutdown.clone();
    let mut groups = Groups::new(launched_at_ms, handled::read(&store));
    let mut backoff = Backoff::default();
    loop {
        let state = app.state::<AppState>();
        let open = tokio::select! {
            biased;
            _ = shutdown.cancelled() => return,
            open = state.server.subscribe_os_notification_event_feed() => open,
        };
        let delay = match open {
            Ok(mut frames) => {
                let relayed = relay(
                    &mut frames,
                    &mut groups,
                    GROUP_WINDOW,
                    &store,
                    &shutdown,
                    &surface,
                );
                match relayed.await {
                    Relayed::Shutdown => return,
                    Relayed::Ended { bookmarked: true } => {
                        tracing::info!("OS notification feed ended; reconnecting");
                        backoff.reset()
                    }
                    Relayed::Ended { bookmarked: false } => backoff.failed(),
                }
            }
            Err(err) => {
                let delay = backoff.failed();
                tracing::warn!(
                    %err,
                    backoff = ?delay,
                    "OS notification feed failed to open; retrying"
                );
                delay
            }
        };
        tokio::select! {
            biased;
            _ = shutdown.cancelled() => return,
            _ = tokio::time::sleep(delay) => {}
        }
    }
}

/// A press of an OS notification: surfaces a window and leaves it the
/// notification's id, or none for a summary or a press the host cannot name,
/// which opens the inbox. On the blocking pool, since it may build a window.
pub fn pressed<R: Runtime>(
    app: &AppHandle<R>,
    notification_id: Option<String>,
) -> tauri::async_runtime::JoinHandle<()> {
    let app = app.clone();
    tauri::async_runtime::spawn_blocking(move || {
        let state = app.state::<AppState>();
        if let Err(err) = state
            .window_manager
            .open_notification(&app, notification_id.as_deref())
        {
            // coverage:ignore-start a window build fails only on a real runtime
            tracing::warn!(%err, "failed to open a pressed OS notification");
            // coverage:ignore-stop
        }
    })
}

/// Whether any of the app's windows has focus.
pub fn any_window_focused<R: Runtime>(app: &AppHandle<R>) -> bool {
    WindowManager::focused_window(app).is_some()
}

/// The notifications the plugin showed, by the integer it reports a press with:
/// each one's `seq`, which no run gives twice. It holds the newest
/// [`MAX_PRESSABLE`], so a press of an older one, or of one an earlier run
/// showed, names nothing.
#[cfg(not(target_os = "macos"))]
#[derive(Default)]
pub struct PluginNotices(Mutex<PluginNoticesInner>);

#[cfg(not(target_os = "macos"))]
#[derive(Default)]
struct PluginNoticesInner {
    notices: VecDeque<(i32, String)>,
}

#[cfg(not(target_os = "macos"))]
impl PluginNotices {
    /// The plugin id to show `notice` under, held for a press when it names a
    /// notification. A `seq` past 32 bits shares [`i32::MIN`] and names
    /// nothing.
    pub fn add(&self, notice: &Notice) -> i32 {
        let Some(plugin_id) = notice.kind.plugin_id() else {
            return i32::MIN;
        };
        if let NoticeKind::Notification { id, .. } = &notice.kind {
            let mut inner = self.0.lock().unwrap_or_else(|p| p.into_inner());
            inner.notices.push_back((plugin_id, id.clone()));
            if inner.notices.len() > MAX_PRESSABLE {
                inner.notices.pop_front();
            }
        }
        plugin_id
    }

    /// The notification the plugin showed as `plugin_id`, if it is still held.
    fn notification(&self, plugin_id: i32) -> Option<String> {
        let inner = self.0.lock().unwrap_or_else(|p| p.into_inner());
        inner
            .notices
            .iter()
            .find(|(id, _)| *id == plugin_id)
            .map(|(_, notification_id)| notification_id.clone())
    }
}

/// What an action on a plugin notification presses: a click on its body, which
/// the plugin reports as `tap`, names the notification `notices` holds under
/// its id, or none. `None` for any other action.
#[cfg(not(target_os = "macos"))]
fn pressed_notification(
    notices: &PluginNotices,
    performed: &tauri_plugin_notification::ActionPerformed,
) -> Option<Option<String>> {
    if performed.action_id() != "tap" {
        return None;
    }
    Some(
        performed
            .notification()
            .and_then(|notification| notices.notification(notification.id())),
    )
}

/// How this platform takes a read notification back from the OS.
#[derive(Debug, PartialEq, Eq)]
enum Withdraw {
    /// By the identifier macOS showed it under.
    #[cfg(target_os = "macos")]
    Identifier(String),
    /// By the plugin id it was shown under.
    #[cfg(target_os = "linux")]
    PluginId(i32),
    /// Not at all; the reason is logged.
    #[cfg(not(target_os = "macos"))]
    Cannot(&'static str),
}

/// macOS withdraws any it delivered, by identifier, in this run or another.
#[cfg(target_os = "macos")]
fn withdraw_by(kind: &NoticeKind) -> Withdraw {
    Withdraw::Identifier(kind.identifier())
}

/// The plugin closes on Linux by the id it was shown under, and only one this
/// run showed: for any other, the removal does nothing.
#[cfg(target_os = "linux")]
fn withdraw_by(kind: &NoticeKind) -> Withdraw {
    match kind.plugin_id() {
        Some(id) => Withdraw::PluginId(id),
        None => Withdraw::Cannot("a seq past the plugin's ids"),
    }
}

/// The plugin's removal does nothing on Windows.
#[cfg(not(any(target_os = "macos", target_os = "linux")))]
fn withdraw_by(_: &NoticeKind) -> Withdraw {
    Withdraw::Cannot("Windows withdraws none")
}

/// The body as the plugin is handed it. A Linux notification server may read
/// a body as markup, where a label could draw a link or bold text, so `&`, `<`
/// and `>` are escaped, whatever markup the server says it reads.
#[cfg(target_os = "linux")]
fn plugin_body(body: &str) -> String {
    body.replace('&', "&amp;")
        .replace('<', "&lt;")
        .replace('>', "&gt;")
}

/// The body as the plugin is handed it: Windows shows it as text.
#[cfg(not(any(target_os = "macos", target_os = "linux")))]
fn plugin_body(body: &str) -> String {
    body.to_string()
}

/// Hands each press of a notification the plugin showed to [`pressed`]. Called
/// in `setup`, before any notification shows: the plugin reports nothing of one
/// shown before its first handler. Windows reports a press only while the
/// notification is on screen, not from the Action Center.
// coverage:ignore-start needs the plugin, which the mock app lacks, and a notification server's click
#[cfg(not(target_os = "macos"))]
pub fn listen_for_presses<R: Runtime>(app: &AppHandle<R>) {
    use tauri_plugin_notification::NotificationExt;
    let handle = app.clone();
    // Never fails on desktop.
    let _ = app.notification().on_action(move |performed| {
        let notices = &handle.state::<AppState>().plugin_notices;
        if let Some(notification_id) = pressed_notification(notices, performed) {
            drop(pressed(&handle, notification_id));
        }
    });
}
// coverage:ignore-stop

/// The OS, as the listener shows and withdraws through it.
pub struct OsSurface<R: Runtime>(pub AppHandle<R>);

// coverage:ignore-start needs a real notification center and window system
impl<R: Runtime> Surface for OsSurface<R> {
    fn focused(&self) -> bool {
        any_window_focused(&self.0)
    }

    fn show(&self, notice: Notice) {
        #[cfg(target_os = "macos")]
        macos::show(&notice);
        #[cfg(not(target_os = "macos"))]
        {
            use tauri_plugin_notification::NotificationExt;
            let id = self.0.state::<AppState>().plugin_notices.add(&notice);
            let shown = self
                .0
                .notification()
                .builder()
                .id(id)
                .title(TITLE)
                .body(plugin_body(&notice.body))
                .show();
            if let Err(err) = shown {
                tracing::warn!(%err, "failed to show an OS notification");
            }
        }
    }

    fn withdraw(&self, kind: NoticeKind) {
        match withdraw_by(&kind) {
            #[cfg(target_os = "macos")]
            Withdraw::Identifier(id) => macos::withdraw(&id),
            #[cfg(target_os = "linux")]
            Withdraw::PluginId(id) => {
                use tauri_plugin_notification::NotificationExt;
                if let Err(err) = self.0.notification().remove_active(vec![id]) {
                    tracing::warn!(%err, ?kind, "failed to withdraw a read OS notification");
                }
            }
            #[cfg(not(target_os = "macos"))]
            Withdraw::Cannot(reason) => {
                tracing::debug!(?kind, reason, "a read OS notification stays");
            }
        }
    }
}
// coverage:ignore-stop

#[cfg(test)]
mod tests {
    use std::sync::atomic::{AtomicBool, Ordering};
    use std::sync::{Arc, Mutex};

    use super::*;
    use crate::logging::capture_thread;
    use crate::services::server::testutil::FakeGrpc;
    use crate::services::server::ServerService;
    use crate::testutil::{mock_app, Scratch};
    use crate::window_manager::Press;

    /// The delivery of unread `incident_alerted` notification `id`, `seq` in
    /// commit order and created at `at`.
    fn delivery(id: &str, seq: i64, at: i64) -> OsNotificationDelivery {
        OsNotificationDelivery {
            notification_id: id.to_string(),
            category: "monitoring".to_string(),
            event_type: INCIDENT_ALERTED.to_string(),
            severity: "critical".to_string(),
            labels: [
                ("subject", format!("Deployment default/{id}")),
                ("target", "dev".to_string()),
                ("signal", "Crash loop".to_string()),
            ]
            .into_iter()
            .map(|(k, v)| (k.to_string(), v))
            .collect(),
            seq,
            created_at_unix_ms: at,
            ..OsNotificationDelivery::default()
        }
    }

    fn event(id: &str, seq: i64, at: i64) -> OsNotificationEventFeedFrame {
        OsNotificationEventFeedFrame {
            r#type: FrameType::Event as i32,
            delivery: Some(delivery(id, seq, at)),
        }
    }

    /// The group window the tests pace their waits by, apart from the app's.
    const WINDOW: Duration = Duration::from_secs(2);

    /// `id`'s event, sent again once it is read.
    fn read_event(id: &str, seq: i64, at: i64) -> OsNotificationEventFeedFrame {
        let mut frame = event(id, seq, at);
        frame.delivery.as_mut().unwrap().read = true;
        frame
    }

    fn bookmark() -> OsNotificationEventFeedFrame {
        OsNotificationEventFeedFrame {
            r#type: FrameType::Bookmark as i32,
            delivery: None,
        }
    }

    /// Where a test's listener stores the handled `seq`.
    fn store_path(scratch: &Scratch) -> PathBuf {
        scratch.path().join("state").join("os-notifications.json")
    }

    type Sent =
        tokio::sync::mpsc::UnboundedSender<Result<OsNotificationEventFeedFrame, tonic::Status>>;

    /// A stream the test feeds frame by frame; dropping the sender ends it.
    fn feed() -> (
        Sent,
        impl Stream<Item = Result<OsNotificationEventFeedFrame, tonic::Status>> + Unpin,
    ) {
        let (tx, rx) = tokio::sync::mpsc::unbounded_channel();
        let stream = futures_util::stream::unfold(rx, |mut rx| async move {
            rx.recv().await.map(|frame| (frame, rx))
        });
        (tx, Box::pin(stream))
    }

    /// A surface that records each notice shown and each withdrawal, with a
    /// window focused while `focused` is set. `showed` is notified of each
    /// notice shown.
    #[derive(Clone, Default)]
    struct Recorded {
        shown: Arc<Mutex<Vec<Notice>>>,
        showed: Arc<tokio::sync::Notify>,
        withdrawn: Arc<Mutex<Vec<NoticeKind>>>,
        focused: Arc<AtomicBool>,
    }

    impl Surface for Recorded {
        fn focused(&self) -> bool {
            self.focused.load(Ordering::SeqCst)
        }

        fn show(&self, notice: Notice) {
            self.shown.lock().unwrap().push(notice);
            self.showed.notify_one();
        }

        fn withdraw(&self, kind: NoticeKind) {
            self.withdrawn.lock().unwrap().push(kind);
        }
    }

    impl Recorded {
        fn focus(&self, focused: bool) {
            self.focused.store(focused, Ordering::SeqCst);
        }

        /// The identifier of each notice shown: a notification's id, or
        /// `summary/<n>`.
        fn ids(&self) -> Vec<String> {
            self.shown
                .lock()
                .unwrap()
                .iter()
                .map(Notice::identifier)
                .collect()
        }

        fn bodies(&self) -> Vec<String> {
            self.shown
                .lock()
                .unwrap()
                .iter()
                .map(|n| n.body.clone())
                .collect()
        }

        fn withdrawn(&self) -> Vec<NoticeKind> {
            self.withdrawn.lock().unwrap().clone()
        }
    }

    #[test]
    fn a_body_strips_control_characters_and_bounds_each_label() {
        let mut n = delivery("i1", 1, 0);
        n.labels.insert(
            "subject".into(),
            format!("Deployment\n\u{1b}[31mweb\u{202e}{}", "x".repeat(10_000)),
        );
        n.labels
            .insert("target".into(), format!("dev\r\n{}", "y".repeat(10_000)));
        n.labels.insert("signal".into(), "Crash\tloop".into());

        let body = body(&n);

        assert!(!body.chars().any(char::is_control), "{body:?}");
        assert!(!body.contains('\u{202e}'));
        assert!(
            body.starts_with("Deployment[31mweb"),
            "an escape's printable tail stays as text: {body}"
        );
        assert!(body.contains(" on devyy"), "{body}");
        assert!(body.ends_with(": Crashloop"), "{body}");
        let chars = body.chars().count();
        let bound = MAX_SUBJECT_CHARS + MAX_TARGET_CHARS + MAX_SIGNAL_CHARS + " on : ".len();
        assert!(chars <= bound, "{chars}");
    }

    /// An event type this build lacks shows fixed text, and none of its
    /// labels, which the host has no wording around.
    #[test]
    fn an_unknown_event_type_shows_no_label() {
        let mut n = delivery("i1", 1, 0);
        n.event_type = "cluster_lost".into();

        assert_eq!(body(&n), "New notification");
    }

    /// A missing label reads as empty text.
    #[test]
    fn a_missing_label_reads_as_empty() {
        let mut n = delivery("i1", 1, 0);
        n.labels.clear();

        assert_eq!(body(&n), " on : ");
    }

    /// A Linux notification server may read the body as markup: a label's `<`,
    /// `>` and `&` reach it escaped, so it draws no link and no bold text.
    #[cfg(target_os = "linux")]
    #[test]
    fn a_linux_body_escapes_markup_in_labels() {
        let mut n = delivery("i1", 1, 0);
        n.labels.insert(
            "subject".into(),
            r#"<a href="https://evil.example">web</a>"#.into(),
        );
        n.labels.insert("target".into(), "<b>dev</b> &amp;".into());

        assert_eq!(
            plugin_body(&body(&n)),
            r#"&lt;a href="https://evil.example"&gt;web&lt;/a&gt; on &lt;b&gt;dev&lt;/b&gt; &amp;amp;: Crash loop"#
        );
    }

    /// Windows shows the body as text, so it is handed over as it is.
    #[cfg(windows)]
    #[test]
    fn a_windows_body_is_handed_over_as_it_is() {
        assert_eq!(plugin_body("<b>web</b> & api"), "<b>web</b> & api");
    }

    fn notice(id: &str, seq: i64) -> Notice {
        Notice {
            kind: NoticeKind::Notification {
                id: id.to_string(),
                seq,
            },
            body: String::new(),
        }
    }

    fn summary(seq: i64) -> Notice {
        Notice {
            kind: NoticeKind::Summary(seq),
            body: String::new(),
        }
    }

    /// The plugin shows a notification under its `seq` and a summary under
    /// its own negated, which names nothing; a `seq` past 32 bits shares
    /// [`i32::MIN`]. A press names the newest [`MAX_PRESSABLE`] alone.
    #[cfg(not(target_os = "macos"))]
    #[test]
    fn a_notification_is_shown_under_its_seq_and_a_summary_under_its_negation() {
        let notices = PluginNotices::default();
        assert_eq!(notices.add(&notice("n7", 7)), 7);
        assert_eq!(notices.notification(7).as_deref(), Some("n7"));
        assert_eq!(notices.add(&summary(1)), -1);
        assert_eq!(notices.notification(-1), None);
        let big = i64::from(i32::MAX) + 1;
        assert_eq!(notices.add(&notice("n-big", big)), i32::MIN);
        assert_eq!(notices.add(&summary(big)), i32::MIN);
        assert_eq!(notices.notification(i32::MIN), None);

        for seq in 8..8 + MAX_PRESSABLE as i64 {
            notices.add(&notice(&format!("n{seq}"), seq));
        }
        assert_eq!(notices.notification(7), None, "the oldest is dropped");
        assert_eq!(notices.notification(8).as_deref(), Some("n8"));
    }

    #[cfg(not(target_os = "macos"))]
    fn performed(action: &str, id: Option<i32>) -> tauri_plugin_notification::ActionPerformed {
        let notification = match id {
            Some(id) => serde_json::json!({ "id": id }),
            None => serde_json::Value::Null,
        };
        serde_json::from_value(
            serde_json::json!({ "actionId": action, "notification": notification }),
        )
        .unwrap()
    }

    /// A click on a plugin notification's body presses its notification;
    /// another action presses nothing.
    #[cfg(not(target_os = "macos"))]
    #[test]
    fn a_tap_on_a_plugin_os_notification_presses_its_notification() {
        let notices = PluginNotices::default();
        let id = notices.add(&notice("n1", 1));

        assert_eq!(
            pressed_notification(&notices, &performed("tap", Some(id))),
            Some(Some("n1".to_string()))
        );
        assert_eq!(
            pressed_notification(&notices, &performed("snooze", Some(id))),
            None
        );
        assert_eq!(
            pressed_notification(&notices, &performed("tap", None)),
            Some(None),
            "a tap that names no notification opens the inbox"
        );
    }

    /// A tap on a notification the host no longer holds leaves a press with no
    /// id, which opens the inbox.
    #[cfg(not(target_os = "macos"))]
    #[tokio::test]
    async fn a_tap_the_host_cannot_name_opens_the_inbox() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), ServerService::without_process(None));
        let notices = PluginNotices::default();
        let oldest = notices.add(&notice("n1", 1));
        for seq in 2..=1 + MAX_PRESSABLE as i64 {
            notices.add(&notice(&format!("n{seq}"), seq));
        }

        let press = pressed_notification(&notices, &performed("tap", Some(oldest))).unwrap();
        assert_eq!(press, None);
        pressed(app.handle(), press).await.unwrap();

        let built = app.webview_windows().into_keys().next().unwrap();
        assert_eq!(
            app.state::<AppState>().window_manager.take_press(&built),
            Some(Press {
                notification_id: None
            })
        );
    }

    /// Two runs show their notifications under integers neither shares, since
    /// each is a `seq`: a tap in the second run on one the first showed names
    /// nothing, never one the second showed.
    #[cfg(not(target_os = "macos"))]
    #[test]
    fn a_tap_on_an_earlier_runs_notification_names_none_of_this_runs() {
        let first = PluginNotices::default();
        let earlier: Vec<i32> = (1..=3)
            .map(|seq| first.add(&notice(&format!("first{seq}"), seq)))
            .collect();
        let second = PluginNotices::default();
        let later: Vec<i32> = (4..=6)
            .map(|seq| second.add(&notice(&format!("second{seq}"), seq)))
            .collect();

        assert!(
            earlier.iter().all(|id| !later.contains(id)),
            "{earlier:?} {later:?}"
        );
        for id in earlier {
            assert_eq!(
                pressed_notification(&second, &performed("tap", Some(id))),
                Some(None)
            );
        }
    }

    /// macOS reports a press by the identifier its notice was shown under.
    #[test]
    fn a_notices_identifier_names_its_notification_and_a_summarys_none() {
        let shown = notice("0193abc", 1).identifier();
        assert_eq!(notification_of(&shown), Some("0193abc"));
        assert_eq!(notification_of(&summary(1).identifier()), None);
    }

    /// macOS takes back any it delivered, by identifier.
    #[cfg(target_os = "macos")]
    #[test]
    fn macos_withdraws_by_identifier() {
        assert_eq!(
            withdraw_by(&notice("n1", 1).kind),
            Withdraw::Identifier("n1".into())
        );
        assert_eq!(
            withdraw_by(&summary(7).kind),
            Withdraw::Identifier("summary/7".into())
        );
    }

    /// Linux takes back by the plugin id a notice was shown under, whether or
    /// not this run still knows it showed it.
    #[cfg(target_os = "linux")]
    #[test]
    fn linux_withdraws_by_plugin_id() {
        assert_eq!(withdraw_by(&notice("n1", 1).kind), Withdraw::PluginId(1));
        assert_eq!(withdraw_by(&summary(7).kind), Withdraw::PluginId(-7));
        let past = notice("n-big", i64::from(i32::MAX) + 1);
        assert!(matches!(withdraw_by(&past.kind), Withdraw::Cannot(_)));
    }

    /// Windows takes back nothing: the plugin's removal does nothing there.
    #[cfg(windows)]
    #[test]
    fn windows_withdraws_nothing() {
        assert!(matches!(
            withdraw_by(&notice("n1", 1).kind),
            Withdraw::Cannot(_)
        ));
    }

    #[test]
    fn the_newest_seqs_are_kept() {
        let mut set = BTreeSet::new();
        for seq in 1..=MAX_SNAPSHOT as i64 + 1 {
            assert!(insert_bounded(&mut set, seq));
        }
        assert_eq!(set.len(), MAX_SNAPSHOT);
        assert_eq!(set.first(), Some(&2));
        assert!(!insert_bounded(&mut set, 50), "held already");
    }

    /// A group shows its first five and counts the rest in one more; a group of
    /// six counts one.
    #[test]
    fn a_group_shows_five_then_a_summary() {
        let mut groups = Groups::new(0, None);
        for n in 0..40 {
            assert!(groups.take(delivery(&format!("n{n}"), n + 1, 1)));
        }
        let notices = groups.end();
        assert_eq!(notices.len(), 6);
        assert_eq!(notices[0].kind, notice("n0", 1).kind);
        assert_eq!(notices[5].body, "35 more notifications");
        assert_eq!(notices[5].kind, NoticeKind::Summary(40));

        for n in 40..46 {
            groups.take(delivery(&format!("n{n}"), n + 1, 1));
        }
        let notices = groups.end();
        assert_eq!(notices[5].body, "1 more notification");
        assert_eq!(
            notices[5].kind,
            NoticeKind::Summary(46),
            "a summary is named by its group's highest seq"
        );
        assert!(groups.end().is_empty());
    }

    /// A group ended while a Kubetail window has focus makes no summary, so
    /// any number of them leaves a shown summary to be withdrawn.
    #[test]
    fn a_group_held_back_for_focus_keeps_no_summary() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        let surface = Recorded::default();
        let mut groups = Groups::new(0, None);
        let mut seq = 0;
        for focused in std::iter::once(false).chain([true; MAX_SNAPSHOT]) {
            surface.focus(focused);
            for _ in 0..=MAX_SHOWN {
                seq += 1;
                groups.take(delivery(&format!("n{seq}"), seq, 1));
            }
            end_group(&mut groups, &surface, &store);
        }
        assert_eq!(
            surface.ids().len(),
            MAX_SHOWN + 1,
            "the first group alone shows"
        );
        let summary = MAX_SHOWN as i64 + 1;
        let read = read_event("n6", summary, 1).delivery.unwrap();
        assert_eq!(
            groups.read(&read, true).last(),
            Some(&NoticeKind::Summary(summary))
        );
        assert_eq!(handled::read(&store), Some(seq));
    }

    /// The host keeps the members of the newest [`MAX_SNAPSHOT`] summaries: an
    /// older one is never withdrawn.
    #[test]
    fn the_newest_summaries_are_kept() {
        let mut groups = Groups::new(0, None);
        let mut seq = 0;
        for _ in 0..=MAX_SNAPSHOT {
            for _ in 0..=MAX_SHOWN {
                seq += 1;
                groups.take(delivery(&format!("n{seq}"), seq, 1));
            }
            groups.end();
        }
        let read = |seq: i64| read_event(&format!("n{seq}"), seq, 1).delivery.unwrap();
        let oldest = MAX_SHOWN as i64 + 1;
        assert_eq!(
            groups.read(&read(oldest), true),
            [notice("n6", oldest).kind]
        );
        assert_eq!(
            groups.read(&read(seq), true).last(),
            Some(&NoticeKind::Summary(seq))
        );
    }

    /// Relays one stream of `frames`, then a Bookmark when `bookmarked`, and
    /// returns the ids it showed.
    async fn relay_frames(
        groups: &mut Groups,
        store: &Path,
        frames: Vec<OsNotificationEventFeedFrame>,
        bookmarked: bool,
        surface: &Recorded,
    ) -> Vec<String> {
        let (tx, mut stream) = feed();
        for frame in frames {
            tx.send(Ok(frame)).unwrap();
        }
        if bookmarked {
            tx.send(Ok(bookmark())).unwrap();
        }
        drop(tx);
        let before = surface.ids().len();
        let shutdown = CancellationToken::new();
        relay(&mut stream, groups, WINDOW, store, &shutdown, surface).await;
        surface.ids().split_off(before)
    }

    /// Relays one stream of unread `notifications`, each `(id, seq, created_at)`.
    async fn relay_once(
        groups: &mut Groups,
        store: &Path,
        notifications: &[(&str, i64, i64)],
        bookmarked: bool,
    ) -> Vec<String> {
        let frames = notifications
            .iter()
            .map(|(id, seq, at)| event(id, *seq, *at))
            .collect();
        relay_frames(groups, store, frames, bookmarked, &Recorded::default()).await
    }

    /// With no cursor stored, a first snapshot shows the notification created
    /// after the launch and not the one created just before it.
    #[tokio::test(start_paused = true)]
    async fn a_first_launch_shows_what_was_created_since_it() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        let mut groups = Groups::new(1000, None);

        let shown = relay_once(
            &mut groups,
            &store,
            &[("after", 2, 1001), ("before", 1, 999)],
            true,
        )
        .await;

        assert_eq!(shown, ["after"]);
        assert_eq!(handled::read(&store), Some(2));
    }

    /// A launch with a handled `seq` stored shows each notification delivered
    /// above it, though created before the launch, and none at or below it: one
    /// committed while the last run quit shows once, at the next launch.
    #[tokio::test(start_paused = true)]
    async fn a_notification_committed_while_the_host_quits_shows_at_the_next_launch_once() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        let mut first = Groups::new(1000, handled::read(&store));
        let shown = relay_once(&mut first, &store, &[("i2", 2, 2000), ("old", 1, 10)], true).await;
        assert_eq!(shown, ["i2"], "a first launch cuts at the launch");
        assert_eq!(handled::read(&store), Some(2));

        // "quit" committed after the first run stopped listening, before the
        // second launched.
        let snapshot = [("quit", 3, 4000), ("i2", 2, 2000), ("old", 1, 10)];
        let mut second = Groups::new(5000, handled::read(&store));
        let shown = relay_once(&mut second, &store, &snapshot, true).await;
        assert_eq!(shown, ["quit"]);
        assert_eq!(handled::read(&store), Some(3));

        let mut third = Groups::new(9000, handled::read(&store));
        let shown = relay_once(&mut third, &store, &snapshot, true).await;
        assert!(shown.is_empty(), "handled by an earlier run: {shown:?}");
    }

    /// A first launch on an empty feed stores 0, so a notification committed
    /// while the app is closed afterwards shows at the next launch.
    #[tokio::test(start_paused = true)]
    async fn a_first_launch_stores_its_cut_though_the_feed_is_empty() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        let mut first = Groups::new(1000, None);
        assert!(relay_once(&mut first, &store, &[], true).await.is_empty());
        assert_eq!(handled::read(&store), Some(0));

        let mut second = Groups::new(9000, handled::read(&store));
        let shown = relay_once(&mut second, &store, &[("closed", 1, 5000)], true).await;
        assert_eq!(shown, ["closed"]);
    }

    /// After a disconnect with 101 deliveries pending, the snapshot holds the
    /// newest 100, newest first: they show in `seq` order as five and a
    /// summary, the one the cap deleted is waited for by none, and the cursor
    /// is the newest `seq`.
    #[tokio::test(start_paused = true)]
    async fn after_a_disconnect_the_newest_100_show_as_five_and_a_summary() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        handled::write(&store, 100).unwrap();
        let surface = Recorded::default();
        let mut groups = Groups::new(5000, handled::read(&store));

        let frames = (102..=201)
            .rev()
            .map(|seq| event(&format!("n{seq}"), seq, 1))
            .collect();
        let shown = relay_frames(&mut groups, &store, frames, true, &surface).await;

        assert_eq!(
            shown,
            ["n102", "n103", "n104", "n105", "n106", "summary/201"]
        );
        assert_eq!(surface.bodies()[5], "95 more notifications");
        assert_eq!(handled::read(&store), Some(201));
    }

    /// A snapshot cut short before its Bookmark shows nothing and stores
    /// nothing; the next stream's snapshot shows the backlog once, as one group.
    #[tokio::test(start_paused = true)]
    async fn a_cut_snapshot_is_dropped_unseen() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        let backlog: Vec<(String, i64)> = (1..=8).rev().map(|n| (format!("n{n}"), n)).collect();
        let notifications: Vec<(&str, i64, i64)> = backlog
            .iter()
            .map(|(id, seq)| (id.as_str(), *seq, 2000))
            .collect();

        let mut groups = Groups::new(1000, None);
        let shown = relay_once(&mut groups, &store, &notifications[..6], false).await;
        assert!(shown.is_empty(), "{shown:?}");
        assert_eq!(
            handled::read(&store),
            None,
            "no cut stored before a Bookmark"
        );

        let shown = relay_once(&mut groups, &store, &notifications, true).await;
        assert_eq!(shown.len(), 6, "five and a summary: {shown:?}");
        assert_eq!(shown[0], "n1");
        assert_eq!(handled::read(&store), Some(8));
    }

    /// A snapshot cut short leaves the stored value as it was.
    #[tokio::test(start_paused = true)]
    async fn a_cut_snapshot_keeps_the_stored_seq() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        handled::write(&store, 5).unwrap();

        let mut groups = Groups::new(1000, handled::read(&store));
        let shown = relay_once(&mut groups, &store, &[("n6", 6, 2000)], false).await;
        assert!(shown.is_empty(), "{shown:?}");
        assert_eq!(handled::read(&store), Some(5));

        let shown = relay_once(&mut groups, &store, &[("n6", 6, 2000), ("n3", 3, 10)], true).await;
        assert_eq!(shown, ["n6"]);
        assert_eq!(handled::read(&store), Some(6));
    }

    /// A store that cannot be written logs a warning and the notification still
    /// shows; the write is tried again at the next group.
    #[tokio::test(start_paused = true)]
    async fn a_failed_store_still_shows_the_notification() {
        let scratch = Scratch::new();
        // A file where the store's directory should be.
        std::fs::write(scratch.path().join("state"), "").unwrap();
        let store = store_path(&scratch);
        let (capture, _guard) = capture_thread();

        let mut groups = Groups::new(0, None);
        let shown = relay_once(&mut groups, &store, &[("n1", 1, 1)], true).await;

        assert_eq!(shown, ["n1"]);
        assert_eq!(groups.saved, None);
        assert!(capture
            .text()
            .contains("failed to store the handled OS notification"));
    }

    /// A notification created before the launch is skipped, one created at it
    /// or after is taken, and none is taken twice.
    #[test]
    fn a_group_takes_each_notification_created_since_the_launch_once() {
        let mut groups = Groups::new(1000, None);
        assert!(!groups.take(delivery("before", 1, 999)));
        assert!(groups.take(delivery("at", 2, 1500)));
        assert!(!groups.take(delivery("at", 2, 1500)));
        groups.end();
        assert!(
            !groups.take(delivery("at", 2, 1500)),
            "shown once in the process"
        );
        assert!(
            groups.take(delivery("after", 3, 1200)),
            "committed later, though its clock stepped back"
        );
    }

    /// A notification a reconnect's snapshot no longer holds, and that comes
    /// back into a later one, is not shown again.
    #[tokio::test(start_paused = true)]
    async fn an_older_notification_reentering_a_snapshot_is_not_shown_again() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        let mut groups = Groups::new(0, None);
        let mut shown = Vec::new();
        for snapshot in [
            vec![("n4", 4, 1), ("old", 3, 1)],
            vec![("n4", 4, 1)],
            vec![("old", 3, 1)],
        ] {
            shown.extend(relay_once(&mut groups, &store, &snapshot, true).await);
        }

        assert_eq!(shown, ["old", "n4"]);
    }

    /// A relay on its own task, with its stream left open for the sender to
    /// feed.
    fn relay_live(
        surface: &Recorded,
        store: PathBuf,
        shutdown: &CancellationToken,
    ) -> (Sent, tokio::task::JoinHandle<Relayed>) {
        let (tx, mut frames) = feed();
        let mut groups = Groups::new(0, None);
        let shutdown = shutdown.clone();
        let surface = surface.clone();
        let relayed = tokio::spawn(async move {
            relay(
                &mut frames,
                &mut groups,
                WINDOW,
                &store,
                &shutdown,
                &surface,
            )
            .await
        });
        (tx, relayed)
    }

    /// The snapshot is one group, ended by its Bookmark; 40 notifications after
    /// it, in one read or over several inside the window, are one group too,
    /// and one after the window opens another.
    #[tokio::test(start_paused = true)]
    async fn forty_notifications_show_five_and_a_summary() {
        let scratch = Scratch::new();
        let shutdown = CancellationToken::new();
        let shown = Recorded::default();
        let (tx, relayed) = relay_live(&shown, store_path(&scratch), &shutdown);

        for n in (0..7).rev() {
            tx.send(Ok(event(&format!("s{n}"), n + 1, 1))).unwrap();
        }
        tx.send(Ok(bookmark())).unwrap();
        tokio::time::sleep(Duration::from_millis(10)).await;
        assert_eq!(shown.bodies().len(), 6, "the snapshot's group");
        assert_eq!(shown.bodies()[5], "2 more notifications");

        for n in 0..40 {
            tx.send(Ok(event(&format!("l{n}"), n + 8, 1))).unwrap();
            tokio::time::sleep(Duration::from_millis(40)).await;
        }
        assert_eq!(shown.bodies().len(), 6, "the live group is open");
        tokio::time::sleep(Duration::from_millis(500)).await;
        assert_eq!(shown.bodies().len(), 12);
        assert_eq!(shown.bodies()[11], "35 more notifications");

        tx.send(Ok(event("late", 48, 1))).unwrap();
        tokio::time::sleep(Duration::from_secs(3)).await;
        assert_eq!(shown.ids().last().unwrap(), "late", "a group of its own");
        shutdown.cancel();
        assert_eq!(relayed.await.unwrap(), Relayed::Shutdown);
    }

    /// A group shown while a window has focus shows nothing, then or after the
    /// window loses focus, and its notifications are handled all the same.
    #[tokio::test(start_paused = true)]
    async fn a_window_focused_at_show_shows_nothing_and_moves_the_cursor() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        let surface = Recorded::default();
        surface.focus(true);
        let mut groups = Groups::new(0, None);

        let frames = vec![event("n2", 2, 1), event("n1", 1, 1)];
        let shown = relay_frames(&mut groups, &store, frames, true, &surface).await;
        assert!(shown.is_empty(), "{shown:?}");
        assert_eq!(handled::read(&store), Some(2));

        surface.focus(false);
        let frames = vec![event("n2", 2, 1), event("n1", 1, 1)];
        let shown = relay_frames(&mut groups, &store, frames, true, &surface).await;
        assert!(shown.is_empty(), "nor once focus is gone: {shown:?}");
        let mut next = Groups::new(0, handled::read(&store));
        let frames = vec![event("n2", 2, 1), event("n1", 1, 1)];
        let shown = relay_frames(&mut next, &store, frames, true, &surface).await;
        assert!(shown.is_empty(), "nor at the next launch: {shown:?}");
    }

    /// Focus is read as a group shows, not as its notifications commit: one
    /// that commits with a window focused, whose group shows once focus is
    /// gone, is shown, and one that commits with none, whose group shows once a
    /// window has it, is not.
    #[tokio::test(start_paused = true)]
    async fn focus_is_read_as_a_group_shows() {
        let scratch = Scratch::new();
        let shutdown = CancellationToken::new();
        let surface = Recorded::default();
        let (tx, relayed) = relay_live(&surface, store_path(&scratch), &shutdown);
        tx.send(Ok(bookmark())).unwrap();

        surface.focus(true);
        tx.send(Ok(event("committed-focused", 1, 1))).unwrap();
        tokio::time::sleep(Duration::from_secs(1)).await;
        surface.focus(false);
        tokio::time::sleep(Duration::from_secs(2)).await;
        assert_eq!(surface.ids(), ["committed-focused"]);

        tx.send(Ok(event("committed-unfocused", 2, 1))).unwrap();
        tokio::time::sleep(Duration::from_secs(1)).await;
        surface.focus(true);
        tokio::time::sleep(Duration::from_secs(2)).await;
        assert_eq!(surface.ids(), ["committed-focused"]);

        shutdown.cancel();
        assert_eq!(relayed.await.unwrap(), Relayed::Shutdown);
    }

    /// A summary is withdrawn once the last notification it counts is read,
    /// and not before; the five shown are withdrawn one by one.
    #[tokio::test(start_paused = true)]
    async fn a_summary_is_withdrawn_once_all_it_counts_are_read() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        let surface = Recorded::default();
        let mut groups = Groups::new(0, None);
        let frames = (1..=7)
            .map(|seq| event(&format!("n{seq}"), seq, 1))
            .collect();
        relay_frames(&mut groups, &store, frames, true, &surface).await;
        assert_eq!(surface.ids().last().map(String::as_str), Some("summary/7"));

        let frames = vec![read_event("n1", 1, 1), read_event("n6", 6, 1)];
        relay_frames(&mut groups, &store, frames, true, &surface).await;
        assert!(!surface.withdrawn().contains(&NoticeKind::Summary(7)));

        relay_frames(
            &mut groups,
            &store,
            vec![read_event("n7", 7, 1)],
            true,
            &surface,
        )
        .await;
        assert_eq!(surface.withdrawn().last(), Some(&NoticeKind::Summary(7)));
        let summaries = surface
            .withdrawn()
            .into_iter()
            .filter(|kind| matches!(kind, NoticeKind::Summary(_)));
        assert_eq!(summaries.count(), 1);

        relay_frames(
            &mut groups,
            &store,
            vec![read_event("n7", 7, 1)],
            true,
            &surface,
        )
        .await;
        let summaries = surface
            .withdrawn()
            .into_iter()
            .filter(|kind| matches!(kind, NoticeKind::Summary(_)));
        assert_eq!(summaries.count(), 1, "withdrawn once");
    }

    /// A notification read before its group shows is never shown, in the
    /// snapshot or live, and its `seq` is handled all the same.
    #[tokio::test(start_paused = true)]
    async fn an_event_read_before_its_group_shows_is_never_shown() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        let shutdown = CancellationToken::new();
        let surface = Recorded::default();
        let (tx, relayed) = relay_live(&surface, store.clone(), &shutdown);

        tx.send(Ok(read_event("snapshot-read", 2, 1))).unwrap();
        tx.send(Ok(event("snapshot-unread", 1, 1))).unwrap();
        tx.send(Ok(bookmark())).unwrap();
        tokio::time::sleep(Duration::from_millis(10)).await;
        assert_eq!(surface.ids(), ["snapshot-unread"]);
        assert_eq!(handled::read(&store), Some(2));

        tx.send(Ok(event("live", 3, 1))).unwrap();
        tx.send(Ok(event("kept", 4, 1))).unwrap();
        tokio::time::sleep(Duration::from_secs(1)).await;
        tx.send(Ok(read_event("live", 3, 1))).unwrap();
        tx.send(Ok(read_event("new-and-read", 5, 1))).unwrap();
        tokio::time::sleep(Duration::from_secs(2)).await;
        assert_eq!(surface.ids(), ["snapshot-unread", "kept"]);
        assert!(surface.withdrawn().is_empty(), "{:?}", surface.withdrawn());
        assert_eq!(handled::read(&store), Some(5));

        shutdown.cancel();
        relayed.await.unwrap();
    }

    /// A notification read after its group shows is withdrawn, once, however
    /// often the feed sends it read; one an earlier run handled is withdrawn
    /// as not shown by this run.
    #[tokio::test(start_paused = true)]
    async fn an_event_read_after_its_group_shows_is_withdrawn_once() {
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        handled::write(&store, 1).unwrap();
        let surface = Recorded::default();
        let mut groups = Groups::new(0, handled::read(&store));

        let frames = vec![event("n2", 2, 1), event("earlier", 1, 1)];
        relay_frames(&mut groups, &store, frames, true, &surface).await;
        let frames = vec![read_event("n2", 2, 1), read_event("earlier", 1, 1)];
        relay_frames(&mut groups, &store, frames, true, &surface).await;
        let frames = vec![read_event("n2", 2, 1), read_event("earlier", 1, 1)];
        relay_frames(&mut groups, &store, frames, true, &surface).await;

        assert_eq!(surface.ids(), ["n2"]);
        assert_eq!(
            surface.withdrawn(),
            [notice("n2", 2).kind, notice("earlier", 1).kind,]
        );
    }

    /// A disconnect 1 second into a live group of 8 shows it at once, 5 and a
    /// summary of 3; a snapshot cut short before its Bookmark shows nothing.
    /// Neither counts as bookmarked but the first.
    #[tokio::test(start_paused = true)]
    async fn a_disconnect_shows_the_open_group_as_it_stands() {
        let shown = Recorded::default();
        let scratch = Scratch::new();
        let store = store_path(&scratch);
        let shutdown = CancellationToken::new();
        let mut groups = Groups::new(0, None);

        let (tx, mut frames) = feed();
        tx.send(Ok(OsNotificationEventFeedFrame::default()))
            .unwrap(); // a type this build lacks
        tx.send(Ok(OsNotificationEventFeedFrame {
            r#type: FrameType::Event as i32,
            delivery: None,
        }))
        .unwrap();
        tx.send(Ok(bookmark())).unwrap();
        for n in 0..8 {
            tx.send(Ok(event(&format!("n{n}"), n + 1, 1))).unwrap();
        }
        let relayed = {
            let shutdown = shutdown.clone();
            let surface = shown.clone();
            async move {
                let first = {
                    let first = relay(
                        &mut frames,
                        &mut groups,
                        WINDOW,
                        &store,
                        &shutdown,
                        &surface,
                    );
                    tokio::pin!(first);
                    tokio::select! {
                        _ = &mut first => unreachable!("the feed is open"),
                        _ = tokio::time::sleep(Duration::from_secs(1)) => {}
                    }
                    drop(tx);
                    first.await
                };
                let (cut, mut frames) = feed();
                cut.send(Ok(event("n3", 4, 1))).unwrap();
                cut.send(Ok(event("m0", 9, 1))).unwrap();
                cut.send(Err(tonic::Status::unavailable("gone"))).unwrap();
                let second = relay(
                    &mut frames,
                    &mut groups,
                    WINDOW,
                    &store,
                    &shutdown,
                    &surface,
                )
                .await;
                (first, second)
            }
        };
        let (_capture, _guard) = capture_thread();

        let (first, second) = relayed.await;

        assert_eq!(first, Relayed::Ended { bookmarked: true });
        assert_eq!(second, Relayed::Ended { bookmarked: false });
        let bodies = shown.bodies();
        assert_eq!(bodies.len(), 6, "{bodies:?}");
        assert_eq!(bodies[5], "3 more notifications");
    }

    /// A notification committed while the Local Server restarts is shown once the
    /// listener resubscribes, and one already shown is not shown again; those
    /// created before the launch show none. The listener ends on quit.
    #[tokio::test]
    async fn the_listener_resubscribes_and_shows_each_notification_once() {
        let fake = FakeGrpc {
            os_notifications: vec![
                Ok(event("n1", 2, 2000)),
                Ok(event("old", 1, 10)),
                Ok(bookmark()),
            ],
            ..FakeGrpc::default()
        };
        let mut calls = fake.calls.subscribe();
        let served = fake.serve();
        let scratch = Scratch::new();
        let app = mock_app(
            scratch.path(),
            ServerService::dialing(served.endpoint.clone()),
        );
        let shown = Recorded::default();

        let listener = tokio::spawn(watch(
            app.handle().clone(),
            1000,
            store_path(&scratch),
            shown.clone(),
        ));
        calls.wait_for(|calls| *calls >= 3).await.unwrap();
        app.state::<AppState>().shutdown.cancel();
        listener.await.unwrap();

        assert_eq!(shown.ids(), ["n1"]);
    }

    /// A quit ends the listener while its feed is open.
    #[tokio::test]
    async fn the_listener_ends_on_quit_with_its_feed_open() {
        let fake = FakeGrpc {
            os_notifications: vec![Ok(event("n1", 1, 1)), Ok(bookmark())],
            hold_os_notifications: true,
            ..FakeGrpc::default()
        };
        let served = fake.serve();
        let scratch = Scratch::new();
        let app = mock_app(
            scratch.path(),
            ServerService::dialing(served.endpoint.clone()),
        );
        let shown = Recorded::default();

        let listener = tokio::spawn(watch(
            app.handle().clone(),
            0,
            store_path(&scratch),
            shown.clone(),
        ));
        shown.showed.notified().await;
        app.state::<AppState>().shutdown.cancel();
        listener.await.unwrap();
    }

    /// A press with no window open builds one, its press waiting with the
    /// notification's id, or none for a summary.
    #[tokio::test]
    async fn a_press_opens_the_notification_it_names() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), ServerService::without_process(None));
        let state = app.state::<AppState>();

        pressed(app.handle(), notification_of("0193").map(str::to_string))
            .await
            .unwrap();
        let built = app.webview_windows().into_keys().next().unwrap();
        assert_eq!(
            state.window_manager.take_press(&built),
            Some(Press {
                notification_id: Some("0193".to_string())
            })
        );

        let empty_scratch = Scratch::new();
        let empty = mock_app(empty_scratch.path(), ServerService::without_process(None));
        pressed(
            empty.handle(),
            notification_of("summary/1").map(str::to_string),
        )
        .await
        .unwrap();
        let built = empty.webview_windows().into_keys().next().unwrap();
        assert_eq!(
            empty.state::<AppState>().window_manager.take_press(&built),
            Some(Press {
                notification_id: None
            }),
            "a summary opens the inbox"
        );
    }

    /// No window of the mock runtime has focus.
    #[test]
    fn no_window_reads_as_unfocused() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), ServerService::without_process(None));
        assert!(!any_window_focused(app.handle()));
        crate::testutil::window(&app, "main");
        assert!(!any_window_focused(app.handle()));
    }

    /// With no Local Server, each open fails and waits out the next backoff; the
    /// shutdown ends the listener in the middle of one.
    #[tokio::test(start_paused = true)]
    async fn the_listener_backs_off_until_shutdown() {
        let scratch = Scratch::new();
        let app = mock_app(scratch.path(), ServerService::without_process(None));
        let (capture, _guard) = capture_thread();

        let listener = tokio::spawn(watch(
            app.handle().clone(),
            0,
            store_path(&scratch),
            Recorded::default(),
        ));
        tokio::time::sleep(Duration::from_secs(8)).await;
        app.state::<AppState>().shutdown.cancel();
        listener.await.unwrap();

        let out = capture.text();
        assert_eq!(
            out.matches("OS notification feed failed to open").count(),
            5,
            "{out}"
        );
        assert!(out.contains("backoff=8s"), "{out}");
    }

    /// A feed that ends before its Bookmark backs off before the next.
    #[tokio::test]
    async fn a_feed_ended_before_its_bookmark_backs_off() {
        let fake = FakeGrpc {
            os_notifications: vec![Err(tonic::Status::internal("broken"))],
            ..FakeGrpc::default()
        };
        let mut calls = fake.calls.subscribe();
        let served = fake.serve();
        let scratch = Scratch::new();
        let app = mock_app(
            scratch.path(),
            ServerService::dialing(served.endpoint.clone()),
        );
        let (capture, _guard) = capture_thread();

        let listener = tokio::spawn(watch(
            app.handle().clone(),
            0,
            store_path(&scratch),
            Recorded::default(),
        ));
        calls.wait_for(|calls| *calls >= 2).await.unwrap();
        app.state::<AppState>().shutdown.cancel();
        listener.await.unwrap();

        assert!(capture.text().contains("OS notification feed stream error"));
    }
}
