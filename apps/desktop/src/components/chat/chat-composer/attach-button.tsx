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

// The composer's plus button, which opens the OS picker. macOS's picker takes files
// and folders together; elsewhere a menu asks which first. Where nothing can be
// attached it opens why.
import { Button } from '@kubetail/ui/elements/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@kubetail/ui/elements/dropdown-menu';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { Plus } from 'lucide-react';

import type { AttachmentPick } from '@/lib/attachment-picker';

type AttachButtonProps = {
  /** Whether one picker takes files and folders together, as macOS's does. */
  oneOSPicker: boolean;
  onPick: (pick: AttachmentPick) => void;
  /** Whether attaching waits, as while a send is out: what it carries is fixed. */
  disabled: boolean;
  /** Why nothing can be attached on this machine; the button then opens it. */
  unavailable?: string;
};

export function AttachButton({ oneOSPicker, onPick, disabled, unavailable }: AttachButtonProps) {
  const plus = {
    type: 'button',
    variant: 'ghost',
    size: 'icon',
    'aria-label': 'Attach files or folders',
    className: 'shrink-0 rounded-lg',
    disabled,
  } as const;
  if (unavailable !== undefined) {
    return (
      <Popover>
        <PopoverTrigger render={<Button {...plus} />}>
          <Plus aria-hidden />
        </PopoverTrigger>
        <PopoverContent align="start" sideOffset={8} className="w-72 text-sm text-muted-foreground">
          {unavailable}
        </PopoverContent>
      </Popover>
    );
  }
  if (oneOSPicker) {
    return (
      <Button {...plus} onClick={() => onPick('filesAndFolders')}>
        <Plus aria-hidden />
      </Button>
    );
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger render={<Button {...plus} />}>
        <Plus aria-hidden />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" sideOffset={8}>
        <DropdownMenuItem onClick={() => onPick('files')}>Files…</DropdownMenuItem>
        <DropdownMenuItem onClick={() => onPick('folder')}>Folder…</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
