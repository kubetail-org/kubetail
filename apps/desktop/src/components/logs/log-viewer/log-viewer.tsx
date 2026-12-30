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

// The log viewer: the library's core behind a view's props. It builds the view's client
// once per mount (the caller keys it on the call's id, so a new call is a fresh landing
// and a re-render of the same call moves nothing) and again for each grep the toolbar
// submits and each filter the user checks, lands at `openAt`, starts pinned as `pinToEnd`
// says, draws each line as a row,
// and writes what is on screen and what is selected into `viewport` for whoever pulls it.
// Given a `toolbarSlot`, it portals its toolbar into that element, a log window's bar.
// Told not to take the wheel, it covers its lines, so the page around it scrolls instead.
import { Button } from '@kubetail/ui/elements/button';
import { Spinner } from '@kubetail/ui/elements/spinner';
import { cn } from '@kubetail/ui/lib/utils';
import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { useClient } from 'urql';

import { VisibleText } from '@/components/primitives/visible-text';
import {
  type ViewFilter,
  keeps,
  summaryOf,
  useListedStreams,
  useLogsStreamCollectionWatch,
  useWideEnough,
} from '@/lib/log-source-filter';
import {
  type Client,
  type CoreHandle,
  type CoreRow,
  type CoreRows,
  type CoreState,
  type Edge,
  type EdgeState,
  type LogLine,
  LogViewerCore,
  createCoreStore,
  useCoreFields,
} from '@/lib/log-viewer';
import { EMPTY_LOG_VIEWPORT, type LogViewportHandle } from '@/lib/log-viewport';
import { createLogsClient } from '@/lib/logs-client';
import type { LogsViewAction } from '@/lib/logs-view';
import { usePersistedFlag } from '@/lib/persisted-flag';
import { type TimestampChoices, TimestampStyleProvider, useTimestampChoices } from '@/lib/timestamp-settings';

import { type Column, useLogViewerColumns, visibleColumns } from './columns';
import { ExcludedWarning } from './excluded-warning';
import { LogViewerHeader } from './header';
import { LinesCover } from './lines-cover';
import { useMessageWidth } from './message-width';
import { LOG_ROW_H, LOG_ROW_PX, LogViewerRow, estimateRowHeight, gridTemplate } from './row';
import { hasMultipleSelectedCells, useSelection } from './selection';
import { SourceFilter, SourceFilterToggle } from './source-filter';
import { LogViewerToolbar } from './toolbar';
import { useMeasureWidths, type WidthKey } from './widths';

export type LogViewerProps = {
  /** The view's cluster, which the client reads. */
  clusterId: string;
  query: LogsViewAction;
  /** Where the viewer lands on mount. */
  openAt: LogsViewAction['anchor'];
  /** Whether it starts pinned to the end. */
  pinToEnd: boolean;
  viewport: LogViewportHandle;
  /** Called with each grep the toolbar submits and Local-Server accepts. */
  onGrepApplied?: (grep: string) => void;
  /** The user's filters to start with, over the action's own. */
  filters?: ViewFilter[];
  /** Called with the user's filters each time the viewer applies them. */
  onFiltersApplied?: (filters: ViewFilter[]) => void;
  /** Called with how many containers the user's filters keep, out of all; null while they keep every one. */
  onFilterSummary?: (summary: FilterSummary | null) => void;
  /** The timestamp settings chosen for this view, over the saved ones. */
  timestampChoices: TimestampChoices;
  onTimestampChoicesChange: (choices: TimestampChoices) => void;
  /**
   * Where the toolbar goes in the `bar` layout, null until it is mounted. Without it the
   * toolbar draws as a row over the lines.
   */
  toolbarSlot?: HTMLElement | null;
  /** The caller's own control, at the toolbar's end. */
  toolbarEnd?: ReactNode;
  /**
   * For a viewer in a page that scrolls: whether a wheel over the lines is theirs, both ends
   * included, or the page's. Left out, nothing around the viewer scrolls.
   */
  takesWheel?: boolean;
  /** Called with the feed whenever it changes. */
  onFeed?: (feed: LogFeed) => void;
};

