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

// The chat's attach control asks the host for the OS picker; what the user picks
// there is all that is ever attached. The page names a kind of picker, never a
// path, and the host names each picked path's kind.
import { invoke } from '@tauri-apps/api/core';

import type { Attachment } from '@/lib/chat-outbox';
import { reportHostActionError } from '@/lib/error-bus';

/**
 * What the attach control asks the picker for: files and folders together, which
 * only macOS's picker offers, any number of files, or one folder.
 */
export type AttachmentPick = 'filesAndFolders' | 'files' | 'folder';

/** What a pick attaches, and how many it picked that the host could not name. */
type Picked = { attachments: Attachment[]; dropped: number };

/**
 * Opens the OS picker and answers what the user picked, each as the kind the host
 * read off its path: none when they cancel, or when the host fails, which is reported.
 */
export async function pickAttachments(pick: AttachmentPick): Promise<Picked> {
  try {
    return await invoke<Picked>('pick_attachments', { pick });
  } catch (e) {
    reportHostActionError(e);
    return { attachments: [], dropped: 0 };
  }
}
