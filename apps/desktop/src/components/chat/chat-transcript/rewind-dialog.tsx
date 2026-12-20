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

// Asks before Reload or Edit asks the chat again from a question: the server
// deletes the question and everything after it, in every window, and stops the
// background tasks of the deleted turns; what they ran stays done. Open while
// `rewind` is set; the chat's outbox entry holds it, the edit included. A Reload
// attaches its question's files and folders again, by path, so it lists them. An
// Edit sends none.
import { Button } from '@kubetail/ui/elements/button';
import { useState } from 'react';

import { RefusalLine } from '@/components/chat/refusal-line';
import { Dialog, DialogDescription } from '@/components/primitives/dialog';
import { Textarea } from '@/components/primitives/text-entry';
import { VisibleText } from '@/components/primitives/visible-text';
import type { Attachment, Rewind } from '@/lib/chat-outbox';

type RewindDialogProps = {
  rewind: Rewind | null;
  /**
   * Why the chat cannot be asked again now, or null when it can. Another window
   * can start a turn while the dialog is open, so it stays open, edit and all.
   */
  unavailable: string | null;
  /** The files and folders the question attached: a Reload attaches them again. */
  attachments: readonly Attachment[];
  /** Called with an Edit's text as the user types it. */
  onEdit: (text: string) => void;
  onConfirm: () => void;
  onClose: () => void;
};

export function RewindDialog({ rewind, unavailable, attachments, onEdit, onConfirm, onClose }: RewindDialogProps) {
  // The rewind last asked about: the dialog fades out after `rewind` clears, still drawing it.
  const [shown, setShown] = useState(rewind);
  if (rewind && rewind !== shown) setShown(rewind);
  const edit = shown?.edit ?? false;
  const text = shown?.text ?? '';
  const refused = shown?.refused ?? null;

  return (
    <Dialog open={!!rewind} onOpenChange={(open) => !open && onClose()} title={edit ? 'Edit message' : 'Ask again?'}>
      <div className="mb-4 flex flex-col gap-2">
        {edit && (
          <Textarea
            prose
            aria-label="Message"
            value={text}
            onChange={(e) => onEdit(e.target.value)}
            className="min-h-20 text-sm md:text-sm"
            autoFocus
          />
        )}
        {/* The question as it will be asked, which the entry holds after its row goes, so a refusal's advice to copy it can be followed. */}
        {!edit && (
          <blockquote className="max-h-40 overflow-y-auto rounded-lg bg-muted px-3 py-2 text-sm whitespace-pre-wrap">
            {text}
          </blockquote>
        )}
        {!edit && attachments.length > 0 && (
          <div className="flex flex-col gap-1 text-sm">
            <p>Asked again with:</p>
            <ul aria-label="Attached again" className="flex flex-col gap-1">
              {attachments.map(({ kind, path }) => (
                <li key={path}>
                  <span className="text-muted-foreground">{kind === 'Folder' ? 'Folder ' : 'File '}</span>
                  <span className="font-mono break-all whitespace-pre-wrap">
                    <VisibleText text={path} trailing="end" />
                  </span>
                </li>
              ))}
            </ul>
          </div>
        )}
        {edit && attachments.length > 0 && (
          <p className="text-sm text-muted-foreground">Your edit is sent without this message&apos;s attachments.</p>
        )}
        <DialogDescription>
          {edit ? 'Your edit replaces this message.' : 'This message is asked again in its place.'} Every message after
          it is deleted from every window, and the background tasks those turns started are stopped. What their commands
          ran, the files they wrote and the changes they made to the cluster stay done.
        </DialogDescription>
        {/* Drawn whatever holds Send now: it says the last send did not change the chat. */}
        {refused && (
          <p className="text-sm text-destructive">
            {refused.refusal ? (
              <RefusalLine refusal={refused.refusal} openChat sentBy="rewind" />
            ) : (
              'It was not sent: the chat changed meanwhile. Check it and send again.'
            )}
          </p>
        )}
        {unavailable && <p className="text-sm text-muted-foreground">{unavailable}</p>}
      </div>
      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="button" disabled={text.trim() === '' || unavailable !== null} onClick={onConfirm}>
          {edit ? 'Send' : 'Ask again'}
        </Button>
      </div>
    </Dialog>
  );
}