/**
 * Whether new lines arrive: `loading` while a landing is in flight, `failed` once one has failed,
 * `live` while following, `paused` while not (paused, or scrolled off the end), `ended` once the
 * follow has ended. `notices` counts what the viewer draws over its lines.
 */
export type LogFeed = {
  state: 'loading' | 'failed' | 'live' | 'paused' | 'ended';
  notices: number;
};

export type FilterSummary = { shown: number; total: number };

// Only a landing at the end follows, so one in flight is neither live nor paused yet.
function feedState({
  ended,
  failed,
  following,
  loading,
}: Pick<CoreState, 'ended' | 'failed' | 'following' | 'loading'>): LogFeed['state'] {
  if (ended !== null) return 'ended';
  if (loading) return 'loading';
  if (failed) return 'failed';
  return following ? 'live' : 'paused';
}

const measureHeight = (el: Element) => el.getBoundingClientRect().height;

const PAGE_FAILED = 'Could not load more lines.';

const errorText = (error: unknown) => (error instanceof Error ? error.message : String(error));

// The client as the core sees it, recording the last failure for the viewer to draw: the
// core never says what failed, and nothing reports a success. `errorReportExchange` has
// already reported the operation's error. A follow's error is passed on, so the core still
// unpins.
function watchClient(client: Client, record: (error: string | null) => void): Client {
  return {
    fetch: (query) =>
      client.fetch(query).then(
        (page) => {
          record(null);
          return page;
        },
        (error: unknown) => {
          record(PAGE_FAILED);
          throw error;
        },
      ),
    tail: (cursor, seen, excluded, onFrame, onFailed) => {
      try {
        const stop = client.tail(cursor, seen, excluded, onFrame, (error) => {
          record(errorText(error));
          onFailed(error);
        });
        record(null);
        return stop;
      } catch (error) {
        record(errorText(error));
        throw error;
      }
    },
  };
}

// Drawn at the top of the sizer while the before edge has more, and at its foot while the
// after edge does, each the height the core leaves for it. The core pages again only on the
// user's next scroll, so after an empty page — a read that spent its budget — the button
// reads on by hand.
function EdgeRow({ edge, state, loadMore }: { edge: Edge; state: EdgeState; loadMore: (edge: Edge) => void }) {
  let body = null;
  if (state.loading) {
    body = 'Loading…';
  } else if (state.empty) {
    body = (
      <>
        No more in the last read
        <Button variant="link" size="sm" className="h-auto p-0 text-xs" onClick={() => loadMore(edge)}>
          Keep looking
        </Button>
      </>
    );
  }
  return (
    <div
      className={cn(
        LOG_ROW_H,
        'absolute left-0 flex items-center gap-2 text-muted-foreground',
        edge === 'before' ? 'top-0' : 'bottom-0',
      )}
    >
      {body}
    </div>
  );
}

// Over the header and the rows while a landing is in flight (kubetail's `LoadingOverlay`).
function LoadingOverlay() {
  return (
    <div className="absolute inset-0 z-50 flex items-center justify-center bg-muted opacity-85">
      <div className="flex items-center space-x-4 rounded-md border bg-background p-3">
        <div>Loading</div>
        <Spinner size="xs" />
      </div>
    </div>
  );
}

type SelectionBand = { top: number; height: number };

// Kubetail's: one band per run of selected rows on screen, painted behind them, so
// neighbouring rows leave no seam between their fills.
function computeSelectionBands(rows: CoreRow[], selectedKeys: Set<number>): SelectionBand[] {
  const bands: SelectionBand[] = [];
  let start: CoreRow | null = null;
  let end: CoreRow | null = null;
  const flush = () => {
    if (start && end) bands.push({ top: start.start, height: end.start + end.size - start.start });
    start = null;
    end = null;
  };
  rows.forEach((row) => {
    if (!selectedKeys.has(row.key)) {
      flush();
      return;
    }
    const adjacent = end !== null && row.key === end.key + 1 && Math.abs(row.start - (end.start + end.size)) < 0.5;
    if (adjacent) {
      end = row;
    } else {
      flush();
      start = row;
      end = row;
    }
  });
  flush();
  return bands;
}

