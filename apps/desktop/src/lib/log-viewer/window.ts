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

import { ExclusionSet } from './exclusions';
import { Lines, compareTimestamps, instanceKey } from './lines';
import type { Anchor, Cursor, Exclusion, FetchQuery, TailFrame, LogLine, Notice, Page } from './types';

// A window of a log, with no React in it. It holds the lines, both edges, the pin, the pause,
// where the after edge resumes and the newest line of each instance; it takes every event —
// a landing, a page, a follow's frames, the user's scroll, a pause — and answers what the
// scroller must do next. The adapter performs the answers and never decides anything itself.

export type Edge = 'before' | 'after';

export type EdgeState = {
  /** Whether there are more lines that way. */
  more: boolean;
  /** Whether the last page that way held no line at all but had a page on: a budget spent, read on by hand. */
  empty: boolean;
  /** Whether a page that way is in flight. Only an edge with more has one. */
  loading: boolean;
};

/** What the last page that way said; `loading` comes from the tickets. */
type PageSaid = Omit<EdgeState, 'loading'>;

export type Effect =
  | { kind: 'none' }
  /** Keep the first visible row where it is on screen across this change. */
  | { kind: 'hold' }
  /**
   * Move the scroll by as far as the first visible row moved, so the rows on screen stay there
   * and a scroll the user made since still lands.
   */
  | { kind: 'shift' }
  | { kind: 'toEnd' }
  | { kind: 'toKey'; key: number };

export type CoreState = {
  loading: boolean;
  /** The landing failed. The window holds nothing and pages nothing; `jumpTo` lands again. */
  failed: boolean;
  /** Whether the viewport keeps the end in view. The user's hand changes it. */
  pinnedToEnd: boolean;
  /** Whether the follow is open: landed, pinned, not paused, not ended. */
  following: boolean;
  /** Why the follow ended, in the client's words; null while it has not. A landing clears it. */
  ended: string | null;
  /** Whether the newest line is on screen: following, with the last line in the visible range. */
  atEnd: boolean;
  /** The earliest and latest timestamps among the visible lines; null before any is on screen. */
  range: { from: string; to: string } | null;
  /** The timestamp of the first visible row, where a landing keeps the user's place; null before any is on screen. */
  firstVisible: string | null;
  /** How many lines are on screen. */
  visible: number;
  /** How many lines the window holds. With `firstKey` it moves whenever the lines held change, so a render reading the snapshot sees every change. */
  length: number;
  /** The key of the first line held, or the key the next line appended gets. A prepend lowers it and a drop at the before edge raises it. */
  firstKey: number;
  /** The edges, as `edges()` answers them. */
  before: EdgeState;
  after: EdgeState;
  /** What this landing's pages and follow could not do, once per code and message, first seen first. */
  notices: Notice[];
  /** The instances this landing's pages and follows excluded, first seen first: each page and follow after sends them. */
  excluded: Exclusion[];
};

export type LogWindowOptions = {
  /** Whether a `Tail` landing keeps the end in view. */
  pinToEnd: boolean;
  /** The landing's limit. */
  firstPageSize: number;
  /** Every later page's limit. */
  pageSize: number;
  /** The lines the window settles at: past it, a page or a batch ends with a drop at one edge. */
  maxLines: number;
  /** The core's paging threshold. A drop keeps this many lines and one more past the visible range, so it never pages the edge it dropped. */
  loadMoreThreshold: number;
};

const NO_MORE: EdgeState = { more: false, empty: false, loading: false };

export const CORE_INITIAL_STATE: CoreState = {
  loading: true,
  failed: false,
  pinnedToEnd: false,
  following: false,
  ended: null,
  atEnd: false,
  range: null,
  firstVisible: null,
  visible: 0,
  length: 0,
  firstKey: 0,
  before: NO_MORE,
  after: NO_MORE,
  notices: [],
  excluded: [],
};

const NONE: Effect = { kind: 'none' };

