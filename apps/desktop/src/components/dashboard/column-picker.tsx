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

// A table's column picker: a button opening the table's columns in its order, to show, hide
// and move each, and a Reset back to the defaults.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { Columns3 } from 'lucide-react';

import { ColumnList, type ColumnListProps } from '@/components/primitives/column-list';

type ColumnPickerProps = ColumnListProps & {
  // Back to the defaults; disabled while nothing differs from them.
  onReset: () => void;
  changed: boolean;
};

export function ColumnPicker({ columns, onToggle, onReorder, onReset, changed }: ColumnPickerProps) {
  return (
    <Popover>
      <PopoverTrigger render={<Button variant="outline" size="icon" />} aria-label="Columns">
        <Columns3 aria-hidden />
      </PopoverTrigger>
      {/* No taller than the room the window leaves it: a kind can have more columns than fit. */}
      <PopoverContent align="end" className="flex max-h-(--available-height) w-auto flex-col gap-1">
        <div className="mb-1 flex items-center justify-between gap-4">
          <p className="text-xs font-medium text-muted-foreground">Columns</p>
          <Button variant="link" size="sm" className="h-auto p-0 text-xs" disabled={!changed} onClick={onReset}>
            Reset
          </Button>
        </div>
        <ColumnList columns={columns} onToggle={onToggle} onReorder={onReorder} />
      </PopoverContent>
    </Popover>
  );
}