type RowsProps = {
  rows: CoreRows;
  columns: Column[];
  gridTemplate: string;
  widths: ReturnType<typeof useMeasureWidths>;
  wrap: boolean;
  scroller: HTMLDivElement | null;
  onSelectionChange: (lines: LogLine[]) => void;
  onRetry: () => void;
  /** Takes the rows drawn, after each commit. */
  onDrawn: (rows: CoreRow[]) => void;
};

// Drawn by the core's render function under the landing's key, so a landing — whose keys
// start again at 0 — mounts a fresh selection.
function Rows({
  rows,
  columns,
  gridTemplate: template,
  widths,
  wrap,
  scroller,
  onSelectionChange,
  onRetry,
  onDrawn,
}: RowsProps) {
  useLayoutEffect(() => onDrawn(rows.rows));
  const {
    selectedKeys,
    selectionTopKeys,
    selectionBottomKeys,
    selectedCells,
    anchorCell,
    handleRowMouseDown,
    handleCellMouseDown,
  } = useSelection(rows, scroller, columns, onSelectionChange);
  const isMultiCellSelection = hasMultipleSelectedCells(selectedCells);

  // While loading, the overlay over the header and the rows says so.
  let status = null;
  if (rows.failed) {
    status = (
      <>
        <p>Could not load lines.</p>
        <Button variant="outline" size="sm" onClick={onRetry}>
          Try again
        </Button>
      </>
    );
  } else if (!rows.loading && rows.count === 0) {
    status = <p>No lines.</p>;
  }
  return (
    <div
      className="relative"
      style={{ height: rows.totalSize, minWidth: wrap ? undefined : widths.rowWidth || '100%' }}
    >
      {status && (
        <div className="absolute inset-x-0 top-0 flex flex-col items-center gap-2 p-4 text-sm text-muted-foreground">
          {status}
        </div>
      )}
      {rows.before.more && <EdgeRow edge="before" state={rows.before} loadMore={rows.loadMore} />}
      {computeSelectionBands(rows.rows, selectedKeys).map((band) => (
        <div
          key={band.top}
          aria-hidden
          data-selection-band
          className="pointer-events-none absolute inset-x-0"
          style={{ top: band.top, height: band.height, backgroundColor: 'var(--selection-band)' }}
        />
      ))}
      {rows.rows.map((row) => (
        <LogViewerRow
          key={row.key}
          line={row.line}
          rowKey={row.key}
          columns={columns}
          gridTemplate={template}
          widths={widths.widths}
          rowWidth={widths.rowWidth}
          wrap={wrap}
          top={row.start}
          index={row.index}
          measureCell={widths.measureCell}
          measureRow={widths.measureRow}
          measureElement={wrap ? rows.measureElement : undefined}
          selected={selectedKeys.has(row.key)}
          selectionTop={selectionTopKeys.has(row.key)}
          selectionBottom={selectionBottomKeys.has(row.key)}
          selectedCellCols={selectedCells.get(row.key)}
          // A hole's notice parts a row's cells from the row above, so a ring does not join across it.
          selectedCellColsAbove={row.line.gap ? undefined : selectedCells.get(row.key - 1)}
          selectedCellColsBelow={rows.lineOfKey(row.key + 1)?.gap ? undefined : selectedCells.get(row.key + 1)}
          anchorCol={isMultiCellSelection && anchorCell?.rowKey === row.key ? anchorCell.col : undefined}
          onRowMouseDown={handleRowMouseDown}
          onCellMouseDown={handleCellMouseDown}
        />
      ))}
      {rows.after.more && <EdgeRow edge="after" state={rows.after} loadMore={rows.loadMore} />}
    </div>
  );
}

type Still = { rows: CoreRow[]; top: number; left: number };

