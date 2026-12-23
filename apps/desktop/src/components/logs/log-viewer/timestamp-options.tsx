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

// The View popover's Timestamp section: how this view writes its times, over the app's settings.
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@kubetail/ui/elements/select';
import { type Ref, useId, useRef, useState } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import type { TimestampFormat } from '@/gql/graphql';
import { hasPrecision } from '@/lib/timestamp-format';
import {
  SYSTEM_TIMEZONE,
  TIMESTAMP_FORMATS,
  TIMESTAMP_PRECISIONS,
  type TimestampChoicesControl,
  undrawableTimezone,
  useTimezoneOptions,
} from '@/lib/timestamp-settings';

// One setting: its name and value, the whole row opening the choices.
function Setting<T extends string>({
  label,
  value,
  options,
  shown = options.find((option) => option.value === value)?.label,
  disabled,
  note = null,
  triggerRef,
  onOpen,
  onChange,
}: {
  label: string;
  value: T;
  options: { value: T; label: string }[];
  /** The value as the row draws it, its option's label by default. */
  shown?: string;
  disabled?: boolean;
  /** Why the times are not written as the value says, null while they are. */
  note?: string | null;
  triggerRef?: Ref<HTMLButtonElement>;
  onOpen?: () => void;
  onChange: (value: T) => void;
}) {
  const noteId = useId();
  return (
    <>
      <Select
        value={value}
        disabled={disabled}
        onOpenChange={(open) => open && onOpen?.()}
        onValueChange={(next) => next !== null && onChange(next)}
      >
        <SelectTrigger
          ref={triggerRef}
          size="xs"
          aria-label={label}
          aria-describedby={note === null ? undefined : noteId}
          className="w-full gap-4 border-0 px-0 dark:bg-transparent [&>svg]:hidden"
        >
          {label}
          <SelectValue className="min-w-0 justify-end text-[13px] text-muted-foreground">
            <span className="truncate">{shown}</span>
          </SelectValue>
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false} align="end" className="w-auto min-w-(--anchor-width)">
          {options.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {note !== null && (
        <p id={noteId} className="mb-1 text-xs wrap-anywhere text-destructive">
          <VisibleText text={note} />
        </p>
      )}
    </>
  );
}

export function TimestampOptions({
  settings,
  savedTimezone,
  systemTimezone,
  changed,
  choose,
  reset,
}: TimestampChoicesControl) {
  const { timezone, format, precision } = settings;
  // The zone list is long and slow to build, so it waits until the user opens it.
  const [zonesOpened, setZonesOpened] = useState(false);
  const zones = useTimezoneOptions([savedTimezone, timezone], systemTimezone, { enabled: zonesOpened });
  const first = useRef<HTMLButtonElement>(null);
  return (
    <div role="group" aria-label="Timestamp" className="flex flex-col">
      <div className="mt-1 mb-2 flex justify-between text-xs font-medium text-muted-foreground">
        Timestamp
        {changed && (
          <button
            type="button"
            title="Use the app's settings"
            className="rounded-sm text-primary outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
            onClick={() => {
              reset();
              // The button goes with the choices, so focus moves to what it reset.
              first.current?.focus();
            }}
          >
            Reset
          </button>
        )}
      </div>
      <Setting
        label="Time zone"
        value={timezone}
        options={zones}
        shown={timezone === SYSTEM_TIMEZONE ? 'System' : timezone}
        note={undrawableTimezone(timezone)}
        triggerRef={first}
        onOpen={() => setZonesOpened(true)}
        onChange={(next) => choose({ timezone: next })}
      />
      <Setting<TimestampFormat>
        label="Format"
        value={format}
        options={TIMESTAMP_FORMATS}
        onChange={(next) => choose({ format: next })}
      />
      <Setting
        label="Precision"
        value={String(precision)}
        options={TIMESTAMP_PRECISIONS}
        disabled={!hasPrecision(format)}
        onChange={(next) => choose({ precision: Number(next) })}
      />
    </div>
  );
}
