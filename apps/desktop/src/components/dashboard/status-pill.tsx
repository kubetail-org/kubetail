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

// A status as a dot and a word on a muted pill (the mockups' `K8s/StatusPill`).
import { Tooltip, TooltipContent, TooltipTrigger } from '@kubetail/ui/elements/tooltip';
import { cn } from '@kubetail/ui/lib/utils';

import { VisibleText } from '@/components/primitives/visible-text';
import { HEALTH_TONE, TONE } from '@/lib/cluster-health';
import type { StatusTone } from '@/lib/cluster-health';
import { visibleTitle } from '@/lib/visible-text';

const PILL_CLASS = 'inline-flex max-w-full items-center gap-1.5 rounded-md bg-muted px-2 py-0.5 text-xs font-medium';

// A detail explains the label, and shows with it on hover and keyboard focus; without one, the
// title gives back what the pill cut.
export function StatusPill({ label, tone, detail }: { label: string; tone: StatusTone; detail?: string }) {
  const content = (
    <>
      <span aria-hidden className={cn('size-1.75 shrink-0 rounded-full', TONE[HEALTH_TONE[tone]].dot)} />
      <span className={cn('truncate', tone === 'failing' && 'text-destructive')}>
        <VisibleText text={label} />
      </span>
    </>
  );
  if (!detail) {
    return (
      <span data-tone={tone} title={visibleTitle(label)} className={PILL_CLASS}>
        {content}
      </span>
    );
  }
  return (
    <Tooltip>
      {/* oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- focusable so a keyboard reaches the detail */}
      <TooltipTrigger render={<span data-tone={tone} tabIndex={0} className={cn(PILL_CLASS, 'cursor-default')} />}>
        {content}
      </TooltipTrigger>
      <TooltipContent>
        <p className="font-medium">
          <VisibleText text={label} />
        </p>
        <p>
          <VisibleText text={detail} />
        </p>
      </TooltipContent>
    </Tooltip>
  );
}
