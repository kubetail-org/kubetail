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
import { type Ref, useRef } from 'react';

import type { TimestampFormat } from '@/gql/graphql';
import { hasPrecision } from '@/lib/timestamp-format';
import {
  SYSTEM_TIMEZONE,
  TIMESTAMP_FORMATS,
  TIMESTAMP_PRECISIONS,
  type TimestampChoicesControl,
  useTimezoneOptions,
} from '@/lib/timestamp-settings';

// One setting: its name and value, the whole row opening the choices.
function Setting<T extends string>({
  label,
  value,
  options,
  shown = options.find((option) => option.value === value)?.label,
  disabled,
  triggerRef,
  onChange,
}: {
  label: string;
  value: T;
  options: { value: T; label: string }[];
  /** The value as the row draws it, its option's label by default. */
  shown?: string;
  disabled?: boolean;
  triggerRef?: Ref<HTMLButtonElement>;
  onChange: (value: T) => void;
}) {
  return (
    <Select value={value} disabled={disabled} onValueChange={(next) => next !== null && onChange(next)}>
      <SelectTrigger
        ref={triggerRef}
        size="xs"
        aria-label={label}
        className="w-full gap-4 border-0 px-0 dark:bg-transparent [&>svg]:hidden"
      >
        {label}
        <SelectValue className="min-w-0 justify-end text-[13px] text-muted-foreground">
          <span className="truncate">{shown}</span>
        </SelectValue>
      </SelectTrigger>
      <SelectContent alignItemWithTrigger={false}>
        {options.map((option) => (
          <SelectItem key={option.value} value={option.value}>
            {option.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

export function TimestampOptions({ settings, systemTimezone, changed, choose, reset }: TimestampChoicesControl) {
  const { timezone, format, precision } = settings;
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
        options={useTimezoneOptions(timezone, systemTimezone)}
        shown={timezone === SYSTEM_TIMEZONE ? 'System' : timezone}
        triggerRef={first}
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
