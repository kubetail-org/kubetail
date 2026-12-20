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

//! What the chat's attach control picks. The picker itself is the real app's
//! (`app::pick_attachments`); this is what it answers the page.

use std::path::PathBuf;

use tokio::sync::oneshot;

use crate::error::{AppError, Result};

/// What the attach control asks the OS picker for: files and folders together
/// (macOS, whose picker selects both), any number of files, or one folder.
#[derive(Clone, Copy, Debug, PartialEq, Eq, serde::Deserialize)]
#[serde(rename_all = "camelCase")]
pub enum AttachmentPick {
    FilesAndFolders,
    Files,
    Folder,
}

/// What a picked path names, read off the path itself: a link is a file, so
/// the page never offers to grant the folder a link leads to.
#[derive(Clone, Copy, Debug, PartialEq, Eq, serde::Serialize)]
pub enum AttachmentKind {
    File,
    Folder,
}

/// One path the user picked, with its kind.
#[derive(Debug, PartialEq, Eq, serde::Serialize)]
pub struct PickedPath {
    pub path: String,
    pub kind: AttachmentKind,
}

/// What a pick answers the page: the paths the user picked, as the page sends
/// them to Local-Server, and how many it picked that no path names, so the page
/// says so rather than draw a partial pick as whole.
#[derive(Debug, Default, PartialEq, Eq, serde::Serialize)]
pub struct Picked {
    pub attachments: Vec<PickedPath>,
    pub dropped: usize,
}

/// The user's pick as `Picked`. A path that is not UTF-8 cannot be named in a
/// GraphQL string, and one whose kind cannot be read names nothing to attach,
/// so each is counted in `dropped`. The kind comes from `symlink_metadata`,
/// which follows no link.
#[cfg_attr(windows, allow(dead_code))] // Windows opens no picker
pub fn picked(paths: Vec<PathBuf>) -> Picked {
    let mut out = Picked::default();
    for p in paths {
        let kind = match std::fs::symlink_metadata(&p) {
            Ok(m) if m.is_dir() => AttachmentKind::Folder,
            Ok(_) => AttachmentKind::File,
            Err(_) => {
                out.dropped += 1;
                continue;
            }
        };
        match p.into_os_string().into_string() {
            Ok(path) => out.attachments.push(PickedPath { path, kind }),
            Err(_) => out.dropped += 1,
        }
    }
    out
}

/// What the picker answers: the paths the user chose, or none on a cancel.
pub type Chosen = Option<Vec<PathBuf>>;

/// The picker's answer off its channel, as `Picked`. Only a cancel answers an
/// empty pick: a picker that fails, or hangs up without answering, is an
/// error, so the page reports it rather than read it as a cancel.
#[cfg_attr(windows, allow(dead_code))] // Windows opens no picker
pub async fn answer(rx: oneshot::Receiver<Result<Chosen>>) -> Result<Picked> {
    let paths = rx
        .await
        .map_err(|_| AppError::PickerLost)??
        .unwrap_or_default();
    // Off the async workers: a path on a stalled mount blocks its stat.
    Ok(tauri::async_runtime::spawn_blocking(move || picked(paths)).await?)
}

