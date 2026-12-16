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

// Floats over the app's bottom edge while onboarding's completion is unsaved. An
// overlay, not a band: the gate sits outside the layout's column.
import { Button } from '@kubetail/ui/elements/button';
import { X } from 'lucide-react';

export function SaveFailedNotice({ onRetry, onDismiss }: { onRetry: () => void; onDismiss: () => void }) {
  return (
    <div
      role="alert"
      className="fixed inset-x-0 bottom-4 z-50 mx-auto flex w-fit max-w-[calc(100%-2rem)] items-center gap-2 rounded-lg border border-border bg-background py-1 pr-1 pl-3 text-xs shadow-md"
    >
      <span className="min-w-0 flex-1">
        Couldn’t save your setup. Kubetail will show the welcome screen again next launch.
      </span>
      <Button type="button" variant="outline" size="xs" onClick={onRetry}>
        Retry
      </Button>
      <Button type="button" variant="ghost" size="icon-xs" aria-label="Dismiss" title="Dismiss" onClick={onDismiss}>
        <X aria-hidden />
      </Button>
    </div>
  );
}