type Pending = { lines: LogLine[]; holes: LogLine[]; ended: string | null };

const emptyPending = (): Pending => ({ lines: [], holes: [], ended: null });

// The page on that way. After, `next` alone: a poll of the live end through `follow` spends no
// budget and pages on to nothing.
const onward = (page: Page, edge: Edge): Cursor | null => (edge === 'before' ? page.edges.prev : page.edges.next);

// An edge's state off a page: empty when the page held no line and had a page on that way.
function edgeOf(page: Page, edge: Edge): PageSaid {
  const more = onward(page, edge) !== null;
  return { more, empty: more && page.lines.length === 0 };
}

/** Where a page's after edge goes on: its `next`, else its `follow`, the live end. */
export const resumeOf = (page: Page): Cursor | null => page.edges.next ?? page.edges.follow;

export class LogWindow {
  private readonly lines = new Lines();

  private loading = true;

  private isLanded = false;

  private failed = false;

  private pinned = false;

  private paused = false;

  private ended: string | null = null;

  /** The server's word on each edge, off the last page that way. `edges()` derives the after side's `more`, so only its `empty` is read. */
  private edge: Record<Edge, PageSaid> = { before: NO_MORE, after: NO_MORE };

  /** Where the before edge continues. */
  private beforeCursor: Cursor | null = null;

  /** Where the after edge continues, and the follow opens: the last page's `resumeOf`. */
  private resume: Cursor | null = null;

  /** Each instance's newest line held, by its cursor: what a page on from `resume` reads past. */
  private newest = new Map<string, Cursor>();

  /**
   * A stamp every line dropped at an edge lies on the window's side of, null with none dropped
   * since that edge last paged: the newest dropped before, the oldest dropped after. The next page
   * that way reads from it. Set only while that edge's cursor is null.
   */
  private seam: Record<Edge, string | null> = { before: null, after: null };

  /** The user's last scroll reached the bottom of a window that is behind; the next page after that finds no more pins. */
  private wantsPin = false;

  /** Whether the last page that way held lines, all of them held already, and said more. */
  private repeats: Record<Edge, boolean> = { before: false, after: false };

  /** The page in flight toward each edge, by a number the window hands out. */
  private ticket: Record<Edge, number | null> = { before: null, after: null };

  private nextTicket = 0;

  /** The last ticket handed out before the landing: a later one is this landing's. */
  private landingTicket = 0;

  /** The keys of the first and last line on screen, as the adapter last told it: keys stay put across a prepend and a drop. */
  private visibleKeys: { start: number; end: number } | null = null;

  private notices: Notice[] = [];

  /**
   * The view's exclusions: every page's, and every follow's `stream-excluded` notice's, since the
   * landing, one browsing session. Each page and follow sends them all, and a line of one of
   * their instances that arrives after is dropped.
   */
  private exclusions = new ExclusionSet();

  /**
   * What the follow sent since the window last took it: its lines, less those excluded, the
   * lines with a hole taken since the last flush, and why it ended, null until it does.
   */
  private pending: Pending = emptyPending();

  /**
   * The window stopped following, by a pause or a scroll up, and the follow has not closed yet.
   * Its frames still land as though followed: they go on from the window's end, and a line sent
   * before a notice that excludes its instance would be read by nothing else. A page after or a
   * drop at the after edge moves the end the follow went on from, so its frames land no more.
   */
  private draining = false;

  private snapshot: CoreState = CORE_INITIAL_STATE;

  private readonly listeners = new Set<() => void>();

  constructor(private readonly options: LogWindowOptions) {}

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  getSnapshot = (): CoreState => this.snapshot;

  lineAt(index: number): LogLine {
    return this.lines.at(index);
  }

  keyAt(index: number): number {
    return this.lines.keyAt(index);
  }

  indexOfKey(key: number): number {
    return this.lines.indexOfKey(key);
  }

