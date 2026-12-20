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

// The time since a moment, as kubectl prints an age: the largest unit alone (45s, 22m, 3d),
// ticking.
import ReactTimeAgo from 'react-timeago';
import type { Formatter } from 'react-timeago';

import { formatTimeTitle, timestampMs } from '@/lib/timestamp-format';
import { useTimestampStyle } from '@/lib/timestamp-settings';

const UNIT: Record<string, string> = {
  second: 's',
  minute: 'm',
  hour: 'h',
  day: 'd',
  week: 'w',
  month: 'mo',
  year: 'y',
};
const shortAge: Formatter = (value, unit) => `${value}${UNIT[unit]}`;

// The time since `timestamp`, a wire time, titled with the time in the window's style; a dash
// for no time, or for one that did not parse, titled with it spelled out. `short` words it as
// kubectl does, otherwise as "5 minutes ago". Muted unless the caller styles it.
export function Age({
  timestamp,
  short = true,
  className = 'text-xs text-muted-foreground',
}: {
  timestamp: string | null | undefined;
  short?: boolean;
  className?: string;
}) {
  const style = useTimestampStyle();
  if (typeof timestamp !== 'string' || timestamp === '') return <span className={className}>—</span>;
  const ms = timestampMs(timestamp);
  const title = formatTimeTitle(timestamp, style);
  return (
    <span className={className} title={Number.isNaN(ms) ? title : undefined}>
      {Number.isNaN(ms) ? (
        '—'
      ) : (
        <ReactTimeAgo
          date={ms}
          title={title}
          component="span"
          formatter={short ? shortAge : undefined}
          maxPeriod={60}
        />
      )}
    </span>
  );
}

// Youngest first.
export function ageSortValue(ms: number): number | undefined {
  return Number.isNaN(ms) ? undefined : -ms;
}
