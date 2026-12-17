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

// The log viewer's controls: jump to a time, to the start or to the end, pause and play, a grep
// box, and a View popover for the columns and wrap. The pin has no button: scrolling pins and unpins.
// The `panel` layout is a row of its own; the `bar` layout is portaled into a log window's bar,
// which sets the parts' places by `order` around its title.
import { Button } from '@kubetail/ui/elements/button';
import { Checkbox } from '@kubetail/ui/elements/checkbox';
import { Label } from '@kubetail/ui/elements/label';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { cn } from '@kubetail/ui/lib/utils';
import { Columns3, Pause, Play, Search, SkipBack, SkipForward } from 'lucide-react';
import { useId, useState } from 'react';
import type { ChangeEvent, KeyboardEvent, ReactNode } from 'react';

import { Input } from '@/components/primitives/text-entry';
import { VisibleText } from '@/components/primitives/visible-text';

import { COLUMNS, type Column } from './columns';
import { JumpToTime } from './jump-to-time';

export type LogViewerToolbarProps = {
  /** `panel` by default. */
  layout?: 'panel' | 'bar';
  /** The id of the line that says why a grep was refused, which the caller draws in the `bar` layout. */
  grepErrorId?: string;
  loading: boolean;
  paused: boolean;
  columns: Column[];
  wrap: boolean;
  /** The grep in effect; it seeds the box. */
  grep: string;
  /** Why the last submitted grep was refused, null while none is. */
  grepError: string | null;
  onJumpTo: (at: Date) => void;
  onStart: () => void;
  onEnd: () => void;
  onPausedChange: (paused: boolean) => void;
  onColumnsChange: (columns: Column[]) => void;
  onWrapChange: (wrap: boolean) => void;
  /** The box's text on Enter; empty clears the grep. */
  onGrepChange: (grep: string) => void;
  /** The box's text as typed. */
  onGrepDraftChange?: (draft: string) => void;
};

/** The columns the user picks: every one but the message, which is always on. */
const PICKABLE = COLUMNS.filter((col) => col !== 'Message');

// The draft stays as typed after a refusal, so the user can fix it. In the bar the box is a
// rounded search field that opts out of the drag region, and the caller draws the refusal.
function GrepBox({
  layout,
  grep,
  error,
  errorId: callerErrorId,
  onSubmit,
  onDraftChange,
}: {
  layout: 'panel' | 'bar';
  grep: string;
  error: string | null;
  errorId?: string;
  onSubmit: (grep: string) => void;
  onDraftChange?: (draft: string) => void;
}) {
  const [draft, setDraft] = useState(grep);
  const ownErrorId = useId();
  const errorId = callerErrorId ?? ownErrorId;
  const invalid = error !== null;
  const input = {
    'aria-label': 'Grep',
    'aria-invalid': invalid,
    'aria-describedby': invalid ? errorId : undefined,
    value: draft,
    onChange: (ev: ChangeEvent<HTMLInputElement>) => {
      setDraft(ev.target.value);
      onDraftChange?.(ev.target.value);
    },
    onKeyDown: (ev: KeyboardEvent<HTMLInputElement>) =>
      ev.key === 'Enter' && !ev.nativeEvent.isComposing && onSubmit(draft),
  };
  if (layout === 'bar') {
    return (
      <div className="relative order-4 ml-auto flex items-center">
        <Search aria-hidden className="pointer-events-none absolute left-3 size-3.5 text-muted-foreground" />
        <Input
          {...input}
          data-tauri-drag-region="false"
          placeholder="Search"
          className="h-7 w-50 rounded-full bg-background pl-8 font-mono text-xs"
        />
      </div>
    );
  }
  return (
    <>
      <Input {...input} placeholder="Grep" className="ml-2 h-7 w-48 font-mono text-xs" />
      {invalid && (
        <p id={errorId} className="min-w-0 truncate text-xs text-destructive">
          <VisibleText text={error} />
        </p>
      )}
    </>
  );
}

function Option({ label, checked, onChange }: { label: string; checked: boolean; onChange: (on: boolean) => void }) {
  return (
    <Label className="font-normal">
      <Checkbox checked={checked} onCheckedChange={(on) => onChange(on)} />
      {label}
    </Label>
  );
}

// One of the bar layout's parts, each an item of the bar's row.
function BarPart({ className, children }: { className: string; children: ReactNode }) {
  return <div className={cn('flex shrink-0 items-center', className)}>{children}</div>;
}

export function LogViewerToolbar({
  layout = 'panel',
  grepErrorId,
  loading,
  paused,
  columns,
  wrap,
  grep,
  grepError,
  onJumpTo,
  onStart,
  onEnd,
  onPausedChange,
  onColumnsChange,
  onWrapChange,
  onGrepChange,
  onGrepDraftChange,
}: LogViewerToolbarProps) {
  const toggle = (col: Column, on: boolean) => {
    const picked = new Set(columns);
    if (on) picked.add(col);
    else picked.delete(col);
    // Column order, whatever order they were picked in.
    onColumnsChange(COLUMNS.filter((c) => picked.has(c)));
  };
  const bar = layout === 'bar';

  const jump = <JumpToTime disabled={loading} onJump={onJumpTo} />;
  const playback = (
    <>
      <Button variant="ghost" size="icon-sm" aria-label="Jump to the start" disabled={loading} onClick={onStart}>
        <SkipBack aria-hidden />
      </Button>
      {paused ? (
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label="Play"
          disabled={loading}
          onClick={() => onPausedChange(false)}
        >
          <Play aria-hidden />
        </Button>
      ) : (
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label="Pause"
          disabled={loading}
          onClick={() => onPausedChange(true)}
        >
          <Pause aria-hidden />
        </Button>
      )}
      <Button variant="ghost" size="icon-sm" aria-label="Jump to the end" disabled={loading} onClick={onEnd}>
        <SkipForward aria-hidden />
      </Button>
    </>
  );
  const grepBox = (
    <GrepBox
      layout={layout}
      grep={grep}
      error={grepError}
      errorId={grepErrorId}
      onSubmit={onGrepChange}
      onDraftChange={onGrepDraftChange}
    />
  );
  const view = (
    <Popover>
      <PopoverTrigger
        render={<Button variant="ghost" size="icon-sm" className={bar ? undefined : 'ml-auto'} disabled={loading} />}
        aria-label="View"
      >
        <Columns3 aria-hidden />
      </PopoverTrigger>
      <PopoverContent align="end" className="flex w-auto flex-col gap-2">
        <p className="text-xs font-medium text-muted-foreground">Columns</p>
        {PICKABLE.map((col) => (
          <Option key={col} label={col} checked={columns.includes(col)} onChange={(on) => toggle(col, on)} />
        ))}
        <p className="mt-1 text-xs font-medium text-muted-foreground">Options</p>
        <Option label="Wrap" checked={wrap} onChange={onWrapChange} />
      </PopoverContent>
    </Popover>
  );

  if (bar) {
    return (
      <>
        <BarPart className="order-1">{jump}</BarPart>
        <BarPart className="order-2 ml-1.5 h-7.5 rounded-full border bg-background px-0.5">{playback}</BarPart>
        {grepBox}
        <BarPart className="order-5 ml-1">{view}</BarPart>
      </>
    );
  }
  return (
    <div className="flex shrink-0 items-center gap-1 border-b px-2 py-1">
      {jump}
      {playback}
      {grepBox}
      {view}
    </div>
  );
}