  following(): boolean {
    return this.isLanded && this.pinned && !this.paused && this.ended === null;
  }

  // A window that is not following is behind the live end whatever its last page said, and a
  // paused one asks for nothing, since Pause stops lines arriving. An edge loads only while it
  // has more, so it never says both that nothing is that way and that a page is coming.
  edges(): Record<Edge, EdgeState> {
    const after = this.following() || this.paused ? NO_MORE : { more: this.isLanded, empty: this.edge.after.empty };
    const { before } = this.edge;
    return {
      before: { ...before, loading: before.more && this.ticket.before !== null },
      after: { ...after, loading: after.more && this.ticket.after !== null },
    };
  }

  // `seen` goes on every page after, followed or not: the server keeps the newer of a container's
  // line and the cursor's own, so one it already passed is harmless. An edge with a seam reads
  // from it, each container from its line held nearest that edge. Every page sends the view's
  // exclusions, so a cursor made before one, or a read back from a seam, leaves its instance out.
  query(edge: Edge): FetchQuery | null {
    if (!this.edges()[edge].more) return null;
    const { pageSize: limit } = this.options;
    const tokens = this.exclusions.tokens();
    const excluded = tokens.length > 0 ? { excluded: tokens } : {};
    const seam = this.seam[edge];
    if (edge === 'before') {
      if (seam !== null)
        return { kind: 'Until', at: seam, seen: [...this.nearest('before').values()], limit, ...excluded };
      // A drop that clears the cursor leaves a seam, so with more before there is one or the other.
      return { kind: 'Continue', cursor: this.beforeCursor as Cursor, seen: null, limit, ...excluded };
    }
    if (seam !== null) return { kind: 'Since', at: seam, seen: this.seen(), limit, ...excluded };
    if (this.resume === null) return null;
    return { kind: 'Continue', cursor: this.resume, seen: this.seen(), limit, ...excluded };
  }

  /** Only called while following, when `resume` is never null. */
  followFrom(): { cursor: Cursor; seen: Cursor[] } {
    return { cursor: this.resume as Cursor, seen: this.seen() };
  }

  /**
   * The view's exclusions as they stand now. A follow reads them on each open and reconnect, as a
   * page sends them, so one a concurrent page made leaves its instance out (G32).
   */
  excludedTokens(): string[] {
    return this.exclusions.tokens();
  }

  /** A landing starts a browsing session, so it sends no exclusion and tries every instance again. */
  landing(anchor: Anchor): FetchQuery {
    const limit = this.options.firstPageSize;
    if (anchor.kind === 'At') return { kind: 'At', at: anchor.at as string, limit };
    return { kind: anchor.kind === 'Head' ? 'First' : 'Last', limit };
  }

  landed(page: Page, anchor: Anchor): Effect {
    const count = page.lines.length;
    let zeroAt = 0;
    if (anchor.kind === 'Tail') zeroAt = count - 1;
    else if (anchor.kind === 'At') zeroAt = page.anchor ?? 0;
    this.lines.reset(page.lines, zeroAt);
    this.edge = { before: edgeOf(page, 'before'), after: edgeOf(page, 'after') };
    this.beforeCursor = page.edges.prev;
    this.resume = resumeOf(page);
    this.seam = { before: null, after: null };
    this.newest = new Map();
    this.noteNewest(page.lines);
    this.notices = [];
    this.joinNotices(page.notices);
    this.exclusions = new ExclusionSet();
    this.exclusions.join(page.excluded);
    this.pending = emptyPending();
    this.draining = false;
    this.repeats = { before: false, after: false };
    this.ticket = { before: null, after: null };
    this.landingTicket = this.nextTicket;
    this.isLanded = true;
    this.ended = null;
    this.wantsPin = false;
    // A Tail landing shows the end, so it follows from there; the others show their anchor.
    this.pinned = this.options.pinToEnd && anchor.kind === 'Tail';
    this.emit();
    if (anchor.kind === 'Tail') return { kind: 'toEnd' };
    if (anchor.kind === 'At' && count > 0) return { kind: 'toKey', key: 0 };
    return NONE;
  }

