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

// The mark beside an object's status that a monitor incident is open on it, which opens that
// incident. The status beside it keeps its own verdict. Signal labels are the sidecar's fixed
// text.
import { Button } from '@kubetail/ui/elements/button';
import { Tooltip, TooltipContent, TooltipTrigger } from '@kubetail/ui/elements/tooltip';
import { cn } from '@kubetail/ui/lib/utils';
import { TriangleAlert } from 'lucide-react';

import { TONE } from '@/lib/cluster-health';
import { useDialog } from '@/lib/dialog';
import { SEVERITY_TONE } from '@/lib/incidents';
import type { Incident } from '@/lib/incidents';

// The incidents are an object's open ones, in the incident list's order.
export function IncidentMarker({ incidents }: { incidents: readonly Incident[] }) {
  const { openDialog } = useDialog();
  if (incidents.length === 0) return null;
  // A baseline incident raised no alert, so it marks the object in grey and gives way to one
  // that did.
  const shown = incidents.find((i) => !i.baseline) ?? incidents[0];
  const label = `${incidents.length === 1 ? 'Open incident' : 'Open incidents'}: ${incidents.map((i) => i.signalLabel).join(', ')}${shown.baseline ? ', found when monitoring started' : ''}`;
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={label}
            data-baseline={shown.baseline || undefined}
            onClick={() => openDialog('incidents', shown.id)}
          />
        }
      >
        <TriangleAlert
          aria-hidden
          className={cn(
            'size-3.5',
            shown.baseline ? 'text-muted-foreground' : TONE[SEVERITY_TONE[shown.severity]].text,
          )}
        />
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}
