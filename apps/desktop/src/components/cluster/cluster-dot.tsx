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

import { cn } from '@kubetail/ui/lib/utils';

import { SyncingIcon } from '@/components/primitives/syncing-icon';
import { TONE, drawnTone } from '@/lib/cluster-health';
import type { Tone } from '@/lib/cluster-health';

// A cluster's overall tone as a circle. While its cache syncs, the turning arrow in the tone's
// drawn colour (`drawnTone`); 10px, as an 8px arrow does not read as one. `label` makes it an image of that name,
// where nothing beside it says the verdict.
export function ClusterDot({
  tone,
  syncing = false,
  title,
  label,
  className,
}: {
  tone: Tone;
  syncing?: boolean;
  title?: string;
  label?: string;
  className?: string;
}) {
  const named = label ? { role: 'img', 'aria-label': label } : {};
  if (syncing) {
    return (
      <span
        data-testid="cluster-dot"
        data-tone={tone}
        data-syncing
        title={title}
        {...named}
        className={cn('flex size-2.5 shrink-0', TONE[drawnTone(tone, true)].text, className)}
      >
        <SyncingIcon strokeWidth={3} className="size-full" />
      </span>
    );
  }
  return (
    <span
      data-testid="cluster-dot"
      data-tone={tone}
      title={title}
      {...named}
      className={cn('size-2 shrink-0 rounded-full', TONE[tone].dot, className)}
    />
  );
}
