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

// An object's menu of actions behind a ghost icon button. Copy name is the menu's own; it
// hands every other item to `onAction`. Ask sits under a separator, and hands focus to the
// chat's box, so the menu returns none to its trigger as it closes.
import { Button } from '@kubetail/ui/elements/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@kubetail/ui/elements/dropdown-menu';
import { Copy, FileCode, MessageCircleQuestion, MoreHorizontal, ScrollText } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import { Fragment, useState } from 'react';
import type { ReactNode } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import { copyToClipboard } from '@/lib/clipboard';
import type { ObjectAction, ObjectMenuItem } from '@/lib/object-actions';
import { visibleTitle } from '@/lib/visible-text';

// A custom resource's kind is cluster text, so Ask draws it through `VisibleText`, and wraps
// a long one inside the menu's width.
const ITEM: Record<ObjectMenuItem, { label: (kind: string) => ReactNode; icon: LucideIcon }> = {
  yaml: { label: () => 'View YAML', icon: FileCode },
  logs: { label: () => 'View logs', icon: ScrollText },
  'copy-name': { label: () => 'Copy name', icon: Copy },
  ask: {
    label: (kind) => (
      <span className="min-w-0 wrap-anywhere">
        Ask about this <VisibleText text={kind.toLowerCase()} />
      </span>
    ),
    icon: MessageCircleQuestion,
  },
};

type ActionsMenuProps = {
  items: readonly ObjectMenuItem[];
  // The object's kind, for Ask's label.
  kind: string;
  // The object's name, for the trigger's label and Copy name.
  name: string;
  // The actions that cannot run yet, drawn disabled.
  disabled: readonly ObjectAction[];
  onAction: (action: ObjectAction) => void;
};

export function ActionsMenu({ items, kind, name, disabled, onAction }: ActionsMenuProps) {
  const [asked, setAsked] = useState(false);
  return (
    <DropdownMenu
      onOpenChange={(open) => {
        if (open) setAsked(false);
      }}
    >
      <DropdownMenuTrigger
        render={<Button type="button" variant="ghost" size="icon-sm" />}
        aria-label={`Actions for ${visibleTitle(name)}`}
      >
        <MoreHorizontal className="size-4" aria-hidden />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" sideOffset={6} finalFocus={asked ? false : undefined} className="w-50">
        {items.map((item) => {
          const { label, icon: Icon } = ITEM[item];
          return (
            <Fragment key={item}>
              {item === 'ask' && <DropdownMenuSeparator />}
              <DropdownMenuItem
                disabled={item !== 'copy-name' && disabled.includes(item)}
                onClick={() => {
                  if (item === 'copy-name') {
                    void copyToClipboard(name);
                    return;
                  }
                  if (item === 'ask') setAsked(true);
                  onAction(item);
                }}
              >
                <Icon className="size-4" aria-hidden />
                {label(kind)}
              </DropdownMenuItem>
            </Fragment>
          );
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
