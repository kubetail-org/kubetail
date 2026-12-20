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

// A column picker's list: the columns in their order, each with a checkbox to show or hide it
// and, at the right edge, a handle to drag it to another place. The handle also moves it from
// the keyboard: Space picks it up, the arrows move it, Space drops it.
//
// dnd-kit reads pointer events, not HTML drag and drop: the webview's own file drop
// (Tauri's `dragDropEnabled`) swallows the latter on Windows.
import { DndContext, KeyboardSensor, PointerSensor, closestCenter, useSensor, useSensors } from '@dnd-kit/core';
import type { DragEndEvent } from '@dnd-kit/core';
import {
  SortableContext,
  arrayMove,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from '@dnd-kit/sortable';
import { CSS } from '@dnd-kit/utilities';
import { Checkbox } from '@kubetail/ui/elements/checkbox';
import { Label } from '@kubetail/ui/elements/label';
import { cn } from '@kubetail/ui/lib/utils';
import { GripVertical } from 'lucide-react';

import { VisibleText } from '@/components/primitives/visible-text';

export type PickerColumn = {
  key: string;
  header: string;
  shown: boolean;
  // False for a column the table always shows, such as Name: its box stays checked.
  hideable: boolean;
};

export type ColumnListProps = {
  // In the table's order.
  columns: readonly PickerColumn[];
  onToggle: (key: string, shown: boolean) => void;
  // Every key, in the new order.
  onReorder: (keys: string[]) => void;
};

export function ColumnList({ columns, onToggle, onReorder }: ColumnListProps) {
  const sensors = useSensors(
    useSensor(PointerSensor),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  );
  const keys = columns.map((c) => c.key);
  const onDragEnd = ({ active, over }: DragEndEvent) => {
    if (!over || active.id === over.id) return;
    onReorder(arrayMove(keys, keys.indexOf(String(active.id)), keys.indexOf(String(over.id))));
  };

  return (
    // Padded out to its margin, so the scroller holds a handle's focus ring and a checkbox's
    // hit area, which reaches 8px above and below the box; less, and a list that fits scrolls.
    <div data-testid="column-list" className="-mx-1 -my-2 flex min-h-0 flex-col gap-1 overflow-y-auto px-1 py-2">
      <DndContext sensors={sensors} collisionDetection={closestCenter} onDragEnd={onDragEnd}>
        <SortableContext items={keys} strategy={verticalListSortingStrategy}>
          {columns.map((c) => (
            <Row key={c.key} column={c} onToggle={onToggle} />
          ))}
        </SortableContext>
      </DndContext>
    </div>
  );
}

function Row({ column, onToggle }: { column: PickerColumn; onToggle: (key: string, shown: boolean) => void }) {
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({
    id: column.key,
  });
  return (
    <div
      ref={setNodeRef}
      data-column={column.key}
      // Up and down alone: the list is one column.
      style={{ transform: CSS.Translate.toString(transform && { ...transform, x: 0 }), transition }}
      className={cn('flex items-center gap-4 rounded-sm bg-popover', isDragging && 'relative z-10 shadow-sm')}
    >
      <Label className="flex-1 font-normal">
        <Checkbox
          checked={column.shown}
          disabled={!column.hideable}
          onCheckedChange={(on) => onToggle(column.key, on)}
        />
        {/* A CRD names its own columns. */}
        <VisibleText text={column.header} />
      </Label>
      <button
        type="button"
        ref={setActivatorNodeRef}
        {...attributes}
        {...listeners}
        aria-label={`Move ${column.header}`}
        className="touch-none rounded-sm text-muted-foreground hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
      >
        <GripVertical className="size-4" aria-hidden />
      </button>
    </div>
  );
}
