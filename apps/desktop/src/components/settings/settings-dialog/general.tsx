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

// The Settings dialog's General tab.
import type { ReactNode } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import type { TimestampFormat } from '@/gql/graphql';
import { formatTimestamp, hasPrecision, isKnownTimezone } from '@/lib/timestamp-format';
import { SYSTEM_TIMEZONE, useTimestampSettingsControl, useTimestampStyle } from '@/lib/timestamp-settings';

import { ColorSchemePicker } from './color-scheme-picker';
import { Select } from './field';
import { Group } from './group';
import { TimezonePicker } from './timezone-picker';

// The instant each format's option is shown at, written in the zone chosen.
const SAMPLE = '2026-12-20T09:38:01.442123456Z';

const FORMATS: { value: TimestampFormat; label: string }[] = [
  { value: 'ISO_8601', label: 'ISO 8601' },
  { value: 'RFC_3339', label: 'RFC 3339' },
  { value: 'UNIX', label: 'Unix seconds' },
  { value: 'UNIX_MILLIS', label: 'Unix milliseconds' },
  { value: 'LOCALE', label: 'System locale' },
];

const PRECISIONS = [
  { value: '0', label: 'Seconds (0)' },
  { value: '3', label: 'Milliseconds (3)' },
  { value: '6', label: 'Microseconds (6)' },
  { value: '9', label: 'Nanoseconds (9)' },
];

// A row of a group's card: its label and note, then its control. The row stacks while the
// card is too narrow for the text beside the control, as at the window's minimum width.
function Row({
  label,
  note,
  error,
  children,
}: {
  label: string;
  note: string;
  error?: string | null;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-col items-start gap-3 p-4 @lg:flex-row @lg:items-center">
      <div className="flex min-w-0 flex-col gap-0.5 @lg:flex-1">
        <span className="text-sm text-popover-foreground">{label}</span>
        <span className="text-xs text-muted-foreground">{note}</span>
        {error && (
          <span className="text-xs text-destructive">
            <VisibleText text={error} />
          </span>
        )}
      </div>
      {children}
    </div>
  );
}

function TimeSettings() {
  const { settings, phase, systemTimezone, timezone, format, precision } = useTimestampSettingsControl();
  const style = useTimestampStyle();
  // Nothing to change until Local-Server has said what is saved.
  const unread = settings === undefined;
  // Local-Server knows zones from Go's database, which can be newer than this engine's.
  const undrawable =
    settings && settings.timezone !== SYSTEM_TIMEZONE && !isKnownTimezone(settings.timezone)
      ? `This system cannot show times in ${settings.timezone}, so they are shown in UTC.`
      : null;
  return (
    <Group title="Time" lede={phase === 'failed' && unread ? 'Kubetail could not read the time settings.' : undefined}>
      <div className="@container divide-y rounded-lg border">
        <Row label="Time zone" note="Every time Kubetail shows is in this zone." error={timezone.error ?? undrawable}>
          <TimezonePicker
            value={settings?.timezone}
            systemTimezone={systemTimezone}
            disabled={unread || timezone.sending}
            onChange={(tz) => void timezone.run(tz)}
          />
        </Row>
        <Row label="Format" note="How a time is written." error={format.error}>
          <Select
            aria-label="Format"
            className="w-72"
            disabled={unread || format.sending}
            value={style.format}
            options={FORMATS.map(({ value, label }) => ({
              value,
              label: `${label}: ${formatTimestamp(SAMPLE, { ...style, format: value })}`,
              // The sample is a time Kubetail writes: the locale's direction marks are punctuation.
              plain: true,
            }))}
            onChange={(next) => void format.run(next)}
          />
        </Row>
        <Row label="Precision" note="The digits after the second, where the format has them." error={precision.error}>
          <Select
            aria-label="Precision"
            className="w-72"
            disabled={unread || precision.sending || !hasPrecision(style.format)}
            value={String(style.precision)}
            options={PRECISIONS}
            onChange={(next) => void precision.run(Number(next))}
          />
        </Row>
      </div>
    </Group>
  );
}

export function GeneralSettings() {
  return (
    <>
      <Group title="Appearance">
        <div className="@container rounded-lg border">
          <Row label="Mode" note="Follow your system, or pick one.">
            <ColorSchemePicker />
          </Row>
        </div>
      </Group>
      <TimeSettings />
    </>
  );
}