  landingFailed(): void {
    this.failed = true;
    this.pinned = false;
    this.emit();
  }

  startPage(edge: Edge): number | null {
    if (!this.isLanded || this.ticket[edge] !== null || this.query(edge) === null) return null;
    this.nextTicket += 1;
    this.ticket[edge] = this.nextTicket;
    this.emit();
    return this.nextTicket;
  }

  paged(ticket: number, page: Page): Effect {
    // As a flush before the page would: the drop may let this page's ticket go.
    const taken = this.takeLines();
    const dropped = taken && this.drop('before') > 0;
    const edge = this.edgeOfTicket(ticket);
    if (edge === null) {
      // A page of this landing that a pause or a drop let go still excluded its instances, and
      // no later page names them again (G32). Its lines are not taken.
      const excluded = ticket > this.landingTicket && this.exclusions.join(page.excluded);
      if (taken || excluded) this.emit();
      // While following, the core keeps the end in view whatever the drop.
      return dropped && !this.following() ? { kind: 'shift' } : NONE;
    }
    this.ticket[edge] = null;
    // A drop that way clears its ticket, so this page read from the seam when one was set.
    this.seam[edge] = null;
    // Only the edge paged toward reads the page's edges; the other side is ignored.
    this.edge[edge] = edgeOf(page, edge);
    const lines = this.notExcluded(page.lines);
    const added = edge === 'before' ? this.lines.prepend(lines) : this.lines.append(lines);
    this.repeats[edge] = page.lines.length > 0 && added === 0 && onward(page, edge) !== null;
    this.joinNotices(page.notices);
    this.exclusions.join(page.excluded);
    let effect: Effect = NONE;
    if (edge === 'before') {
      this.beforeCursor = page.edges.prev;
      // Keys are stable across a prepend, so the adapter holds the first visible row by its key.
      effect = { kind: 'hold' };
      // While following the reader is at the end, so the lines just read go again; otherwise
      // the drop takes the edge the page did not add to.
      this.drop(this.following() ? 'before' : 'after');
    } else {
      this.draining = false;
      this.noteNewest(lines);
      this.resume = resumeOf(page);
      if (this.wantsPin && page.edges.next === null) {
        // The newest lines: a follow would have brought them the same way.
        this.pinned = true;
        this.wantsPin = false;
        effect = { kind: 'toEnd' };
      } else if (this.wantsPin && added > 0) {
        // Rows to read before the bottom; reaching it again asks again.
        this.wantsPin = false;
      }
      const droppedForPage = this.drop('before') > 0;
      if ((dropped || droppedForPage) && effect.kind === 'none') effect = { kind: 'hold' };
    }
    this.emit();
    return effect;
  }

  /** A failure waits for the user's next scroll. The adapter reports the error. */
  pageFailed(ticket: number): void {
    const edge = this.edgeOfTicket(ticket);
    if (edge === null) return;
    this.ticket[edge] = null;
    this.repeats[edge] = false;
    this.emit();
  }

  /** The adapter pages that way again at once: a page of repeats moved the edge but brought no row to scroll to. */
  readOn(edge: Edge): boolean {
    return this.repeats[edge] && this.edges()[edge].more;
  }

  /** A page after asked before the follow opened is dropped when it lands. */
  followOpened(): void {
    this.ticket.after = null;
    this.pending = emptyPending();
    this.draining = false;
  }