// The last landing's rows where they stood, drawn under the loading overlay while a filter's
// landing reads, so the view does not blank.
function StillRows({
  still,
  columns,
  gridTemplate: template,
  widths,
  wrap,
}: { still: Still } & Pick<RowsProps, 'columns' | 'gridTemplate' | 'widths' | 'wrap'>) {
  return (
    <div
      aria-hidden
      data-testid="log-still"
      className="pointer-events-none absolute inset-0 overflow-hidden bg-background font-mono text-xs/6"
    >
      <div className="relative" style={{ transform: `translate(${-still.left}px, ${-still.top}px)` }}>
        {still.rows.map((row) => (
          <LogViewerRow
            key={row.key}
            line={row.line}
            rowKey={row.key}
            columns={columns}
            gridTemplate={template}
            widths={widths.widths}
            rowWidth={widths.rowWidth}
            wrap={wrap}
            top={row.start}
          />
        ))}
      </div>
    </div>
  );
}

/** What the viewer draws from the core's state; the visible range is the viewport's alone. */
const VIEWER_FIELDS = ['loading', 'failed', 'ended', 'notices', 'excluded', 'following'] as const;

// A new timestamp style draws this column anew, narrower or wider.
const TIMESTAMP_COLUMN: WidthKey[] = ['Timestamp'];

