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

// The source filter: the containers of a view by source and pod, and the node facets, each a
// checkbox. It draws as a sidebar beside the lines in a wide viewer and as a popover under its
// toggle in a narrow one, with one body. Every name and value is cluster text, drawn through
// `VisibleText`; a container's dot colour is inline.
import { Button } from '@kubetail/ui/elements/button';
import { Checkbox } from '@kubetail/ui/elements/checkbox';
import { Label } from '@kubetail/ui/elements/label';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { cn } from '@kubetail/ui/lib/utils';
import { ChevronDown, PanelLeft } from 'lucide-react';
import { useCallback, useRef, useState } from 'react';
import type { ReactNode } from 'react';

import { ResizeHandle } from '@/components/primitives/resize-handle';
import { VisibleText } from '@/components/primitives/visible-text';
import {
  FACETS,
  chosen,
  facetValues,
  groupsOf,
  streamId,
  toggled,
  type ScopeStream,
  type ViewFilter,
} from '@/lib/log-source-filter';
import type { LogsViewAction } from '@/lib/logs-view';
import { usePersistedWidth } from '@/lib/persisted-width';

import { dotColor } from './columns';

export type SourceFilterProps = {
  layout: 'sidebar' | 'popover';
  /** The scope's containers, null until the first whole list. */
  streams: ScopeStream[] | null;
  /** The containers drawn: `streams` and any checked one that left them. */
  listed: ScopeStream[];
  sources: LogsViewAction['sources'];
  /** The user's filters. */
  filters: ViewFilter[];
  onFiltersChange: (filters: ViewFilter[]) => void;
};

function Row({
  label,
  checked,
  onChange,
  className,
  children,
}: {
  label: ReactNode;
  checked: boolean;
  onChange: (on: boolean) => void;
  className?: string;
  children?: ReactNode;
}) {
  return (
    <Label className={cn('flex h-5 min-w-0 items-center gap-2 font-normal', className)}>
      <Checkbox checked={checked} onCheckedChange={(on) => onChange(on)} />
      <span className="flex min-w-0 flex-1 items-center gap-2">{label}</span>
      {children}
    </Label>
  );
}

function Section({ label, count, children }: { label: string; count: number; children: ReactNode }) {
  const [open, setOpen] = useState(true);
  return (
    <section className="flex flex-col gap-2 border-t pt-2">
      <button
        type="button"
        aria-expanded={open}
        className="flex h-5 items-center gap-1 text-xs font-medium text-muted-foreground"
        onClick={() => setOpen(!open)}
      >
        <ChevronDown aria-hidden className={cn('size-3.5 transition-transform', !open && '-rotate-90')} />
        <span className="flex-1 text-left">{label}</span>
        <span>{count}</span>
      </button>
      {open && children}
    </section>
  );
}

const SIDEBAR_WIDTH = { min: 200, max: 480, initial: 240 };
// The lines keep at least this much beside the sidebar.
const LINES_MIN_PX = 400;

// The sidebar's frame: its stored width, and the handle on its right edge that drags it.
function Sidebar({ children }: { children: ReactNode }) {
  const [width, setWidth] = usePersistedWidth('log-viewer-filter-sidebar-width', SIDEBAR_WIDTH);
  const ref = useRef<HTMLDivElement>(null);
  const bounds = useCallback(() => {
    const max = Math.min(SIDEBAR_WIDTH.max, ref.current!.parentElement!.clientWidth - LINES_MIN_PX);
    return { min: Math.min(SIDEBAR_WIDTH.min, max), max };
  }, []);
  return (
    <div
      ref={ref}
      data-testid="source-filter-sidebar"
      className="relative flex min-h-0 shrink-0 flex-col border-r border-sidebar-border bg-sidebar"
      style={{ width, maxWidth: `calc(100% - ${LINES_MIN_PX}px)` }}
    >
      <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-3 pt-2 pb-3">{children}</div>
      <ResizeHandle edge="right" label="Resize filter" bounds={bounds} onResize={setWidth} />
    </div>
  );
}

export function SourceFilter({ layout, ...props }: SourceFilterProps) {
  return layout === 'sidebar' ? (
    <Sidebar>
      <Filter {...props} />
    </Sidebar>
  ) : (
    <Filter {...props} />
  );
}

