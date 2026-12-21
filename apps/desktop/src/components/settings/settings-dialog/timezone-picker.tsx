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

// The time zone picker, over the zones `useTimezoneOptions` offers. A native select, so typing a
// zone's first letters finds it.
import { useTimezoneOptions } from '@/lib/timestamp-settings';

import { Select } from './field';

type TimezonePickerProps = {
  /** The setting as saved: `system`, or an IANA name. */
  value: string | undefined;
  /** The machine's zone, as times set to System are drawn in it. */
  systemTimezone: string;
  disabled?: boolean;
  onChange: (timezone: string) => void;
};

export function TimezonePicker({ value, systemTimezone, disabled, onChange }: TimezonePickerProps) {
  const options = useTimezoneOptions([value], systemTimezone);
  return (
    <Select
      aria-label="Time zone"
      className="w-72"
      disabled={disabled}
      value={value ?? ''}
      // Until the setting is read the select names no zone: left on a value no option has, it
      // would show its first.
      options={value === undefined ? [{ value: '', label: '' }, ...options] : options}
      onChange={(next) => {
        if (next !== value) onChange(next);
      }}
    />
  );
}