  /**
   * Holds one frame of the follow as it arrives. A line is checked against the exclusions as they
   * stand then, so one sent before the notice that excludes its instance is kept, as the excluding
   * page's are, and one sent after is dropped. A notice and its exclusion count at once. Once
   * the window stopped following, a line or a notice lands only while it drains; otherwise it is
   * dropped, and the page that comes next reads the line from `resume` and tries the instance
   * again. An `Ended` is the last frame read, following or not.
   */
  followReceived(frame: TailFrame): void {
    if (!this.isLanded || this.ended !== null || this.pending.ended !== null) return;
    if (frame.kind === 'Ended') {
      // A reason may be blank; the code still says why.
      this.pending.ended = frame.reason.trim() || frame.code;
      return;
    }
    if (!this.following() && !this.draining) return;
    if (frame.kind === 'Line') {
      if (!this.exclusions.excludes(frame.line.stream)) this.pending.lines.push(frame.line);
      return;
    }
    const noticed = this.joinNotices([frame.notice]);
    const excluded = frame.notice.exclusion ? this.exclusions.join([frame.notice.exclusion]) : false;
    if (noticed || excluded) this.emit();
  }

  /**
   * Takes what the follow sent since the last flush, once per animation frame, and goes to the
   * end; lines a draining follow sent shift the scroller instead.
   */
  followFlushed(): Effect {
    const following = this.following();
    const taken = this.takeLines();
    this.pending.holes = [];
    // Before the end is taken, so the drop keeps the end the scroller goes to.
    const dropped = taken && this.drop('before') > 0;
    const ended = this.takeEnded();
    if (!taken && !ended) return NONE;
    this.emit();
    if (following) return { kind: 'toEnd' };
    return dropped ? { kind: 'shift' } : NONE;
  }

  /** The follow closed: the window takes what it sent since the last flush, and the scroller stays. */
  followClosed(): Effect {
    const taken = this.takeLines();
    this.draining = false;
    const dropped = taken && this.drop('before') > 0;
    const ended = this.takeEnded();
    if (taken || ended) this.emit();
    return dropped ? { kind: 'shift' } : NONE;
  }

  /** The client refused to open the follow, so the window is behind until a page pins it again. The adapter reports the error. */
  followFailed(): Effect {
    const taken = this.takeLines();
    this.draining = false;
    this.pinned = false;
    this.wantsPin = false;
    return this.dropTaken(taken);
  }

  scrolledUp(): Effect {
    const taken = this.takeLines();
    if (this.following()) this.draining = true;
    this.wantsPin = false;
    this.pinned = false;
    return this.dropTaken(taken);
  }

  /**
   * The user's scroll reached the bottom of a window that is behind. On true the adapter pages
   * after at once, since a scroller already at the bottom moves no range to page from; the page
   * pins when it finds no more.
   */
  reachedBottom(): boolean {
    if (this.following() || this.paused) return false;
    this.wantsPin = true;
    return true;
  }

  setPaused(paused: boolean): Effect {
    const taken = this.takeLines();
    if (paused && this.following()) this.draining = true;
    this.paused = paused;
    if (paused) {
      this.ticket.after = null;
      this.wantsPin = false;
    }
    return this.dropTaken(taken);
  }

  setVisibleRange(start: number, end: number): void {
    const keys = { start: this.lines.keyAt(start), end: this.lines.keyAt(end) };
    if (this.visibleKeys?.start === keys.start && this.visibleKeys.end === keys.end) return;
    this.visibleKeys = keys;
    this.emit();
  }

  /** The adapter calls it a frame after the landing settled, landed or failed. */
  loadingEnded(): void {
    this.loading = false;
    this.emit();
  }

  /**
   * Brings the window back toward `maxLines` by dropping lines at `edge`, never the visible range
   * or the margin past it on that side, which keeps the dropped edge out of the core's paging
   * threshold. While following the range is the end, where the core keeps the view. Answers how
   * many it dropped.
   */
  private drop(edge: Edge): number {
    const count = Math.min(this.lines.length - this.options.maxLines, this.room(edge));
    if (count <= 0) return 0;
    const dropped = edge === 'before' ? this.lines.dropFirst(count) : this.lines.dropLast(count);
    this.foldSeam(edge, dropped);
    // A page in flight that way would land beside the hole the drop opened.
    this.ticket[edge] = null;
    this.repeats[edge] = false;
    if (edge === 'before') {
      this.beforeCursor = null;
      this.edge.before = { more: true, empty: false };
    } else {
      // The newest lines are gone, so the window is behind and pages on from the seam.
      this.resume = null;
      this.draining = false;
      this.edge.after = { more: false, empty: false };
      this.pinned = false;
      this.wantsPin = false;
      this.newest = this.nearest('after');
    }
    return count;
  }

