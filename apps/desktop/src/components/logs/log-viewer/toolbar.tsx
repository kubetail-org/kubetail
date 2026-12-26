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

// The log viewer's controls: the source filter's toggle, set off by a rule, jump to a time, to the start or to the end,
// pause and play, a grep box, and a View popover for the columns, their order, how times are written, and wrap. The pin has no button: scrolling pins and unpins.
// The `panel` layout is a row of its own, whose grep box gives up width in a narrow one so
// every control stays in reach; the `bar` layout is portaled into a log window's
// three-column bar: the playback controls in the first column, the grep box and View at the
// end of the last.
import { Button } from '@kubetail/ui/elements/button';
import { Checkbox } from '@kubetail/ui/elements/checkbox';
import { Label } from '@kubetail/ui/elements/label';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { Separator } from '@kubetail/ui/elements/separator';
import { cn } from '@kubetail/ui/lib/utils';
import { Columns3, Pause, Play, Search, SkipBack, SkipForward } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import type { ChangeEvent, ComponentProps, KeyboardEvent, ReactNode } from 'react';

import { ColumnList } from '@/components/primitives/column-list';
import { Input } from '@/components/primitives/text-entry';
import { APP_BAR_HOVER_CLASS } from '@/lib/control-style';
import { isMacOS } from '@/lib/platform';
import { runsAsGrep, smartCaseGrep, smartCaseText } from '@/lib/smart-case';
import type { TimestampChoicesControl } from '@/lib/timestamp-settings';
import { visibleSegments, visibleTitle } from '@/lib/visible-text';

import type { ColumnChoices, PickableColumn } from './columns';
import { JumpToTime } from './jump-to-time';
import { TimestampOptions } from './timestamp-options';

export type LogViewerToolbarProps = {
  /** `panel` by default. */
  layout?: 'panel' | 'bar';
  loading: boolean;
  paused: boolean;
  columnChoices: ColumnChoices;
  timestamps: TimestampChoicesControl;
  wrap: boolean;
  /** The grep in effect; it seeds the box, as its smart-case text. */
  grep: string;
  /** The id of the line that says why the last grep was refused, while the caller draws one. */
  grepErrorId?: string;
  onJumpTo: (at: string) => void;
  onStart: () => void;
  onEnd: () => void;
  onPausedChange: (paused: boolean) => void;
  onColumnChoicesChange: (choices: ColumnChoices) => void;
  onWrapChange: (wrap: boolean) => void;
  /** The grep the box's text submits on Enter; empty clears the grep. */
  onGrepChange: (grep: string) => void;
  /** The source filter's toggle, first, drawn with the class the toolbar's buttons take. */
  filterToggle?: (className: string) => ReactNode;
  /** The caller's own control, after View. */
  end?: ReactNode;
};

// Both layouts sit on the app bar's tint, which the library's hover fill is close to, so their
// buttons are washed as the app bar's are. The log window's are round too.
const BAR_BUTTON_CLASS = cn('rounded-full', APP_BAR_HOVER_CLASS);

const hasInvisible = (text: string) => visibleSegments(text).some((segment) => segment.spelled);

// The draft stays as typed after a refusal, so the user can fix it. The box is smart-case, so
// its text is not the grep: `lib/smart-case` turns one into the other. In the bar the box is a
// rounded search field (`BarSearch`).
function GrepBox({
  layout,
  grep,
  errorId,
  onSubmit,
}: {
  layout: 'panel' | 'bar';
  grep: string;
  errorId: string | undefined;
  onSubmit: (grep: string) => void;
}) {
  const [draft, setDraft] = useState(() => smartCaseText(grep));
  const invalid = errorId !== undefined;
  // Text that runs as the grep in effect submits that grep, so Enter on `(?-i)panic` over
  // `panic` starts no new search.
  const submit = () => onSubmit(runsAsGrep(draft, grep) ? grep : smartCaseGrep(draft));
  const input = {
    'aria-label': 'Search',
    'aria-invalid': invalid,
    'aria-describedby': errorId,
    // The box cannot show an invisible character, so the tooltip spells the grep in effect.
    title: hasInvisible(grep)
      ? `Searching for /${visibleTitle(grep)}/`
      : 'Ignores case unless the text has a capital letter',
    value: draft,
    onChange: (ev: ChangeEvent<HTMLInputElement>) => setDraft(ev.target.value),
    onKeyDown: (ev: KeyboardEvent<HTMLInputElement>) => ev.key === 'Enter' && !ev.nativeEvent.isComposing && submit(),
  };
  if (layout === 'bar') {
    return <BarSearch input={input} holds={draft !== '' || grep !== '' || invalid} />;
  }
  return (
    <Input
      {...input}
      placeholder="Search"
      className="ml-2 h-7 w-48 min-w-0 shrink border-border bg-background font-mono text-xs placeholder:font-sans dark:bg-background"
    />
  );
}

