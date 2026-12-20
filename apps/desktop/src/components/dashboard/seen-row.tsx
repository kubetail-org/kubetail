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

// A detail row holding a moment, in the window's timestamp style, and how long ago it was,
// ticking: 2026-07-20T10:04:00.000Z · 2h ago.
import { useState } from 'react';

import { Age } from '@/components/dashboard/age';
import { DetailRow } from '@/components/dashboard/detail-row';
import { AbsoluteTime } from '@/components/primitives/absolute-time';
import { humanDuration } from '@/lib/human-duration';
import { formatTimeTitle, timestampMs } from '@/lib/timestamp-format';
import { useTimestampStyle } from '@/lib/timestamp-settings';

// `timestamp` is the wire time. One that did not parse has no age, and is spelled out.
export function SeenRow({ label, timestamp }: { label: string; timestamp: string | null | undefined }) {
  const style = useTimestampStyle();
  const [hoveredAt, setHoveredAt] = useState<number>();
  if (!timestamp) return <DetailRow label={label}>—</DetailRow>;
  const ms = timestampMs(timestamp);
  const readable = !Number.isNaN(ms);
  const at = formatTimeTitle(timestamp, style);
  const title = readable && hoveredAt !== undefined ? `${at} · ${humanDuration(hoveredAt - ms)} ago` : at;
  return (
    <DetailRow label={label} title={title} onPointerEnter={() => setHoveredAt(Date.now())}>
      <AbsoluteTime timestamp={timestamp} style={style} />
      {readable && (
        <>
          {' · '}
          <Age timestamp={timestamp} className="" /> ago
        </>
      )}
    </DetailRow>
  );
}
