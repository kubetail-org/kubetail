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

import { VisibleText } from '@/components/primitives/visible-text';
import { formatTimeOfDay, formatTimestamp, isReadableTime, type TimestampStyle } from '@/lib/timestamp-format';

/**
 * A wire time as `style` writes it, in full or, `short`, its time of day. A time it reads is
 * text Kubetail writes, drawn as written so a locale's direction marks stay punctuation; one it
 * cannot read is the wire's own text, spelled out as any untrusted text is.
 */
export function AbsoluteTime({
  timestamp,
  style,
  short = false,
}: {
  timestamp: string;
  style: TimestampStyle;
  short?: boolean;
}) {
  if (!isReadableTime(timestamp)) return <VisibleText text={timestamp} />;
  return short ? formatTimeOfDay(timestamp, style) : formatTimestamp(timestamp, style);
}
