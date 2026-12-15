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

// A @kubetail/ui badge (the mockups' `K8s/StatusPill`): a dot of its tone's colour and a word,
// on its tone's badge variant for an error or an attention tone, on a muted badge otherwise.
import { Badge } from '@kubetail/ui/elements/badge';
import { cn } from '@kubetail/ui/lib/utils';

import { VisibleText } from '@/components/primitives/visible-text';
import type { StatusVerdict } from '@/lib/cluster-cached-data-objects';
import { TONE, VERDICT_TONE } from '@/lib/cluster-health';
import type { Tone } from '@/lib/cluster-health';
import { visibleTitle } from '@/lib/visible-text';

const TONE_VARIANT: Partial<Record<Tone, 'destructive' | 'warning'>> = {
  error: 'destructive',
  attention: 'warning',
};

function Pill({ label, mark, tone }: { label: string; mark: string; tone: Tone }) {
  const variant = TONE_VARIANT[tone];
  return (
    <Badge
      variant={variant ?? 'secondary'}
      data-tone={mark}
      title={visibleTitle(label)}
      className={cn('max-w-full', !variant && 'text-foreground')}
    >
      <span aria-hidden className={cn('size-1.75 shrink-0 rounded-full', TONE[tone].dot)} />
      <span className="truncate">
        <VisibleText text={label} />
      </span>
    </Badge>
  );
}

// An object's status, coloured by its verdict.
export function StatusPill({ label, verdict }: { label: string; verdict: StatusVerdict }) {
  return <Pill label={label} mark={verdict} tone={VERDICT_TONE[verdict]} />;
}

// A label with no verdict behind it, such as an event's type, coloured by a palette tone.
export function TonePill({ label, tone }: { label: string; tone: Tone }) {
  return <Pill label={label} mark={tone} tone={tone} />;
}
