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
// submits, lands at `openAt`, starts pinned as `pinToEnd` says, draws each line as a row,
// and writes what is on screen and what is selected into `viewport` for whoever pulls it.
// Given a `toolbarSlot`, it portals its toolbar into that element, a log window's bar, and
// given a `noticesSlot`, its notices into that one, the window's footer.
// Told not to take the wheel, it covers its lines, so the page around it scrolls instead.
import { Button } from '@kubetail/ui/elements/button';
import { Spinner } from '@kubetail/ui/elements/spinner';
import { cn } from '@kubetail/ui/lib/utils';
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import type { Dispatch, ReactNode, SetStateAction } from 'react';
import { createPortal } from 'react-dom';
import { useClient } from 'urql';

import { VisibleText } from '@/components/primitives/visible-text';
import {
  type Client,
  type CoreHandle,
  type CoreRow,
  type CoreRows,
  type CoreState,
  type Edge,
  type EdgeState,
  type FetchQuery,
  type LogLine,
  LogViewerCore,
  READ_FAILED,
  createCoreStore,
  useCoreFields,
} from '@/lib/log-viewer';
import { EMPTY_LOG_VIEWPORT, type LogViewportHandle } from '@/lib/log-viewport';
import { createLogsClient } from '@/lib/logs-client';
import type { LogsViewAction } from '@/lib/logs-view';
import { usePersistedFlag } from '@/lib/persisted-flag';
import { type TimestampChoices, TimestampStyleProvider, useTimestampChoices } from '@/lib/timestamp-settings';

import { type Column, useLogViewerColumns, visibleColumns } from './columns';
import { LogViewerHeader } from './header';
import { LinesCover } from './lines-cover';
import { useMessageWidth } from './message-width';
import { LOG_ROW_H, LOG_ROW_PX, LogViewerRow, estimateRowHeight, gridTemplate } from './row';
import { hasMultipleSelectedCells, useSelection } from './selection';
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
   * Where the notices go, a line each, null until it is mounted. Without it they draw as rows
   * over the lines.
   */
  noticesSlot?: HTMLElement | null;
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
 * follow has ended.
 */
export type LogFeed = {
  state: 'loading' | 'failed' | 'live' | 'paused' | 'ended';
};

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

/** Why the last page failed, and why the follow stopped, each null for none. */
export type ReadErrors = { page: string | null; follow: string | null };

const NO_ERRORS: ReadErrors = { page: null, follow: null };

const errorText = (error: unknown) => (error instanceof Error ? error.message : String(error));

// The reads that land the view: any other page reads on from lines already held.
const LANDINGS: ReadonlySet<FetchQuery['kind']> = new Set(['First', 'Last', 'At']);