/// The GTK chooser a pick opens, and whether it selects more than one. GTK's
/// chooser selects files or a folder, never both, so `FilesAndFolders`, which
/// the page asks for on macOS alone, is refused.
#[cfg(target_os = "linux")]
pub fn gtk_chooser(pick: AttachmentPick) -> Result<(gtk::FileChooserAction, bool)> {
    match pick {
        AttachmentPick::Files => Ok((gtk::FileChooserAction::Open, true)),
        AttachmentPick::Folder => Ok((gtk::FileChooserAction::SelectFolder, false)),
        AttachmentPick::FilesAndFolders => Err(AppError::Refused(
            "this picker selects files or a folder, not both",
        )),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_page_names_what_to_pick_and_nothing_else() {
        for (wire, pick) in [
            (r#""filesAndFolders""#, AttachmentPick::FilesAndFolders),
            (r#""files""#, AttachmentPick::Files),
            (r#""folder""#, AttachmentPick::Folder),
        ] {
            assert_eq!(serde_json::from_str::<AttachmentPick>(wire).unwrap(), pick);
        }
        assert!(serde_json::from_str::<AttachmentPick>(r#""/etc/passwd""#).is_err());
    }

    #[test]
    fn a_pick_answers_each_path_with_its_kind() {
        let dir = crate::testutil::Scratch::new();
        let file = dir.path().join("values.yaml");
        std::fs::write(&file, "replicas: 2").unwrap();
        let folder = dir.path().join("code");
        std::fs::create_dir(&folder).unwrap();
        let gone = dir.path().join("gone");

        assert_eq!(
            picked(vec![file.clone(), folder.clone(), gone]),
            Picked {
                attachments: vec![
                    PickedPath {
                        path: file.to_str().unwrap().into(),
                        kind: AttachmentKind::File
                    },
                    PickedPath {
                        path: folder.to_str().unwrap().into(),
                        kind: AttachmentKind::Folder
                    },
                ],
                dropped: 1
            },
            "a path that is gone names nothing to attach"
        );
        assert_eq!(picked(Vec::new()), Picked::default(), "a cancel picks none");
    }

    #[cfg(unix)]
    #[test]
    fn a_link_to_a_folder_is_a_file_never_its_folder() {
        let dir = crate::testutil::Scratch::new();
        let folder = dir.path().join("code");
        std::fs::create_dir(&folder).unwrap();
        let link = dir.path().join("link");
        std::os::unix::fs::symlink(&folder, &link).unwrap();

        assert_eq!(
            picked(vec![link.clone()]).attachments,
            vec![PickedPath {
                path: link.to_str().unwrap().into(),
                kind: AttachmentKind::File
            }]
        );
    }

    #[test]
    fn a_pick_reads_to_the_page_as_paths_kinds_and_a_count() {
        let picked = Picked {
            attachments: vec![PickedPath {
                path: "/a".into(),
                kind: AttachmentKind::Folder,
            }],
            dropped: 2,
        };
        assert_eq!(
            serde_json::to_value(picked).unwrap(),
            serde_json::json!({"attachments": [{"path": "/a", "kind": "Folder"}], "dropped": 2})
        );
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn a_path_that_is_not_utf8_is_counted_not_attached() {
        use std::os::unix::ffi::OsStringExt;
        let dir = crate::testutil::Scratch::new();
        let mut raw = dir.path().as_os_str().to_owned().into_vec();
        raw.extend_from_slice(b"/caf\xe9");
        let latin1 = PathBuf::from(std::ffi::OsString::from_vec(raw));
        std::fs::write(&latin1, "").unwrap();

        assert_eq!(
            picked(vec![latin1]),
            Picked {
                attachments: Vec::new(),
                dropped: 1
            }
        );
    }

    #[tokio::test]
    async fn a_cancel_answers_an_empty_pick() {
        let (tx, rx) = oneshot::channel();
        tx.send(Ok(None)).unwrap();
        assert_eq!(answer(rx).await.unwrap(), Picked::default());
    }

    #[tokio::test]
    async fn an_answer_is_each_chosen_path_with_its_kind() {
        let dir = crate::testutil::Scratch::new();
        let (tx, rx) = oneshot::channel();
        tx.send(Ok(Some(vec![dir.path().to_path_buf()]))).unwrap();
        assert_eq!(
            answer(rx).await.unwrap(),
            Picked {
                attachments: vec![PickedPath {
                    path: dir.path().to_str().unwrap().into(),
                    kind: AttachmentKind::Folder
                }],
                dropped: 0
            }
        );
    }

    #[tokio::test]
    async fn a_picker_that_hangs_up_is_an_error_never_a_cancel() {
        let (tx, rx) = oneshot::channel::<Result<Chosen>>();
        drop(tx);
        assert!(matches!(answer(rx).await, Err(AppError::PickerLost)));
    }

    #[tokio::test]
    async fn a_picker_that_fails_is_an_error_never_a_cancel() {
        let (tx, rx) = oneshot::channel();
        tx.send(Err(AppError::Refused("no window"))).unwrap();
        assert!(matches!(
            answer(rx).await,
            Err(AppError::Refused("no window"))
        ));
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn gtk_picks_many_files_or_one_folder_and_refuses_both() {
        assert!(matches!(
            gtk_chooser(AttachmentPick::Files),
            Ok((gtk::FileChooserAction::Open, true))
        ));
        assert!(matches!(
            gtk_chooser(AttachmentPick::Folder),
            Ok((gtk::FileChooserAction::SelectFolder, false))
        ));
        assert!(matches!(
            gtk_chooser(AttachmentPick::FilesAndFolders),
            Err(AppError::Refused(_))
        ));
    }
}