export function LogViewer({
  clusterId,
  query,
  openAt,
  pinToEnd,
  viewport,
  onGrepApplied,
  filters,
  onFiltersApplied,
  onFilterSummary,
  timestampChoices,
  onTimestampChoicesChange,
  toolbarSlot,
  toolbarEnd,
  takesWheel,
  onFeed,
}: LogViewerProps) {
  // Built once per mount, and again per accepted grep and applied filter; it opens nothing
  // until the core asks.
  const urql = useClient();
  const [error, setError] = useState<string | null>(null);
  // The action's own filters stay applied, and the user's are checked over them. The client
  // reads the two together, the action's first.
  const [base] = useState(() => query.filters.map(({ field, values }) => ({ field, values })));
  const [userFilters, setUserFilters] = useState<ViewFilter[]>(() => filters ?? []);
  const [applied] = useState(() => [...base, ...userFilters]);
  const filtersNow = useRef(applied);
  const userNow = useRef(userFilters);
  const [client, setClient] = useState(() =>
    watchClient(createLogsClient(urql, clusterId, { ...query, filters: applied }), setError),
  );

  const [store] = useState(createCoreStore);
  const state = useCoreFields(store, VIEWER_FIELDS);
  const core = useRef<CoreHandle>(null);

  const [columnChoices, setColumnChoices] = useLogViewerColumns();
  const columns = useMemo(() => visibleColumns(columnChoices), [columnChoices]);
  const template = useMemo(() => gridTemplate(columns), [columns]);
  const { style: timestampStyle, ...timestamps } = useTimestampChoices(timestampChoices, onTimestampChoicesChange);
  const widths = useMeasureWidths(timestampStyle, TIMESTAMP_COLUMN);
  const [wrap, persistWrap] = usePersistedFlag('log-viewer-wrap', false);
  // Chrome like the pin: a new view starts playing, which the mount's key gives for free.
  const [paused, setPaused] = useState(false);
  // Each landing mounts its own scroller; the header and the message width follow whichever is mounted.
  const [scroller, setScroller] = useState<HTMLDivElement | null>(null);

  const messageWidth = useMessageWidth(scroller, widths.widths, columns, wrap);
  const wrapped = useCallback((line: LogLine) => estimateRowHeight(line, messageWidth), [messageWidth]);
  // Flipping wrap changes every row's height. The core measures again in the same commit,
  // holding the reader's row as it was before the flip.
  const setWrap = (on: boolean) => {
    persistWrap(on);
    core.current?.measure();
  };

  // `overscroll-contain` keeps a wheel at either end of the lines from scrolling the page, but
  // not one over lines too few to scroll, which some engines hand on.
  useEffect(() => {
    if (!scroller || !takesWheel) return undefined;
    const onWheel = (ev: WheelEvent) => {
      if (scroller.scrollHeight <= scroller.clientHeight && ev.deltaX === 0 && !ev.ctrlKey) ev.preventDefault();
    };
    scroller.addEventListener('wheel', onWheel, { passive: false });
    return () => scroller.removeEventListener('wheel', onWheel);
  }, [scroller, takesWheel]);

  // The range moves with the store, the selection with the rows, and the pause and the
  // grep with the toolbar; each write carries all four.
  const selection = useRef<LogLine[]>([]);
  const pausedNow = useRef(false);
  const grepNow = useRef(query.grep);
  const writeViewport = useCallback(() => {
    const { range, atEnd, pinnedToEnd, visible } = store.getSnapshot();
    viewport.set({
      range,
      atEnd,
      pinnedToEnd,
      paused: pausedNow.current,
      visible,
      grep: grepNow.current,
      filters: filtersNow.current,
      selection: selection.current,
      selectedCount: selection.current.length,
    });
  }, [store, viewport]);
  const onPausedChange = (next: boolean) => {
    setPaused(next);
    pausedNow.current = next;
    writeViewport();
  };
  const onSelectionChange = useCallback(
    (lines: LogLine[]) => {
      selection.current = lines;
      writeViewport();
    },
    [writeViewport],
  );

  // The grep in effect. A submitted one takes over only once Local-Server accepts it, so a
  // refused pattern leaves the last good view in place. Submissions can overlap; the latest
  // alone counts.
  const [grep, setGrep] = useState(query.grep);
  const [grepError, setGrepError] = useState<string | null>(null);
  const submissions = useRef(0);
  const onGrepChange = (next: string) => {
    submissions.current += 1;
    // The grep in effect needs no read and no landing; submitting it drops a pending one.
    if (next === grep) {
      setGrepError(null);
      return;
    }
    const mine = submissions.current;
    const over = filtersNow.current;
    const candidate = createLogsClient(urql, clusterId, { ...query, grep: next, filters: over });
    // Local-Server compiles a grep before it reads, so a one-line read says whether it holds.
    candidate.fetch({ kind: 'Last', limit: 1 }).then(
      () => {
        if (mine !== submissions.current) return;
        setGrep(next);
        setGrepError(null);
        // Filters applied while the grep was checked read with it.
        const now = filtersNow.current;
        setClient(
          watchClient(
            now === over ? candidate : createLogsClient(urql, clusterId, { ...query, grep: next, filters: now }),
            setError,
          ),
        );
        onGrepApplied?.(next);
        grepNow.current = next;
        landHere();
      },
      (refused: unknown) => {
        if (mine === submissions.current) setGrepError(errorText(refused));
      },
    );
  };

  // The landing writes the viewport as it publishes, so no write pairs the old lines with a new
  // client's grep or filters. It mounts a fresh selection. The new client lands as the last
  // landing did; this jumps to where the user is now instead.
  const landHere = () => {
    selection.current = [];
    const { firstVisible, pinnedToEnd } = store.getSnapshot();
    if (pinnedToEnd) core.current?.jumpTo({ kind: 'Tail', at: null });
    else if (firstVisible !== null) core.current?.jumpTo({ kind: 'At', at: firstVisible });
  };

  // Reload keeps the user's place, or lands as the mount did while no line shows.
  const reload = () => {
    const { firstVisible, pinnedToEnd } = store.getSnapshot();
    if (pinnedToEnd || firstVisible !== null) landHere();
    else core.current?.retry();
  };

  // What the scope reads, for the filter: only what the action's own filters keep is offered.
  const streams = useLogsStreamCollectionWatch(clusterId, query);
  const offered = useMemo(() => streams && streams.filter((stream) => keeps(stream, base)), [streams, base]);
  const listed = useListedStreams(offered, userFilters);
  const summary = summaryOf(offered, userFilters);
  const shown = summary?.shown;
  const total = summary?.total;
  useEffect(
    () => onFilterSummary?.(shown === undefined || total === undefined ? null : { shown, total }),
    [onFilterSummary, shown, total],
  );

  // A check applies at once; the checks of one frame make one landing. The last landing's rows
  // stay drawn until the new one has read.
  const drawn = useRef<CoreRow[]>([]);
  const onDrawn = useCallback((rows: CoreRow[]) => {
    drawn.current = rows;
  }, []);
  const [still, setStill] = useState<Still | null>(null);
  const stillEnds = useRef<(() => void) | null>(null);
  const applyFrame = useRef<number | null>(null);
  const onFiltersChange = (next: ViewFilter[]) => {
    setUserFilters(next);
    userNow.current = next;
    if (applyFrame.current !== null) return;
    applyFrame.current = requestAnimationFrame(() => {
      applyFrame.current = null;
      const user = userNow.current;
      filtersNow.current = [...base, ...user];
      setClient(
        watchClient(
          createLogsClient(urql, clusterId, { ...query, grep: grepNow.current, filters: filtersNow.current }),
          setError,
        ),
      );
      onFiltersApplied?.(user);
      // The lines are mounted before a box can be checked.
      setStill({ rows: drawn.current, top: scroller!.scrollTop, left: scroller!.scrollLeft });
      // The new landing starts loading as it mounts, in this frame's render.
      stillEnds.current?.();
      const unsubscribe = store.subscribe(() => {
        if (store.getSnapshot().loading) return;
        unsubscribe();
        stillEnds.current = null;
        setStill(null);
      });
      stillEnds.current = unsubscribe;
      landHere();
    });
  };

  // The filter is a sidebar in a wide viewer, whose open flag is chrome, and a popover in a
  // narrow one. A viewer widened under an open popover shows the sidebar in its place.
  const [sidebarOpen, setSidebarOpen] = usePersistedFlag('log-viewer-filter-sidebar', true);
  const [popoverOpen, setPopoverOpen] = useState(false);
  const [wide, measureFrame] = useWideEnough(() => {
    if (!popoverOpen) return;
    setPopoverOpen(false);
    setSidebarOpen(true);
  });
  const filterPanel = (layout: 'sidebar' | 'popover') => (
    <SourceFilter
      layout={layout}
      streams={offered}
      listed={listed}
      sources={query.sources}
      filters={userFilters}
      onFiltersChange={onFiltersChange}
    />
  );
  const filterToggle = (className: string) =>
    wide ? (
      <SourceFilterToggle
        layout="sidebar"
        className={className}
        open={sidebarOpen}
        active={userFilters.length > 0}
        onToggle={() => setSidebarOpen(!sidebarOpen)}
      />
    ) : (
      <SourceFilterToggle
        layout="popover"
        className={className}
        open={popoverOpen}
        active={userFilters.length > 0}
        onOpenChange={setPopoverOpen}
        panel={filterPanel('popover')}
      />
    );

  // A closed view leaves no range behind for the composer to pull.
  useEffect(() => {
    writeViewport();
    const unsubscribe = store.subscribe(writeViewport);
    return () => {
      unsubscribe();
      viewport.set(EMPTY_LOG_VIEWPORT);
    };
  }, [store, viewport, writeViewport]);
  // Nor a pending grep or filter to write one back: the handle outlives the viewer, and the
  // next view's viewer shares it.
  useEffect(
    () => () => {
      submissions.current += 1;
      if (applyFrame.current !== null) cancelAnimationFrame(applyFrame.current);
      stillEnds.current?.();
    },
    [],
  );

  const grepErrorId = useId();
  const inBar = toolbarSlot !== undefined;
  const toolbar = (
    <LogViewerToolbar
      layout={inBar ? 'bar' : 'panel'}
      loading={state.loading}
      paused={paused}
      columnChoices={columnChoices}
      timestamps={timestamps}
      wrap={wrap}
      grep={grep}
      grepErrorId={grepError === null ? undefined : grepErrorId}
      onJumpTo={(at) => core.current?.jumpTo({ kind: 'At', at })}
      onStart={() => core.current?.jumpTo({ kind: 'Head', at: null })}
      onEnd={() => core.current?.jumpTo({ kind: 'Tail', at: null })}
      onPausedChange={onPausedChange}
      onColumnChoicesChange={setColumnChoices}
      onWrapChange={setWrap}
      onGrepChange={onGrepChange}
      filterToggle={filterToggle}
      end={toolbarEnd}
    />
  );

  // A failed landing says so over the rows, and the landing Try again starts shows the overlay alone.
  const pageError = state.loading || state.failed ? null : error;
  // The warning names each excluded instance, so while it shows, the notice that excluded one is
  // not drawn too.
  const warned = state.excluded.length > 0;
  const notices = warned ? state.notices.filter(({ code }) => code !== 'stream-excluded') : state.notices;
  const noticeCount = [grepError, pageError, state.ended].filter((n) => n !== null).length + notices.length;
  const hasNotices = noticeCount > 0;
  // The feed, for a caller that draws it: the warning's containers count among what is drawn.
  const feed = feedState(state);
  const feedNotices = noticeCount + state.excluded.length;
  useEffect(() => onFeed?.({ state: feed, notices: feedNotices }), [onFeed, feed, feedNotices]);
  const muted = 'border-b px-3 py-1 text-xs text-muted-foreground';
  return (
    <TimestampStyleProvider style={timestampStyle}>
      {inBar ? toolbarSlot && createPortal(toolbar, toolbarSlot) : toolbar}
      <div ref={measureFrame} data-testid="log-viewer-frame" className="flex min-h-0 flex-1">
        {wide && sidebarOpen && filterPanel('sidebar')}
        <div className="flex min-w-0 flex-1 flex-col">
          {warned && <ExcludedWarning excluded={state.excluded} onReload={reload} />}
          {/* Capped, so however many notices a read brings, the lines keep their room. An error comes
          first, above the notices that would hide it. */}
          {hasNotices && (
            <div
              data-testid="log-notices"
              role="group"
              aria-label="Notices"
              // oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- WebKit leaves a scroller out of the tab order without it
              tabIndex={0}
              className={cn(
                'max-h-24 shrink-0 -outline-offset-1',
                takesWheel === false ? 'overflow-hidden' : 'overflow-y-auto overscroll-contain',
              )}
            >
              {grepError !== null && (
                <p id={grepErrorId} className="border-b px-3 py-1 text-xs text-destructive">
                  <VisibleText text={grepError} />
                </p>
              )}
              {pageError !== null && (
                <p className={muted}>
                  <VisibleText text={pageError} />
                </p>
              )}
              {state.ended !== null && (
                <p className={muted}>
                  No new lines: <VisibleText text={state.ended} />
                </p>
              )}
              {notices.map(({ code, message }) => (
                <p key={`${code}:${message}`} className={muted} title={code}>
                  <VisibleText text={message} />
                </p>
              ))}
            </div>
          )}
          {/* `relative` anchors the loading overlay over the header and the lines. */}
          <div className="relative flex min-h-0 flex-1 flex-col">
            {state.loading && <LoadingOverlay />}
            <LogViewerHeader
              gridTemplate={template}
              columns={columns}
              widths={widths.widths}
              rowWidth={widths.rowWidth}
              wrap={wrap}
              scroller={scroller}
              measureCell={widths.measureCell}
            />
            <div className="relative flex min-h-0 flex-1 flex-col">
              {still && (
                <StillRows still={still} columns={columns} gridTemplate={template} widths={widths} wrap={wrap} />
              )}
              <LogViewerCore
                ref={core}
                scrollerRef={setScroller}
                client={client}
                anchor={openAt}
                pinToEnd={pinToEnd}
                paused={paused}
                store={store}
                firstPageSize={300}
                pageSize={250}
                edgeRowHeight={LOG_ROW_PX}
                estimateRowHeight={wrap ? wrapped : estimateRowHeight}
                measureElement={wrap ? measureHeight : undefined}
                // No focus ring: the lines take focus on every press, and the live card marks its own.
                className="relative min-h-0 w-full flex-1 overscroll-contain font-mono text-xs/6 outline-none"
              >
                {(rows) => (
                  <Rows
                    rows={rows}
                    columns={columns}
                    gridTemplate={template}
                    widths={widths}
                    wrap={wrap}
                    scroller={scroller}
                    onSelectionChange={onSelectionChange}
                    onRetry={() => core.current?.retry()}
                    onDrawn={onDrawn}
                  />
                )}
              </LogViewerCore>
            </div>
            <LinesCover covering={takesWheel === false} scroller={scroller} />
          </div>
        </div>
      </div>
    </TimestampStyleProvider>
  );
}