// The client as the core sees it, recording the failures for the viewer to draw: the
// core never says what failed, and nothing reports a success. `errorReportExchange` has
// already reported the operation's error. A follow's error is passed on, so the core still
// unpins, as it does for a follow that ended on a container it could not read; its error
// stays drawn until a follow opens or the view lands again, whatever other pages do.
export function watchClient(client: Client, record: Dispatch<SetStateAction<ReadErrors>>): Client {
  const followFailed = (text: string) => record((errors) => ({ ...errors, follow: text }));
  return {
    fetch: (query) =>
      client.fetch(query).then(
        (page) => {
          record((errors) => (LANDINGS.has(query.kind) ? NO_ERRORS : { ...errors, page: null }));
          return page;
        },
        (error: unknown) => {
          record((errors) => ({ ...errors, page: errorText(error) }));
          throw error;
        },
      ),
    tail: (cursor, seen, onFrame, onFailed) => {
      try {
        const stop = client.tail(
          cursor,
          seen,
          (frame) => {
            if (frame.kind === 'Ended' && frame.code === READ_FAILED) followFailed(frame.reason);
            onFrame(frame);
          },
          (error) => {
            followFailed(errorText(error));
            onFailed(error);
          },
        );
        record((errors) => ({ ...errors, follow: null }));
        return stop;
      } catch (error) {
        followFailed(errorText(error));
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
  /** Why the landing failed, null while unknown. */
  error: string | null;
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
  error,
}: RowsProps) {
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
        {error !== null && (
          <p>
            <VisibleText text={error} />
          </p>
        )}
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

/** What the viewer draws from the core's state; the visible range is the viewport's alone. */
const VIEWER_FIELDS = ['loading', 'failed', 'ended', 'notices', 'following'] as const;

// A new timestamp style draws this column anew, narrower or wider.
const TIMESTAMP_COLUMN: WidthKey[] = ['Timestamp'];

export function LogViewer({
  clusterId,
  query,
  openAt,
  pinToEnd,
  viewport,
  onGrepApplied,
  timestampChoices,
  onTimestampChoicesChange,
  toolbarSlot,
  toolbarEnd,
  noticesSlot,
  takesWheel,
  onFeed,
}: LogViewerProps) {
  // Built once per mount, and again per accepted grep; it opens nothing until the core asks.
  const urql = useClient();
  const [errors, setErrors] = useState<ReadErrors>(NO_ERRORS);
  const [client, setClient] = useState(() => watchClient(createLogsClient(urql, clusterId, query), setErrors));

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
    const candidate = createLogsClient(urql, clusterId, { ...query, grep: next });
    // Local-Server compiles a grep before it reads, so a one-line read says whether it holds.
    candidate.fetch({ kind: 'Last', limit: 1 }).then(
      () => {
        if (mine !== submissions.current) return;
        setGrep(next);
        setGrepError(null);
        setClient(watchClient(candidate, setErrors));
        onGrepApplied?.(next);
        // The landing writes the viewport as it publishes, so no write pairs the old
        // lines with the new grep. It mounts a fresh selection.
        grepNow.current = next;
        selection.current = [];
        // The new client lands as the last landing did; jump to where the user is now instead.
        const { range, pinnedToEnd } = store.getSnapshot();
        if (pinnedToEnd) core.current?.jumpTo({ kind: 'Tail', at: null });
        else if (range !== null) core.current?.jumpTo({ kind: 'At', at: range.from });
      },
      (refused: unknown) => {
        if (mine === submissions.current) setGrepError(errorText(refused));
      },
    );
  };

  // The feed, for a caller that draws it.
  const feed = feedState(state);
  useEffect(() => onFeed?.({ state: feed }), [onFeed, feed]);

  // A closed view leaves no range behind for the composer to pull.
  useEffect(() => {
    writeViewport();
    const unsubscribe = store.subscribe(writeViewport);
    return () => {
      unsubscribe();
      viewport.set(EMPTY_LOG_VIEWPORT);
    };
  }, [store, viewport, writeViewport]);
  // Nor a pending grep to write one back: the handle outlives the viewer, and the next
  // view's viewer shares it.
  useEffect(
    () => () => {
      submissions.current += 1;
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
      end={toolbarEnd}
    />
  );

  // A failed landing says so over the rows, and the landing Try again starts shows the overlay alone.
  const shown = state.loading || state.failed ? NO_ERRORS : errors;
  const hasNotices =
    grepError !== null ||
    shown.page !== null ||
    shown.follow !== null ||
    state.ended !== null ||
    state.notices.length > 0;
  // A row each over the lines, or a line each in the slot, which draws its own rule and type.
  const inSlot = noticesSlot !== undefined;
  const line = inSlot ? 'py-0.5' : 'border-b px-3 py-1 text-xs';
  const muted = cn(line, 'text-muted-foreground');
  // Capped, so however many notices a read brings, the lines keep their room. An error comes
  // first, above the notices that would hide it.
  const notices = hasNotices ? (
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
        <p id={grepErrorId} className={cn(line, 'text-destructive')}>
          <VisibleText text={grepError} />
        </p>
      )}
      {shown.follow !== null && (
        <p className={muted}>
          <VisibleText text={shown.follow} />
        </p>
      )}
      {shown.page !== null && (
        <p className={muted}>
          Could not load more lines: <VisibleText text={shown.page} />
        </p>
      )}
      {state.ended !== null && (
        <p className={muted}>
          No new lines: <VisibleText text={state.ended} />
        </p>
      )}
      {state.notices.map(({ code, message }) => (
        <p key={`${code}:${message}`} className={muted} title={code}>
          <VisibleText text={message} />
        </p>
      ))}
    </div>
  ) : null;
  return (
    <TimestampStyleProvider style={timestampStyle}>
      {inBar ? toolbarSlot && createPortal(toolbar, toolbarSlot) : toolbar}
      {inSlot ? noticesSlot && createPortal(notices, noticesSlot) : notices}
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
          className="relative min-h-0 w-full flex-1 overscroll-contain font-mono text-xs/6"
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
              error={errors.page}
            />
          )}
        </LogViewerCore>
        <LinesCover covering={takesWheel === false} />
      </div>
    </TimestampStyleProvider>
  );
}
