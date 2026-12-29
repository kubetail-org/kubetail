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

// A new chat's *Needs attention*: a pill naming how many pods are failing and pending, whose
// popup lists the problem pods, each a button that hands the caller a question about it. It is
// drawn only for a reading with problems in it (`OverviewGlance`). The pill names the namespace
// scope it is under, so a namespace's count never reads as the cluster's.
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { cn } from '@kubetail/ui/lib/utils';
import { Link } from '@tanstack/react-router';
import { ChevronDown, ChevronRight, ChevronUp } from 'lucide-react';
import { useState } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import { VERDICT_TONE } from '@/lib/cluster-cached-data-objects';
import type { Overview, ProblemPod } from '@/lib/overview';
import { TONE, type Tone } from '@/lib/tone';
import { visibleTitle } from '@/lib/visible-text';

export type AttentionPillProps = {
  problems: NonNullable<Overview['problems']>;
  pods: NonNullable<Overview['pods']>;
  syncing: boolean;
  /** A row's Ask, with its pod. It closes the popup and returns it no focus. */
  onAsk: (pod: ProblemPod) => void;
  /** Whether Ask can run now; the rows are drawn disabled otherwise. */
  canAsk: boolean;
  /** The namespace scope the counts are under, absent for every namespace. */
  namespace?: string;
};

const Dot = ({ tone }: { tone: Tone }) => (
  <span aria-hidden className={cn('size-1.75 shrink-0 rounded-full', TONE[tone].dot)} />
);

// " in shop", after the counts, while the window is scoped to a namespace.
const inScope = (namespace: string | undefined) =>
  namespace !== undefined && (
    <span className="text-muted-foreground">
      {' in '}
      <VisibleText text={namespace} />
    </span>
  );

const podTitle = (pod: ProblemPod) => `${visibleTitle(pod.namespace)}/${visibleTitle(pod.name)}`;

export function AttentionPill({ problems, pods, syncing, onAsk, canAsk, namespace }: AttentionPillProps) {
  const [open, setOpen] = useState(false);
  const [asked, setAsked] = useState(false);
  const total = problems.count;
  const Chevron = open ? ChevronUp : ChevronDown;

  const label = (
    <>
      {pods.failing > 0 && (
        <span className="flex items-center gap-1.5">
          <Dot tone="error" />
          {pods.failing} failing
        </span>
      )}
      {pods.pending > 0 && (
        <span className="flex items-center gap-1.5">
          <Dot tone="attention" />
          {pods.pending} pending
        </span>
      )}
    </>
  );

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        if (next) setAsked(false);
        setOpen(next);
      }}
    >
      <PopoverTrigger
        className={cn(
          'mx-auto flex items-center gap-2.5 rounded-full border border-border py-1 pr-2 pl-2.5 text-xs/4.5 hover:bg-muted',
          open ? 'bg-muted' : 'bg-background',
        )}
      >
        {label}
        {inScope(namespace)}
        <Chevron aria-hidden className="-ml-1 size-3.5 text-muted-foreground" />
      </PopoverTrigger>
      {/* Below the pill, flipping above where the window has no room for it. An Ask moves focus to
          the draft, so the popup it closes returns none. */}
      <PopoverContent
        side="bottom"
        sideOffset={6}
        finalFocus={asked ? false : undefined}
        className="flex w-100 flex-col gap-0 p-1 text-xs/4.5"
      >
        <div className="flex items-center justify-between px-2 py-1 text-muted-foreground">
          Ask about a pod
          <Link
            to="/dashboard"
            search={(prev) => ({ ...prev, resource: 'overview' })}
            className="hover:text-foreground hover:underline"
          >
            Open Overview
          </Link>
        </div>
        {/* As on the Overview page: until the cache catches up, no count is final. */}
        {syncing && <p className="px-2 pb-1 text-muted-foreground">Still syncing — counts may be incomplete.</p>}
        <ul className="flex flex-col">
          {problems.rows.map((pod) => (
            <li key={pod.uid}>
              <button
                type="button"
                // Two namespaces can each hold a pod of one name.
                aria-label={`Ask about ${podTitle(pod)}`}
                className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left enabled:hover:bg-muted disabled:opacity-50"
                disabled={!canAsk}
                onClick={() => {
                  setAsked(true);
                  setOpen(false);
                  onAsk(pod);
                }}
              >
                <Dot tone={VERDICT_TONE[pod.status.verdict]} />
                {/* Under every namespace, two rows can name pods of one name. */}
                <span className="min-w-0 flex-1 truncate font-mono text-foreground" title={podTitle(pod)}>
                  {namespace === undefined && (
                    <span className="text-muted-foreground">
                      <VisibleText text={pod.namespace} />/
                    </span>
                  )}
                  <VisibleText text={pod.name} />
                </span>
                {/* Cluster text, so bounded: the name keeps its room. */}
                <span
                  className="max-w-32 shrink-0 truncate text-muted-foreground"
                  title={visibleTitle(pod.status.label)}
                >
                  <VisibleText text={pod.status.label} />
                </span>
              </button>
            </li>
          ))}
        </ul>
        {total > problems.rows.length && (
          <div className="mt-1 border-t border-border pt-1">
            <Link
              to="/dashboard"
              search={(prev) => ({ ...prev, resource: 'pods' })}
              className="flex items-center justify-between rounded-md px-2 py-1.5 text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              Open Pods
              <ChevronRight aria-hidden className="size-3.5" />
            </Link>
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}
