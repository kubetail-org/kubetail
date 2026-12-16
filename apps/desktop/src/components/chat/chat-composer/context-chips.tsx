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

// What a dashboard send carries, one chip a part, above the box: the page under its
// namespace scope, and the open object. Each × leaves its part out of the send. The
// page's label, the namespace and the object's kind and name are cluster text, drawn
// through `VisibleText`, never in a `title`, and spelled by `visibleTitle` in a label.
import { Box, LayoutDashboard, X } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';

import { VisibleText } from '@/components/primitives/visible-text';
import type { ObjectChip, ViewChip } from '@/lib/dashboard-view';
import { visibleTitle } from '@/lib/visible-text';

type ContextChipsProps = {
  /** The view's chip, or null where none rides. */
  view: ViewChip | null;
  /** The open object's chip, or null where none rides. */
  object: ObjectChip | null;
  /** Without them the chips draw no ×: a held send's are fixed as it left. */
  onRemoveView?: () => void;
  onRemoveObject?: () => void;
};

export function ContextChips({ view, object, onRemoveView, onRemoveObject }: ContextChipsProps) {
  // With no chip the row is not drawn, and takes no room.
  if (!view && !object) return null;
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
    </ul>
  );
}

type ContextChipProps = { icon: LucideIcon; label: string; removeLabel: string; onRemove?: () => void };

// 24px tall: the × is a bare icon button, so it adds no height of its own.
function ContextChip({ icon: Icon, label, removeLabel, onRemove }: ContextChipProps) {
  return (
    <li className="flex h-6 max-w-full min-w-0 items-center gap-1.5 rounded-md bg-muted py-1 pr-1.5 pl-2 text-xs text-foreground">
      <Icon className="size-3.5 shrink-0" aria-hidden />
      <span className="min-w-0 truncate">
        <VisibleText text={label} />
      </span>
      {onRemove && (
        <button type="button" aria-label={removeLabel} className="shrink-0 rounded-sm" onClick={onRemove}>
          <X className="size-3" aria-hidden />
        </button>
      )}
    </li>
  );
}
