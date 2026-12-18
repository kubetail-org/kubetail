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

// The Overview's top row: four tiles, each a label, a figure and a line under it. The compact
// row a new chat's glance draws has smaller figures, and follows the window and its
// container's width as that page's compact Needs attention does.
import { cn } from '@kubetail/ui/lib/utils';
import type { ReactNode } from 'react';

import { TONE } from '@/lib/cluster-health';
import type { NodeCounts, Overview, PodCounts } from '@/lib/overview';

import { Loading } from './loading';

const MUTED = 'text-muted-foreground';

// Undefined data draws the spinner in place of the figure and its line.
function Tile({ label, value, sub, compact }: { label: string; value?: ReactNode; sub?: ReactNode; compact: boolean }) {
  return (
    // Compact, 80px tall: 60px of text and 9px over and under it.
    <div
      className={cn(
        'flex min-w-0 flex-col gap-1 rounded-lg border border-border bg-background px-3.5',
        compact ? 'py-2.25' : 'py-3',
      )}
    >
      <div className="truncate text-xs/4.5 font-medium text-muted-foreground">{label}</div>
      {value === undefined ? (
        <Loading />
      ) : (
        <>
          <div
            className={cn(
              'truncate leading-none font-semibold text-foreground tabular-nums',
              compact ? 'text-base' : 'text-[22px]',
            )}
          >
            {value}
          </div>
          <div className="truncate text-xs/4.5">{sub}</div>
        </>
      )}
    </div>
  );
}

// A held reading can miss what changed during the outage, so it states only what it found
// wrong: no all-clear, and no "none".
function nodesLine({ ready, total }: NodeCounts, live: boolean): ReactNode {
  if (!live && ready === total) return null;
  if (total === 0) return <span className={MUTED}>No nodes</span>;
  if (ready === total) return <span className={TONE.ok.text}>All nodes Ready</span>;
  return <span className={TONE.error.text}>{total - ready} not ready</span>;
}

function podsLine({ failing, pending, total }: PodCounts, live: boolean): ReactNode {
  if (!live && failing === 0 && pending === 0) return null;
  if (total === 0) return <span className={MUTED}>No pods</span>;
  if (failing === 0 && pending === 0) return <span className={TONE.ok.text}>All pods running</span>;
  return (
    <>
      {failing > 0 && <span className={TONE.error.text}>{failing} failing</span>}
      {failing > 0 && pending > 0 && <span className={MUTED}> · </span>}
      {pending > 0 && <span className={TONE.attention.text}>{pending} pending</span>}
    </>
  );
}

function workloadsLine(n: number): ReactNode {
  return <span className={MUTED}>{n === 1 ? '1 workload' : `${n} workloads`}</span>;
}

type TilesProps = {
  nodes?: NodeCounts;
  pods?: PodCounts;
  // The totals, never the rows the cards are given.
  namespaces?: Pick<NonNullable<Overview['namespaces']>, 'count' | 'workloads'>;
  warnings?: Pick<NonNullable<Overview['warnings']>, 'count'>;
  // Whether the figures are current; held ones make no all-clear claim.
  live?: boolean;
  compact?: boolean;
};

export function Tiles({ nodes, pods, namespaces, warnings, live = true, compact = false }: TilesProps) {
  return (
    <div
      className={cn(
        'grid gap-3',
        compact ? 'grid-cols-2 min-[960px]:@lg:grid-cols-4' : 'grid-cols-1 @sm:grid-cols-2 @3xl:grid-cols-4',
      )}
    >
      <Tile
        label="Nodes ready"
        value={nodes && `${nodes.ready} / ${nodes.total}`}
        sub={nodes && nodesLine(nodes, live)}
        compact={compact}
      />
      <Tile
        label="Pods running"
        value={pods && `${pods.running} / ${pods.total}`}
        sub={pods && podsLine(pods, live)}
        compact={compact}
      />
      <Tile
        label="Namespaces"
        value={namespaces?.count}
        sub={namespaces && workloadsLine(namespaces.workloads)}
        compact={compact}
      />
      <Tile
        label="Warnings"
        value={warnings && <span className={cn(warnings.count > 0 && TONE.error.text)}>{warnings.count}</span>}
        sub={<span className={MUTED}>in the last hour</span>}
        compact={compact}
      />
    </div>
  );
}
