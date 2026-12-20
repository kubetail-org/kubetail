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

// What a send carries, one chip a part, above the box: on a dashboard, the page
// under its namespace scope and the open object; and each file or folder the user
// attached. Each × leaves its part out of the send. The page's label, the namespace,
// the object's kind and name and an attachment's path are drawn through
// `VisibleText`, never in a `title`, and spelled by `visibleTitle` in a label. Two
// paths can differ only in their spaces, so a chip keeps every space and spells
// a path's trailing ones.
import { Box, File, Folder, LayoutDashboard, X } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';

import { VisibleText } from '@/components/primitives/visible-text';
import { NO_ATTACHMENTS, type Attachment } from '@/lib/chat-outbox';
import type { ObjectChip, ViewChip } from '@/lib/dashboard-view';
import { spell, visibleTitle } from '@/lib/visible-text';

type ContextChipsProps = {
  /** The view's chip, or null where none rides. */
  view: ViewChip | null;
  /** The open object's chip, or null where none rides. */
  object: ObjectChip | null;
  /** The files and folders the user attached. */
  attachments?: readonly Attachment[];
  /** Without them the chips draw no ×: a held send's are fixed as it left. */
  onRemoveView?: () => void;
  onRemoveObject?: () => void;
  onDetach?: (path: string) => void;
};

export function ContextChips({
  view,
  object,
  attachments = NO_ATTACHMENTS,
  onRemoveView,
  onRemoveObject,
  onDetach,
}: ContextChipsProps) {
  // With no chip the row is not drawn, and takes no room.
  if (!view && !object && attachments.length === 0) return null;
  return (
    <ul aria-label="Sent with the message" className="flex flex-wrap gap-1.5">
      {view && (
        <ContextChip
          icon={LayoutDashboard}
          label={view.label}
          removeLabel="Don't send the view"
          onRemove={onRemoveView}
        />
      )}
      {object && (
        <ContextChip
          icon={Box}
          label={`${object.kind} · ${object.name}`}
          removeLabel={visibleTitle(`Don't send ${object.kind} ${object.name}`)}
          onRemove={onRemoveObject}
        />
      )}
      {attachments.map(({ kind, path }) => (
        <ContextChip
          key={path}
          icon={kind === 'Folder' ? Folder : File}
          label={path}
          trailing="edges"
          removeLabel={removeLabelOf(path)}
          onRemove={onDetach && (() => onDetach(path))}
        />
      ))}
    </ul>
  );
}

// An accessible name reads a run of spaces, tabs and newlines as one space and
// drops it at the end, so all but a lone space between words are spelled.
function removeLabelOf(path: string): string {
  return `Don't send ${visibleTitle(path)}`.replaceAll(/[\t\n]|(?<= ) | $/g, spell);
}

type ContextChipProps = {
  icon: LucideIcon;
  label: string;
  /** Spells the label's trailing spaces and the newlines at its ends, as `VisibleText` does. */
  trailing?: 'edges';
  removeLabel: string;
  onRemove?: () => void;
};

// 24px tall on one line: the × is a bare icon button, so it adds no height of
// its own. A long label wraps, so two paths never read alike.
function ContextChip({ icon: Icon, label, trailing, removeLabel, onRemove }: ContextChipProps) {
  return (
    <li className="flex min-h-6 max-w-full min-w-0 items-center gap-1.5 rounded-md bg-muted py-1 pr-1.5 pl-2 text-xs text-foreground">
      <Icon className="size-3.5 shrink-0" aria-hidden />
      <span className="min-w-0 break-all whitespace-pre-wrap">
        <VisibleText text={label} trailing={trailing} />
      </span>
      {onRemove && (
        <button type="button" aria-label={removeLabel} className="shrink-0 rounded-sm" onClick={onRemove}>
          <X className="size-3" aria-hidden />
        </button>
      )}
    </li>
  );
}
