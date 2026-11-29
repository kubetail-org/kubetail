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

//! The dot the tray icon shows while an incident is open. Windows and Linux
//! draw it into a colour icon (`icon.rs`); macOS as a layer over its template
//! icon (`macos.rs`).

use crate::services::sidecar::OpenIncidentsState;

/// The severity `OpenIncidentsState.highest_severity` names for a critical
/// incident.
const CRITICAL: &str = "critical";

/// The dot on the tray icon: red for a critical open incident, amber for any
/// other.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Dot {
    Warning,
    Critical,
}

/// The dot for `open`: none while no incident is open.
pub fn dot_for(open: &OpenIncidentsState) -> Option<Dot> {
    if open.count <= 0 {
        None
    } else if open.highest_severity == CRITICAL {
        Some(Dot::Critical)
    } else {
        Some(Dot::Warning)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn open(count: i32, highest_severity: &str) -> OpenIncidentsState {
        OpenIncidentsState {
            count,
            highest_severity: highest_severity.into(),
        }
    }

    #[test]
    fn the_dot_is_red_for_a_critical_incident_and_amber_for_any_other() {
        assert_eq!(dot_for(&open(0, "")), None);
        assert_eq!(dot_for(&open(1, "critical")), Some(Dot::Critical));
        assert_eq!(dot_for(&open(2, "warning")), Some(Dot::Warning));
        assert_eq!(dot_for(&open(1, "info")), Some(Dot::Warning));
        assert_eq!(dot_for(&open(1, "")), Some(Dot::Warning));
    }
}
