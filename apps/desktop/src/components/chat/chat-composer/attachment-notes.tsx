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

// What the user should know about the draft's attachments before Send: that an
// attached folder is a path and no grant, a pick the host could not attach in
// full, and more attachments than a send carries.
import { MAX_ATTACHMENTS, type Attachment } from '@/lib/chat-outbox';

type AttachmentNotesProps = {
  attachments: readonly Attachment[];
  /** How many items the last pick held that the host could not attach. */
  dropped: number;
  /** The draft's commands run in the sandbox, where a folder grant lets them read a folder. */
  grantable: boolean;
};

export function AttachmentNotes({ attachments, dropped, grantable }: AttachmentNotesProps) {
  const over = attachments.length - MAX_ATTACHMENTS;
  const folders = attachments.some((a) => a.kind === 'Folder');
  if (!folders && dropped === 0 && over <= 0) return null;
  return (
    <div className="flex flex-col gap-1 text-xs text-muted-foreground">
      {folders && (
        <p>
          An attached folder is sent as its path alone, and gives this chat no access to it.
          {grantable && ' To let its commands read the folder, grant it in Settings.'}
        </p>
      )}
      {dropped > 0 && (
        <p>
          {dropped === 1
            ? "1 picked item wasn't attached: Kubetail couldn't read it."
            : `${dropped} picked items weren't attached: Kubetail couldn't read them.`}
        </p>
      )}
      {over > 0 && (
        <p className="text-destructive">
          {`A message carries at most ${MAX_ATTACHMENTS} attachments. Remove ${over} to send it.`}
        </p>
      )}
    </div>
  );
}
