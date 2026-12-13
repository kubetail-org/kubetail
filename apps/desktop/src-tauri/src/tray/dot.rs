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

//! The dot the tray icon shows while a notification is unread, and the line
//! that counts them. Windows and Linux draw the dot into a colour icon
//! (`icon.rs`); macOS as a layer over its template icon (`macos.rs`).

use crate::services::sidecar::UnreadNotificationsState;

/// The dot on the tray icon, in the colour of the loudest unread severity:
/// red, amber or blue.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Dot {
    Info,
    Warning,
    Critical,
}

/// The dot for `unread`: the highest severity counted above zero, or none.
pub fn dot_for(unread: &UnreadNotificationsState) -> Option<Dot> {
    if unread.critical > 0 {
        Some(Dot::Critical)
    } else if unread.warning > 0 {
        Some(Dot::Warning)
    } else if unread.info > 0 {
        Some(Dot::Info)
    } else {
        None
    }
}

/// The line that counts `unread`, as the webview's `summaryLine` words it:
/// `4 unread · 1 critical · 3 info`, or `No unread notifications`.
pub fn summary_line(unread: &UnreadNotificationsState) -> String {
    if unread.total <= 0 {
        return "No unread notifications".to_string();
    }
    let mut parts = vec![format!("{} unread", unread.total)];
    for (count, severity) in [
        (unread.critical, "critical"),
        (unread.warning, "warning"),
        (unread.info, "info"),
    ] {
        if count > 0 {
            parts.push(format!("{count} {severity}"));
        }
    }
    parts.join(" · ")
}

#[cfg(test)]
mod tests {
    use super::*;

    fn unread(critical: i32, warning: i32, info: i32) -> UnreadNotificationsState {
        UnreadNotificationsState {
            total: critical + warning + info,
            critical,
            warning,
            info,
        }
    }

    #[test]
    fn the_dot_takes_the_highest_severity_counted() {
        assert_eq!(dot_for(&unread(0, 0, 0)), None);
        assert_eq!(dot_for(&unread(1, 0, 3)), Some(Dot::Critical));
        assert_eq!(dot_for(&unread(0, 2, 1)), Some(Dot::Warning));
        assert_eq!(dot_for(&unread(0, 0, 1)), Some(Dot::Info));
    }

    #[test]
    fn the_line_counts_the_unread_by_severity_as_the_webview_does() {
        assert_eq!(
            summary_line(&unread(1, 0, 3)),
            "4 unread · 1 critical · 3 info"
        );
        assert_eq!(summary_line(&unread(0, 2, 0)), "2 unread · 2 warning");
        assert_eq!(summary_line(&unread(0, 0, 0)), "No unread notifications");
    }
}
