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

// A cluster row's last refused enable, disable or default write, naming the cluster,
// until the next write to it. The row's control is the retry.
import { cn } from '@kubetail/ui/lib/utils';
import { CircleAlert } from 'lucide-react';

import { VisibleText } from '@/components/primitives/visible-text';
import { type ClusterWriteRefusal as Refusal, useClusterWrites } from '@/lib/cluster-writes';

function refusalText({ kind, value }: Refusal): [before: string, after: string] {
  if (kind === 'enabled') return [value ? 'Couldn’t enable ' : 'Couldn’t disable ', ''];
  return value ? ['Couldn’t make ', ' the default'] : ['Couldn’t remove ', ' as the default'];
}

export function ClusterWriteRefusal({ id, name, className }: { id: string; name: string; className?: string }) {
  const refusal = useClusterWrites().refusal(id);
  if (!refusal) return null;
  const [before, after] = refusalText(refusal);
  return (
    <div role="alert" className={cn('flex min-w-0 items-center gap-1.5 text-xs text-destructive', className)}>
      <CircleAlert aria-hidden className="size-3.5 shrink-0" />
      <span className="min-w-0 truncate">
        {before}
        <VisibleText text={name} />
        {after}
      </span>
    </div>
  );
}
