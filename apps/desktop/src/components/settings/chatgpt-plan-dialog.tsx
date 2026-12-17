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

// Says, once, that requests on ChatGPT models use the user's plan. Escape or a
// press outside dismisses it as *Got it* does.
import { Button } from '@kubetail/ui/elements/button';

import { Dialog } from '@/components/primitives/dialog';

export function ChatGPTPlanDialog({ open, onDismiss }: { open: boolean; onDismiss: () => void }) {
  return (
    <Dialog open={open} onOpenChange={(next) => !next && onDismiss()} title="You're using your ChatGPT plan">
      <div className="flex flex-col gap-4">
        <p className="text-sm text-muted-foreground">
          Requests Kubetail sends on ChatGPT models use your plan. You can manage usage in ChatGPT&apos;s settings.
        </p>
        <Button className="self-end" onClick={onDismiss}>
          Got it
        </Button>
      </div>
    </Dialog>
  );
}
