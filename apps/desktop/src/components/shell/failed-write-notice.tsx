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

// The one place a failed write is shown, for every view that does not draw its
// own: the latest one's message, until dismissed or its time runs out.
import { Button } from '@kubetail/ui/elements/button';
import { X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';

import { VisibleText } from '@/components/primitives/visible-text';
import { onError } from '@/lib/error-bus';

export const DISMISS_AFTER_MS = 8_000;

export function FailedWriteNotice() {
  const [message, setMessage] = useState<string | null>(null);

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | null = null;
    const unsubscribe = onError(({ failedWrite }) => {
      if (failedWrite === undefined) return;
      setMessage(failedWrite);
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => setMessage(null), DISMISS_AFTER_MS);
    });
    return () => {
      unsubscribe();
      if (timer) clearTimeout(timer);
    };
  }, []);

  if (message === null) return null;

  // Into `body`, above the dialogs' z-50, so a write refused from a dialog shows
  // over it. Inserted only on a failure: a modal dialog hides from assistive tech
  // what was in the page when it opened, and Base UI counts no press on an
  // element added after it opened as outside it. An alert is read on insertion.
  // On the page's background, `VisibleText`'s marks keep their contrast.
  return createPortal(
    <div
      role="alert"
      className="fixed inset-x-0 top-16 z-60 mx-auto flex w-fit max-w-[calc(100%-2rem)] items-center gap-2 rounded-lg border border-destructive bg-background py-1 pr-1 pl-3 text-xs text-destructive shadow"
    >
      <span className="min-w-0 flex-1 wrap-break-word">
        <VisibleText text={message} />
      </span>
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label="Dismiss"
        title="Dismiss"
        onClick={() => setMessage(null)}
      >
        <X aria-hidden />
      </Button>
    </div>,
    document.body,
  );
}