  /**
   * The lines a drop at `edge` may take: everything beyond the visible range and its margin, or
   * everything with no range yet. A range whose lines a drop took since the adapter last reported
   * it says nothing about the screen, so nothing is taken until the next report.
   */
  private room(edge: Edge): number {
    const range = this.following() ? this.endRange() : this.visibleRange();
    if (range === null) return this.lines.length;
    if (range.start < 0 || range.end >= this.lines.length) return 0;
    const margin = this.options.loadMoreThreshold + 1;
    const room = edge === 'before' ? range.start - margin : this.lines.length - 1 - range.end - margin;
    return Math.max(room, 0);
  }

  // Lines are held in arrival order, so a later drop's farthest stamp may lie short of an
  // earlier one's: the seam keeps the farther, the newest before and the oldest after.
  private foldSeam(edge: Edge, dropped: readonly LogLine[]): void {
    const sign = edge === 'before' ? 1 : -1;
    dropped.forEach(({ timestamp }) => {
      const seam = this.seam[edge];
      if (seam === null || sign * compareTimestamps(timestamp, seam) > 0) this.seam[edge] = timestamp;
    });
  }

  /** The first and last index on screen, null before the adapter told any. */
  private visibleRange(): { start: number; end: number } | null {
    if (this.visibleKeys === null) return null;
    return { start: this.lines.indexOfKey(this.visibleKeys.start), end: this.lines.indexOfKey(this.visibleKeys.end) };
  }

  /** As many lines as are on screen, at the end. */
  private endRange(): { start: number; end: number } | null {
    if (this.visibleKeys === null) return null;
    const last = this.lines.length - 1;
    return { start: last - (this.visibleKeys.end - this.visibleKeys.start), end: last };
  }

  private edgeOfTicket(ticket: number): Edge | null {
    if (this.ticket.before === ticket) return 'before';
    if (this.ticket.after === ticket) return 'after';
    return null;
  }

  // Appends the lines the follow sent since the last take, as one batch, and says whether there
  // were any. Each change that can stop the following calls it first. So the lines land while the
  // window still follows, at its live end, and a line sent ahead of the notice that excludes its
  // instance, which no later read would fetch, is never let go. The caller drops once it has made
  // its change, so the drop keeps the rows the reader is left on. A take before the flush, a
  // page's, splits the frame's batch, so the holes of the lines it took still count for the rest
  // of the batch: a rotation's line after the split still takes the place of the one held.
  private takeLines(): boolean {
    const { lines, holes } = this.pending;
    if (lines.length === 0) return false;
    this.pending.lines = [];
    this.lines.append(lines, holes);
    holes.push(...lines.filter((line) => line.gap !== null));
    this.noteNewest(lines);
    return true;
  }

  // Drops before once a change that stopped the following took a batch. The scroller no longer
  // goes to the end, so it shifts with the rows on screen, which the drop moved up. The scroll
  // that stopped the following may land after the answer is read, so a hold would undo it.
  private dropTaken(taken: boolean): Effect {
    const dropped = taken && this.drop('before') > 0;
    this.emit();
    return dropped ? { kind: 'shift' } : NONE;
  }

  // Takes the follow's end, and says whether it had one.
  private takeEnded(): boolean {
    const { ended } = this.pending;
    if (ended === null) return false;
    this.pending.ended = null;
    this.ended = ended;
    return true;
  }

