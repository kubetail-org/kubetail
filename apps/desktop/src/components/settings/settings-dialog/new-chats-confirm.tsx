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

// The dialog that says what a change to new chats' defaults widens, before it is
// done: the status card's and the New chats sections'.
import { Button } from '@kubetail/ui/elements/button';

import { Dialog } from '@/components/primitives/dialog';

/** What a change that widens new chats says before it is done. */
export type Confirm = { title: string; description: (scope: string) => string; action: string; destructive?: boolean };

export const CONFIRM_OUTSIDE: Confirm = {
  title: 'Start new chats outside the sandbox?',
  description: (scope) =>
    `Every command in a chat started from now on, ${scope}, will run as you, with your files, your credentials and the network, after you approve it. ` +
    'Chats that exist keep their own switch.',
  action: 'Start outside the sandbox',
  destructive: true,
};

type NewChatsConfirmProps = {
  /** Undefined until a change asks. */
  confirm: Confirm | undefined;
  /** The cluster whose new chats change, null for every cluster's. */
  clusterID: string | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => void;
};

export function NewChatsConfirm({ confirm, clusterID, open, onOpenChange, onConfirm }: NewChatsConfirmProps) {
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={confirm?.title ?? ''}
      description={confirm?.description(
        clusterID === null ? 'on a cluster without its own setting' : 'on this cluster',
      )}
    >
      <div className="flex justify-end gap-2">
        <Button variant="outline" onClick={() => onOpenChange(false)}>
          Cancel
        </Button>
        <Button
          variant={confirm?.destructive ? 'destructive' : 'default'}
          onClick={() => {
            onOpenChange(false);
            onConfirm();
          }}
        >
          {confirm?.action}
        </Button>
      </div>
    </Dialog>
  );
}
