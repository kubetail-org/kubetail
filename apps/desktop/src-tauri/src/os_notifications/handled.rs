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

//! `<state>/desktop/os-notifications.json`: the highest delivery `seq` the host has
//! handled, so a launch shows the notifications committed while the app was
//! closed or quitting. A notification is handled once its group is shown, or
//! held back for a focused window: one the OS drops is still in the inbox.
//! Disposable: a missing, corrupt, negative or unknown-version file reads as
//! nothing stored, and the next write replaces it.

use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};

use crate::paths::Folders;

/// Stamped into the file on every write; a file with another stamp is ignored.
const SCHEMA_VERSION: u32 = 1;

const FILE_NAME: &str = "os-notifications.json";

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct CursorFile {
    schema_version: u32,
    handled_seq: i64,
}

/// Where the handled `seq` is kept: in the state directory, beside the
/// window state, since it counts this machine's `app.db`.
pub fn path(folders: &Folders) -> PathBuf {
    folders.state.join(FILE_NAME)
}

/// The handled `seq` stored at `path`, if a file this build reads is there.
pub fn read(path: &Path) -> Option<i64> {
    let contents = std::fs::read_to_string(path).ok()?;
    let file: CursorFile = serde_json::from_str(&contents).ok()?;
    (file.schema_version == SCHEMA_VERSION && file.handled_seq >= 0).then_some(file.handled_seq)
}

/// Stores `seq`, replacing the file atomically (temp + rename) and making its
/// parent directory.
pub fn write(path: &Path, seq: i64) -> std::io::Result<()> {
    let parent = path
        .parent()
        .ok_or_else(|| std::io::Error::other("os notifications path has no parent directory"))?;
    std::fs::create_dir_all(parent)?;

    let file = CursorFile {
        schema_version: SCHEMA_VERSION,
        handled_seq: seq,
    };
    let contents = serde_json::to_string_pretty(&file).map_err(std::io::Error::other)?;

    let tmp = path.with_extension(format!("tmp-{}", std::process::id()));
    std::fs::write(&tmp, contents)?;
    std::fs::rename(&tmp, path)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testutil::{folders, Scratch};

    #[test]
    fn the_handled_seq_is_kept_in_the_state_directory() {
        let scratch = Scratch::new();
        let folders = folders(scratch.path());

        assert_eq!(path(&folders), folders.state.join("os-notifications.json"));
    }

    #[test]
    fn a_stored_seq_round_trips() {
        let scratch = Scratch::new();
        // The parent does not exist yet: the first write makes it.
        let path = scratch.path().join("state").join("os-notifications.json");

        write(&path, 42).unwrap();
        assert_eq!(read(&path), Some(42));
        write(&path, 43).unwrap();
        assert_eq!(read(&path), Some(43));
    }

    /// The format on disk. A change here is a change to a persisted format:
    /// bump `SCHEMA_VERSION` and update `docs/persisted-data.md`.
    #[test]
    fn the_file_is_stamped_with_its_schema_version() {
        let scratch = Scratch::new();
        let path = scratch.path().join("os-notifications.json");
        write(&path, 7).unwrap();

        let json: serde_json::Value =
            serde_json::from_str(&std::fs::read_to_string(&path).unwrap()).unwrap();
        assert_eq!(
            json,
            serde_json::json!({ "schemaVersion": 1, "handledSeq": 7 })
        );
    }

    #[test]
    fn a_missing_corrupt_negative_or_unknown_file_reads_as_nothing_stored() {
        let scratch = Scratch::new();
        let path = scratch.path().join("os-notifications.json");
        assert_eq!(read(&path), None, "missing");

        std::fs::write(&path, "{not json").unwrap();
        assert_eq!(read(&path), None, "corrupt");

        std::fs::write(&path, r#"{"schemaVersion": 2, "handledSeq": 7}"#).unwrap();
        assert_eq!(read(&path), None, "a newer build's");

        std::fs::write(&path, r#"{"schemaVersion": 1, "handledSeq": -1}"#).unwrap();
        assert_eq!(read(&path), None, "negative");
    }

    #[test]
    fn a_path_with_no_parent_fails_to_write() {
        assert!(write(Path::new(""), 1).is_err());
    }
}