  // A follow sends a notice once per container generation and a page may repeat one, so a
  // notice is held once per code and message. Says whether any was new.
  private joinNotices(notices: readonly Notice[]): boolean {
    const held = new Set(this.notices.map(noticeKey));
    const fresh = notices.filter((notice) => {
      const key = noticeKey(notice);
      if (held.has(key)) return false;
      held.add(key);
      return true;
    });
    if (fresh.length > 0) this.notices = [...this.notices, ...fresh];
    return fresh.length > 0;
  }

  // A line of an instance excluded before it arrived could land among lines already shown. The
  // page that excludes an instance keeps its lines, since they arrived with the exclusion.
  private notExcluded(lines: LogLine[]): LogLine[] {
    return lines.filter(({ stream }) => !this.exclusions.excludes(stream));
  }

  // Lines on the after side come in each instance's log order, so the last of one is its newest.
  private noteNewest(lines: readonly LogLine[]): void {
    lines.forEach((line) => this.newest.set(instanceKey(line.stream), line.cursor));
  }

  private seen(): Cursor[] {
    return [...this.newest.values()];
  }

  // Each instance's line held nearest `edge`, by its cursor. An instance's held lines are one
  // run of its log, so before it is the instance's oldest line and after its newest.
  private nearest(edge: Edge): Map<string, Cursor> {
    const nearest = new Map<string, Cursor>();
    this.lines.forEach((line) => {
      const key = instanceKey(line.stream);
      if (edge === 'after' || !nearest.has(key)) nearest.set(key, line.cursor);
    });
    return nearest;
  }

  // A follow's lines keep their arrival order, so the first and last visible need not be the bounds.
  private onScreen(): Pick<CoreState, 'visible' | 'range' | 'firstVisible' | 'atEnd'> {
    const last = this.lines.length - 1;
    const visibleRange = this.visibleRange();
    const none = { visible: 0, range: null, firstVisible: null, atEnd: false };
    if (visibleRange === null) return none;
    const start = Math.max(visibleRange.start, 0);
    const end = Math.min(visibleRange.end, last);
    if (end < start) return none;
    let from = this.lines.at(start).timestamp;
    let to = from;
    for (let i = start + 1; i <= end; i += 1) {
      const { timestamp } = this.lines.at(i);
      if (compareTimestamps(timestamp, from) < 0) from = timestamp;
      if (compareTimestamps(timestamp, to) > 0) to = timestamp;
    }
    return {
      visible: end - start + 1,
      range: { from, to },
      firstVisible: this.lines.at(start).timestamp,
      atEnd: this.following() && visibleRange.end === last,
    };
  }

  // Publishes a new snapshot when a field changed. An unchanged object keeps its identity, so
  // a render reading one does not loop.
  private emit(): void {
    const prev = this.snapshot;
    const { before, after } = this.edges();
    const { visible, range, firstVisible, atEnd } = this.onScreen();
    const next: CoreState = {
      loading: this.loading,
      failed: this.failed,
      pinnedToEnd: this.pinned,
      following: this.following(),
      ended: this.ended,
      atEnd,
      range: same(prev.range, range) ? prev.range : range,
      firstVisible,
      visible,
      length: this.lines.length,
      firstKey: this.lines.keyAt(0),
      before: same(prev.before, before) ? prev.before : before,
      after: same(prev.after, after) ? prev.after : after,
      notices: this.notices,
      excluded: this.exclusions.list(),
    };
    if (same(prev, next)) return;
    this.snapshot = next;
    this.listeners.forEach((listener) => listener());
  }
}

const noticeKey = ({ code, message }: Notice) => JSON.stringify([code, message]);

// Whether two objects hold the same values field for field.
function same(a: object | null, b: object | null): boolean {
  if (a === null || b === null) return a === b;
  const fields = Object.entries(a);
  return (
    fields.length === Object.keys(b).length &&
    fields.every(([key, value]) => Object.is(value, b[key as keyof typeof b]))
  );
}
