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

// The time zone picker: System, UTC, then every place this engine knows, each with its offset
// now. A native select, so typing a zone's first letters finds it.
import { useEffect, useMemo, useState } from 'react';

import { timezoneOffset } from '@/lib/timestamp-format';
import { isPlaceTimezone, SYSTEM_TIMEZONE } from '@/lib/timestamp-settings';

import { Select } from './field';

type ZoneOption = { value: string; label: string };

function zoneOptions(now: Date, systemTimezone: string): ZoneOption[] {
  const named = (zone: string) => `${zone} (${timezoneOffset(zone, now)})`;
  return [
    { value: SYSTEM_TIMEZONE, label: `System: ${named(systemTimezone)}` },
    { value: 'UTC', label: 'UTC' },
    ...Intl.supportedValuesOf('timeZone')
      .filter(isPlaceTimezone)
      .map((zone) => ({ value: zone, label: named(zone) })),
  ];
}

type TimezonePickerProps = {
  /** The setting as saved: `system`, or an IANA name. */
  value: string | undefined;
  /** The machine's zone, as times set to System are drawn in it. */
  systemTimezone: string;
  disabled?: boolean;
  onChange: (timezone: string) => void;
};

export function TimezonePicker({ value, systemTimezone, disabled, onChange }: TimezonePickerProps) {
  // The offsets are now's, read again when the machine's zone moves and when the window takes
  // focus, so they follow daylight saving.
  const [now, setNow] = useState(() => new Date());
  const options = useMemo(() => zoneOptions(now, systemTimezone), [now, systemTimezone]);
  useEffect(() => {
    const read = () => setNow(new Date());
    read();
    window.addEventListener('focus', read);
    return () => window.removeEventListener('focus', read);
  }, [systemTimezone]);
  // Until the setting is read the select names no zone, and a saved zone this engine does not
  // list still shows, by its name: a select left on a value no option has shows its first.
  let shown = options;
  if (value === undefined) shown = [{ value: '', label: '' }, ...options];
  else if (!options.some((o) => o.value === value)) shown = [...options, { value, label: value }];
  return (
    <Select
      aria-label="Time zone"
      className="w-72"
      disabled={disabled}
      value={value ?? ''}
      options={shown}
      onChange={(next) => {
        if (next !== value) onChange(next);
      }}
    />
  );
}
