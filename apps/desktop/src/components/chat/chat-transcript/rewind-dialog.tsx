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
// `rewind` is set.
import { Button } from '@kubetail/ui/elements/button';
import { useState } from 'react';

import { Dialog, DialogDescription } from '@/components/primitives/dialog';
import { Textarea } from '@/components/primitives/text-entry';

/** A question to ask the chat again from: as it was, or edited first. */
export type Rewind = { fromID: string; question: string; edit: boolean };

type RewindDialogProps = {
  rewind: Rewind | null;
  /**
   * Why the chat cannot be asked again now, or null when it can. Another window
   * can start a turn while the dialog is open, so it stays open, edit and all.
   */
  unavailable: string | null;
  /** The last send of this edit was refused, which changed nothing. */
  refused?: boolean;
  /**
   * A send is in flight. The edit holds still, so what it sent is all of it: the
   * outcome closes the dialog, and the outbox keeps only what was sent.
   */
  sending?: boolean;
  /** Called with what to ask: the question, or the text the user edited it to. */
  onConfirm: (content: string) => void;
  /** Called with the edit's text as the user types it, while the dialog is open. */
  onEdit?: (text: string) => void;
  onClose: () => void;
};

export function RewindDialog({
  rewind,
  unavailable,
  refused = false,
  sending = false,
  onConfirm,
  onEdit,
  onClose,
}: RewindDialogProps) {
  // The rewind last asked about: the dialog fades out after `rewind` clears, still drawing it.
  const [shown, setShown] = useState(rewind);
  const [draft, setDraft] = useState(rewind?.question ?? '');
  if (rewind && rewind !== shown) {
    setShown(rewind);
    setDraft(rewind.question);
  }
  const edit = shown?.edit ?? false;
  const content = edit ? draft.trim() : (shown?.question ?? '');

  return (
    <Dialog open={!!rewind} onOpenChange={(open) => !open && onClose()} title={edit ? 'Edit message' : 'Ask again?'}>
      <div className="mb-4 flex flex-col gap-2">
        {edit && (
          <Textarea
            prose
            aria-label="Message"
            value={draft}
            readOnly={sending}
            onChange={(e) => {
              setDraft(e.target.value);
              // A dialog fading out still draws the edit the user closed.
              if (rewind) onEdit?.(e.target.value);
            }}
            className="min-h-20 text-sm md:text-sm"
            autoFocus
          />
        )}
        <DialogDescription>
          {edit ? 'Your edit replaces this message.' : 'This message is asked again in its place.'} Every message after
          it is deleted from every window, and the background tasks those turns started are stopped. What their commands
          ran, the files they wrote and the changes they made to the cluster stay done.
        </DialogDescription>
        {unavailable && <p className="text-sm text-muted-foreground">{unavailable}</p>}
        {!unavailable && refused && (
          <p className="text-sm text-muted-foreground">
            It was not sent: the chat changed meanwhile. Check it and send again.
          </p>
        )}
      </div>
      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="button" disabled={content === '' || unavailable !== null} onClick={() => onConfirm(content)}>
          {edit ? 'Send' : 'Ask again'}
        </Button>
      </div>
    </Dialog>
  );
}
