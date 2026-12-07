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

// A dot and a word on a muted pill (the mockups' `K8s/StatusPill`).
import { cn } from '@kubetail/ui/lib/utils';

import { VisibleText } from '@/components/primitives/visible-text';
import type { StatusVerdict } from '@/lib/cluster-cached-data-objects';
import { TONE, VERDICT_TONE } from '@/lib/cluster-health';
import type { Tone } from '@/lib/cluster-health';
import { visibleTitle } from '@/lib/visible-text';

function Pill({ label, mark, tone, destructive }: { label: string; mark: string; tone: Tone; destructive: boolean }) {
  return (
    <span
      data-tone={mark}
      title={visibleTitle(label)}
      className="inline-flex max-w-full items-center gap-1.5 rounded-md bg-muted px-2 py-0.5 text-xs font-medium"
    >
      <span aria-hidden className={cn('size-1.75 shrink-0 rounded-full', TONE[tone].dot)} />
      <span className={cn('truncate', destructive && 'text-destructive')}>
        <VisibleText text={label} />
      </span>
    </span>
  );
}

// An object's status, coloured by its verdict.
export function StatusPill({ label, verdict }: { label: string; verdict: StatusVerdict }) {
  return <Pill label={label} mark={verdict} tone={VERDICT_TONE[verdict]} destructive={verdict === 'failing'} />;
}

// A label with no verdict behind it, such as an event's type, coloured by a palette tone.
export function TonePill({ label, tone }: { label: string; tone: Tone }) {
  return <Pill label={label} mark={tone} tone={tone} destructive={tone === 'error'} />;
}