// Folded to a magnifying glass while it holds nothing (no draft, no grep in effect, no
// refusal), so the glass alone always means the logs are unfiltered. ⌘F, Ctrl+F off macOS,
// opens and focuses it; Escape or a press away folds it while it holds nothing, Escape
// handing focus to the glass, since the box it was in is gone. A press on
// the title bar starts a window drag, which takes no focus, so the box never blurs: the
// press itself folds it. The bar is one per window, so both listen on the window.
function BarSearch({ input, holds }: { input: ComponentProps<'input'>; holds: boolean }) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLInputElement | null>(null);
  const focusOnMount = useRef(false);
  const focusGlass = useRef(false);

  useEffect(() => {
    const onKeyDown = (ev: globalThis.KeyboardEvent) => {
      const modifier = isMacOS() ? ev.metaKey : ev.ctrlKey;
      if (ev.key.toLowerCase() !== 'f' || !modifier || ev.altKey || ev.shiftKey) return;
      ev.preventDefault();
      if (box.current) {
        box.current.focus();
      } else {
        focusOnMount.current = true;
        setOpen(true);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  useEffect(() => {
    if (!open || holds) return;
    const onPointerDown = (ev: PointerEvent) => {
      if (!box.current?.contains(ev.target as Node)) setOpen(false);
    };
    // Capture, so a press a handler stops still folds it.
    window.addEventListener('pointerdown', onPointerDown, true);
    return () => window.removeEventListener('pointerdown', onPointerDown, true);
  }, [open, holds]);

  const takeBox = (el: HTMLInputElement | null) => {
    box.current = el;
    if (el && focusOnMount.current) {
      focusOnMount.current = false;
      el.focus();
    }
  };

  if (!open && !holds) {
    return (
      <Button
        variant="ghost"
        size="icon-sm"
        className={BAR_BUTTON_CLASS}
        ref={(el: HTMLButtonElement | null) => {
          if (el && focusGlass.current) {
            focusGlass.current = false;
            el.focus();
          }
        }}
        aria-label="Search"
        aria-keyshortcuts={isMacOS() ? 'Meta+F' : 'Control+F'}
        onClick={() => {
          focusOnMount.current = true;
          setOpen(true);
        }}
      >
        <Search aria-hidden />
      </Button>
    );
  }
  return (
    // The border is the wrapper's, drawn as the playback pill's is. It grows leftward from the
    // glass's width as it appears, into the title's room.
    <div className="flex h-7.5 w-50 items-center overflow-hidden rounded-full border bg-background transition-[width] duration-150 focus-within:border-ring has-aria-invalid:border-destructive starting:w-7.5">
      <Input
        {...input}
        ref={takeBox}
        data-tauri-drag-region="false"
        placeholder="Search"
        className="size-full rounded-full border-0 bg-transparent px-3 font-mono text-xs placeholder:font-sans dark:bg-transparent"
        onBlur={() => !holds && setOpen(false)}
        onKeyDown={(ev) => {
          input.onKeyDown?.(ev);
          if (ev.key === 'Escape' && !holds) {
            focusGlass.current = true;
            setOpen(false);
          }
        }}
      />
    </div>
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
  loading,
  paused,
  columnChoices,
  timestamps,
  wrap,
  grep,
  grepErrorId,
  onJumpTo,
  onStart,
  onEnd,
  onPausedChange,
  onColumnChoicesChange,
  onWrapChange,
  onGrepChange,
  filterToggle,
  end,
}: LogViewerToolbarProps) {
  const { order, shown } = columnChoices;
  const toggle = (key: string, on: boolean) => {
    const col = key as PickableColumn;
    onColumnChoicesChange({ order, shown: on ? [...shown, col] : shown.filter((c) => c !== col) });
  };
  const reorder = (keys: string[]) => onColumnChoicesChange({ order: keys as PickableColumn[], shown });
  const bar = layout === 'bar';

  const jump = (
    <JumpToTime className={bar ? BAR_BUTTON_CLASS : APP_BAR_HOVER_CLASS} disabled={loading} onJump={onJumpTo} />
  );
  // On the playback pill's own fill the library's hover reads; it only needs the pill's shape.
  const playbackButton = bar ? 'rounded-full' : APP_BAR_HOVER_CLASS;
  const playback = (
    <>
      <Button
        variant="ghost"
        size="icon-sm"
        className={playbackButton}
        aria-label="Jump to the start"
        disabled={loading}
        onClick={onStart}
      >
        <SkipBack aria-hidden />
      </Button>
      {paused ? (
        <Button
          variant="ghost"
          size="icon-sm"
          className={playbackButton}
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
          className={playbackButton}
          aria-label="Pause"
          disabled={loading}
          onClick={() => onPausedChange(true)}
        >
          <Pause aria-hidden />
        </Button>
      )}
      <Button
        variant="ghost"
        size="icon-sm"
        className={playbackButton}
        aria-label="Jump to the end"
        disabled={loading}
        onClick={onEnd}
      >
        <SkipForward aria-hidden />
      </Button>
    </>
  );
  const grepBox = <GrepBox layout={layout} grep={grep} errorId={grepErrorId} onSubmit={onGrepChange} />;
  const view = (
    <Popover>
      <PopoverTrigger
        render={
          <Button
            variant="ghost"
            size="icon-sm"
            className={bar ? BAR_BUTTON_CLASS : cn('ml-auto', APP_BAR_HOVER_CLASS)}
            disabled={loading}
          />
        }
        aria-label="View"
      >
        <Columns3 aria-hidden />
      </PopoverTrigger>
      {/* The window never scrolls, so in a short one the popover scrolls as a whole. */}
      <PopoverContent align="end" className="flex max-h-(--available-height) w-56 flex-col gap-2 overflow-y-auto">
        <p className="text-xs font-medium text-muted-foreground">Columns</p>
        <div className="flex shrink-0 flex-col">
          <ColumnList
            columns={order.map((col) => ({ key: col, header: col, shown: shown.includes(col), hideable: true }))}
            onToggle={toggle}
            onReorder={reorder}
          />
        </div>
        <TimestampOptions {...timestamps} />
        <p className="mt-1 text-xs font-medium text-muted-foreground">Options</p>
        <Option label="Wrap" checked={wrap} onChange={onWrapChange} />
      </PopoverContent>
    </Popover>
  );

  if (bar) {
    return (
      <>
        <BarPart className="col-start-1 row-start-1">
          {filterToggle && (
            <>
              <BarPart className="ml-1">{filterToggle(BAR_BUTTON_CLASS)}</BarPart>
              <Separator data-testid="filter-separator" orientation="vertical" className="mx-1.5 h-4 self-center!" />
            </>
          )}
          {jump}
          <BarPart className="ml-1.5 h-7.5 rounded-full border bg-background px-0.5">{playback}</BarPart>
        </BarPart>
        <BarPart className="col-start-3 row-start-1 justify-self-end gap-1">
          {grepBox}
          {view}
          {end}
        </BarPart>
      </>
    );
  }
  return (
    <div className="flex shrink-0 items-center gap-1 border-b bg-app-bar px-2 py-1">
      {filterToggle && (
        <>
          {filterToggle(APP_BAR_HOVER_CLASS)}
          <Separator data-testid="filter-separator" orientation="vertical" className="mx-0.5 h-4 self-center!" />
        </>
      )}
      {jump}
      {playback}
      {grepBox}
      {view}
      {end}
    </div>
  );
}
