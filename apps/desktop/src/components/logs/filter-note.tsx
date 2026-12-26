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

// How much of a view the user's source filter shows, said where the view is named: the log
// window's bar and the live card's source line.
import { cn } from '@kubetail/ui/lib/utils';

import type { FilterSummary } from '@/components/logs/log-viewer';

/** "2 of 6 containers". */
export function FilterNote({ summary: { shown, total }, className }: { summary: FilterSummary; className?: string }) {
  return (
    <span data-testid="logs-filtered" className={cn('text-xs text-muted-foreground', className)}>
      {shown} of {total} {total === 1 ? 'container' : 'containers'}
    </span>
  );
}