function Filter({ streams, listed, sources, filters, onFiltersChange }: Omit<SourceFilterProps, 'layout'>) {
  const checkedStreams = chosen(filters, 'Stream');
  const setStreams = (ids: string[], on: boolean) => onFiltersChange(toggled(filters, 'Stream', ids, on));
  return (
    <div data-testid="source-filter" className="flex flex-col gap-2 text-sm">
      <div className="flex h-6 items-center justify-between">
        <p className="text-sm font-medium">Filter</p>
        <Button
          variant="link"
          size="sm"
          className="h-auto p-0 text-xs text-muted-foreground"
          disabled={filters.length === 0}
          onClick={() => onFiltersChange([])}
        >
          Clear
        </Button>
      </div>
      {streams === null ? (
        <p className="text-xs text-muted-foreground">Loading…</p>
      ) : (
        <>
          <Section label="Pods and containers" count={listed.length}>
            {groupsOf(listed).map(({ source, pods }) => {
              const ids = pods.flatMap((pod) => pod.streams.map(streamId));
              const of = sources[source];
              return (
                <div key={source} className="flex flex-col gap-2">
                  <Row
                    label={
                      <span className="truncate font-medium">
                        {of && (
                          <>
                            {of.kind} <VisibleText text={of.name} />
                          </>
                        )}
                      </span>
                    }
                    checked={ids.every((id) => checkedStreams.includes(id))}
                    onChange={(on) => setStreams(ids, on)}
                  />
                  {pods.map((pod) => (
                    <div key={`${pod.namespace}/${pod.podName}`} className="flex flex-col gap-2 pl-6">
                      <p className="truncate text-xs text-muted-foreground">
                        <VisibleText text={pod.podName} />
                      </p>
                      {pod.streams.map((stream) => {
                        const id = streamId(stream);
                        return (
                          <Row
                            key={id}
                            className="pl-6"
                            label={
                              <>
                                <span
                                  aria-hidden
                                  data-testid="source-filter-dot"
                                  className="size-2 shrink-0 rounded-full"
                                  style={{
                                    backgroundColor: dotColor(stream.namespace, stream.podName, stream.containerName),
                                  }}
                                />
                                <span className="truncate">
                                  <VisibleText text={stream.containerName} />
                                </span>
                              </>
                            }
                            checked={checkedStreams.includes(id)}
                            onChange={(on) => setStreams([id], on)}
                          />
                        );
                      })}
                    </div>
                  ))}
                </div>
              );
            })}
          </Section>
          {FACETS.map(({ field, label }) => {
            const values = facetValues(streams, field);
            if (values.length === 0) return null;
            const checked = chosen(filters, field);
            return (
              <Section key={field} label={label} count={values.length}>
                {values.map(({ value, count }) => (
                  <Row
                    key={value}
                    label={
                      <span className="truncate">
                        <VisibleText text={value} />
                      </span>
                    }
                    checked={checked.includes(value)}
                    onChange={(on) => onFiltersChange(toggled(filters, field, [value], on))}
                  >
                    <span className="text-xs text-muted-foreground">{count}</span>
                  </Row>
                ))}
              </Section>
            );
          })}
        </>
      )}
    </div>
  );
}

export type SourceFilterToggleProps = {
  /** Whether its panel is open. */
  open: boolean;
  /** Whether a box is checked. */
  active: boolean;
  className?: string;
} & (
  | { layout: 'sidebar'; onToggle: () => void }
  | { layout: 'popover'; onOpenChange: (open: boolean) => void; panel: ReactNode }
);

/** Opens the filter: the sidebar in a wide viewer, else a popover below it. */
export function SourceFilterToggle(props: SourceFilterToggleProps) {
  const { open, active, className } = props;
  const icon = (
    <>
      <PanelLeft aria-hidden />
      {active && (
        <span data-testid="source-filter-active" className="absolute top-1 right-1 size-1.5 rounded-full bg-primary" />
      )}
    </>
  );
  const look = {
    variant: open ? ('secondary' as const) : ('ghost' as const),
    size: 'icon-sm' as const,
    className: cn('relative', className),
    'aria-label': 'Filter',
  };
  if (props.layout === 'sidebar') {
    return (
      <Button {...look} aria-pressed={open} onClick={props.onToggle}>
        {icon}
      </Button>
    );
  }
  return (
    <Popover open={open} onOpenChange={props.onOpenChange}>
      <PopoverTrigger render={<Button {...look} />}>{icon}</PopoverTrigger>
      {/* The window never scrolls, so the popover scrolls on its own. */}
      <PopoverContent align="start" className="max-h-(--available-height) w-66 overflow-y-auto px-4 py-3">
        {props.panel}
      </PopoverContent>
    </Popover>
  );
}
