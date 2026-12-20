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

import { AbsoluteTime } from '@/components/primitives/absolute-time';
import type { LogsViewAction } from '@/lib/logs-view';
import { useTimestampStyle } from '@/lib/timestamp-settings';

// Where a view starts, in words, its moment in the window's timestamp style.
export function AnchorLine({ anchor }: { anchor: LogsViewAction['anchor'] }) {
  const timestampStyle = useTimestampStyle();
  if (anchor.kind === 'Head') return 'from the start';
  if (anchor.kind === 'Tail') return 'at the newest line';
  return (
    <>
      {'from '}
      {anchor.at !== null && <AbsoluteTime timestamp={anchor.at} style={timestampStyle} />}
    </>
  );
}
