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

import { compareTimestamps, instanceKey } from './lines';
import type { Client, Cursor, Exclusion, FetchQuery, TailFrame, LogLine, Notice, Page } from './types';

// A `Client` over a log it invents, for the tests. It models what that wire does to a viewer — edges and repeats, a follow whose
// streams interleave, `seen`, latency, failures, a stream it could not read, an instance it
// excluded — so a viewer that holds against it holds against Local-Server. Its cursors carry no
// exclusion, unlike Local-Server's: a read leaves out only what `excluded` sends.

export type FakeStream = {
  stream: LogLine['stream'];
  place: LogLine['place'];
  /** Turns the stream takes in each round of the rotation. 1 by default. */
  weight?: number;
};

export type FakeClientOptions = {
  /** How many lines the log holds when the fake is made. */
  lines?: number;
  /** How far apart those lines are stamped, the last at the clock's time. 1 by default. */
  spacingMs?: number;
  /** Who writes the log. */
  streams?: FakeStream[];
  /** Lines written per second, on a timer, until `close()`. */
  rate?: number;
  /** How long every fetch, and a follow's replay, takes. */
  delayMs?: number;
  /** How far before the newest line the live end sits. */
  repeat?: number;
  /** The hole each line carries, by its index. None by default. */
  gaps?: Record<number, NonNullable<LogLine['gap']>>;
  /** The bytes cut off each line, by its index. None by default. */
  truncate?: Record<number, number>;
};

class LogTailer {
  /** Whether the replay went out, after which each append sends its own lines. */
  live = false;

  /** The instances it reads no more, by `instanceKey`: those it was sent, and those it named in a notice. */
  readonly excluded = new Set<string>();

  /** False once cancelled or ended: it sends nothing after. */
  open = true;

  timer: ReturnType<typeof setTimeout> | undefined;

  constructor(
    private readonly onFrame: (frame: TailFrame) => void,
    /** Whether the follow sends the line at an index. */
    readonly wants: (index: number) => boolean,
  ) {}

  send(frame: TailFrame): void {
    if (this.open) this.onFrame(frame);
  }

  close(): void {
    this.open = false;
    clearTimeout(this.timer);
  }
}

const DEFAULT_STREAM: FakeStream = {
  stream: { namespace: 'default', podName: 'fake-0', containerName: 'main', previous: false, instance: 'fake-0-main' },
  place: { nodeName: 'fake-node', region: '', zone: '', os: 'linux', arch: 'amd64' },
};

// Each stream takes `weight` turns a round, spread evenly through it: turn k of a stream
// sits at (k + 0.5) / weight of the way round.
function rotation(streams: FakeStream[]): number[] {
  const turns: { at: number; stream: number }[] = [];
  streams.forEach((s, stream) => {
    const weight = s.weight ?? 1;
    for (let k = 0; k < weight; k += 1) turns.push({ at: (k + 0.5) / weight, stream });
  });
  turns.sort((a, b) => a.at - b.at || a.stream - b.stream);
  return turns.map((turn) => turn.stream);
}

export class FakeClient implements Client {
  private readonly log: LogLine[] = [];

  private readonly streams: FakeStream[];

  private readonly turns: number[];

  private readonly delayMs: number;

  private readonly repeat: number;

  private readonly gaps: Record<number, NonNullable<LogLine['gap']>>;

  private readonly truncate: Record<number, number>;

  private lastMs = -Infinity;

  private readonly followers = new Set<LogTailer>();

  private readonly skipped = new Map<string, Notice>();

  /** Every exclusion it wrote, by its token. */
  private readonly written = new Map<string, Exclusion>();

  /** The instances no read serves now, each by its `instanceKey` with its exclusion. */
  private readonly failing = new Map<string, Exclusion>();

  private readonly passed: { from: number; to: number }[] = [];

  private failFetch = false;

  private failFollow = false;

  private emptyPending = false;

  private timer: ReturnType<typeof setInterval> | undefined;

  constructor(options: FakeClientOptions = {}) {
    this.streams = options.streams?.length ? options.streams : [DEFAULT_STREAM];
    this.turns = rotation(this.streams);
    this.delayMs = options.delayMs ?? 0;
    this.repeat = options.repeat ?? 20;
    this.gaps = options.gaps ?? {};
    this.truncate = options.truncate ?? {};
    const count = options.lines ?? 1000;
    const spacing = options.spacingMs ?? 1;
    const now = Date.now();
    for (let i = 0; i < count; i += 1) this.addLine(now - (count - 1 - i) * spacing);
    const rate = options.rate ?? 0;
    if (rate > 0) this.timer = setInterval(() => this.append(1), 1000 / rate);
  }

  /** Writes `count` lines `spacingMs` apart, the last stamped with the clock's time. */
  append(count: number, spacingMs = 0): void {
    const from = this.log.length;
    const now = Date.now();
    for (let i = 0; i < count; i += 1) this.addLine(now - (count - 1 - i) * spacingMs);
    this.followers.forEach((follower) => {
      if (follower.live) this.send(follower, from, this.log.length);
    });
  }

  /** Stops the growth `rate` started. */
  close(): void {
    clearInterval(this.timer);
  }

  async fetch(query: FetchQuery): Promise<Page> {
    const refused = this.refuse(query);
    if (refused) throw new Error(refused);
    const failing = this.failFetch;
    this.failFetch = false;
    // Read at the call, as a request is answered from the log as it was when it arrived.
    const page = failing ? null : this.read(query);
    await delay(this.delayMs);
    if (page === null) throw new Error('fake: the fetch failed');
    return page;
  }

  // Opens once and never reconnects, so it reads the view's exclusions once.
  tail(cursor: Cursor, seen: Cursor[], excluded: () => string[], onFrame: (frame: TailFrame) => void): () => void {
    const parsed = this.writtenPage(cursor);
    if (parsed === null || parsed.kind === 'prev') throw new Error(`fake: not a next or follow it wrote: ${cursor}`);
    const tokens = excluded();
    const refused = this.refuseSeen(seen) ?? this.refuseExcluded(tokens);
    if (refused !== null) throw new Error(refused);
    if (this.failFollow) {
      this.failFollow = false;
      throw new Error('fake: the follow failed');
    }
    const start = parsed.index;
    const follower = new LogTailer(onFrame, this.reader(start, seen));
    tokens.forEach((token) => follower.excluded.add(instanceKey((this.written.get(token) as Exclusion).stream)));
    this.followers.add(follower);
    // What is appended before the replay is held back and sent with it.
    follower.timer = setTimeout(() => {
      follower.live = true;
      this.excludeFailing(follower);
      this.send(follower, start, this.log.length);
    }, this.delayMs);
    return () => {
      follower.close();
      this.followers.delete(follower);
    };
  }

  /** Makes the next fetch reject, or the next follow throw. */
  failNext(what: 'fetch' | 'follow'): void {
    if (what === 'fetch') this.failFetch = true;
    else this.failFollow = true;
  }

  /** Makes the next fetch answer no line, as a read that spent its budget does. */
  emptyNext(): void {
    this.emptyPending = true;
  }

  /** Keeps a stream's lines out of every page and follow, and names it in each page's notices. */
  skip(stream: LogLine['stream']): void {
    this.skipped.set(streamKey(stream), { code: 'stream-skipped', message: `${nameOf(stream)}: the fake skipped it` });
  }

  unskip(stream: LogLine['stream']): void {
    this.skipped.delete(streamKey(stream));
  }

  /**
   * Fails a stream's instance from now on, as one whose tries are spent: a page leaves its lines
   * out, lists it in `excluded` and names it in a `stream-excluded` notice, unless the query sent
   * its exclusion. A follow sends none of its lines, and one not sent its exclusion names it once,
   * when live, in a `stream-excluded` notice that carries the exclusion. Each call writes a token
   * of its own, as two reads that exclude one instance do.
   */
  exclude(stream: LogLine['stream'], reason = 'read-failed'): Exclusion {
    const message = reason === 'denied' ? 'the fake may not read it' : 'the fake could not read it';
    const exclusion = { stream, reason, message, token: `fake:exclusion:${this.written.size}` };
    this.written.set(exclusion.token, exclusion);
    this.failing.set(instanceKey(stream), exclusion);
    this.followers.forEach((follower) => {
      if (follower.live) this.excludeFailing(follower);
    });
    return exclusion;
  }

  /**
   * Serves a stream's instance again to a page or a follow not sent its exclusion. A follow that
   * named it in a notice reads it no more, as a tail never tries an excluded instance again.
   */
  recover(stream: LogLine['stream']): void {
    this.failing.delete(instanceKey(stream));
  }

  /** Sends `Ended` with `code` to every open follow, and nothing after it. */
  endFollows(code: string, reason: string): void {
    this.followers.forEach((follower) => {
      follower.send({ kind: 'Ended', code, reason });
      follower.close();
    });
    this.followers.clear();
  }

  /** Each span an empty read moved its edge across, whose lines no read will serve. */
  passedOver(): { from: number; to: number }[] {
    return [...this.passed];
  }

  get lineCount(): number {
    return this.log.length;
  }

  lineAt(index: number): LogLine {
    return this.log[index];
  }

  // The window must send only what it was given, so the fake refuses anything else.
  private refuse(query: FetchQuery): string | null {
    if (query.limit < 1) return `fake: a limit of ${query.limit}`;
    const refused = this.refuseExcluded(query.excluded ?? []);
    if (refused !== null) return refused;
    if (query.kind === 'Until' || query.kind === 'Since') return this.refuseSeen(query.seen);
    if (query.kind !== 'Continue') return null;
    const parsed = this.writtenPage(query.cursor);
    if (parsed === null) return `fake: not a page cursor it wrote: ${query.cursor}`;
    if (query.seen === null) return null;
    if (parsed.kind === 'prev') return 'fake: `seen` beside a `prev`';
    return this.refuseSeen(query.seen);
  }

  private refuseExcluded(tokens: string[]): string | null {
    const unwritten = tokens.find((token) => !this.written.has(token));
    return unwritten === undefined ? null : `fake: an exclusion it did not write: ${unwritten}`;
  }

  private refuseSeen(seen: Cursor[]): string | null {
    const unwritten = seen.find((cursor) => {
      const parsed = parse(cursor);
      return parsed === null || parsed.kind !== 'line' || parsed.index >= this.log.length;
    });
    return unwritten === undefined ? null : `fake: a seen line it did not write: ${unwritten}`;
  }

  /** A page cursor it wrote, parsed; null for any other string. */
  private writtenPage(cursor: Cursor): ParsedCursor | null {
    const parsed = parse(cursor);
    return parsed !== null && parsed.kind !== 'line' && parsed.index <= this.log.length ? parsed : null;
  }

  // Whether a read on from position `start` takes the line at an index: each instance named in
  // `seen` past the newer of its lines there, the rest from `start`.
  private reader(start: number, seen: Cursor[]): (index: number) => boolean {
    const past = this.byInstance(lineIndexes(seen), Math.max);
    return (index) => index >= start && index > (past.get(instanceKey(this.log[index].stream)) ?? -1);
  }

  // Whether a read back takes the line at an index: each instance with an entry before it.
  private backReader(entries: number[]): (index: number) => boolean {
    const before = this.byInstance(entries, Math.min);
    return (index) => index < (before.get(instanceKey(this.log[index].stream)) ?? Infinity);
  }

  // Each instance's line among `indexes`, `pick` choosing between two of one instance.
  private byInstance(indexes: number[], pick: (a: number, b: number) => number): Map<string, number> {
    const out = new Map<string, number>();
    indexes.forEach((index) => {
      const key = instanceKey(this.log[index].stream);
      const held = out.get(key);
      out.set(key, held === undefined ? index : pick(index, held));
    });
    return out;
  }

  private read(query: FetchQuery): Page {
    const empty = this.emptyPending;
    this.emptyPending = false;
    const n = this.log.length;
    // The query's exclusions, echoed with no message and not `previous`, as the server's token
    // carries neither, then each failing instance the query did not send: news. No read takes a
    // line of either, and the limit counts only the lines a read takes.
    const sent = (query.excluded ?? []).map((token) => {
      const exclusion = this.written.get(token) as Exclusion;
      return { ...exclusion, stream: { ...exclusion.stream, previous: false }, message: '' };
    });
    const sentInstances = new Set(sent.map(({ stream }) => instanceKey(stream)));
    const news = [...this.failing.entries()]
      .filter(([key]) => !sentInstances.has(key))
      .map(([, exclusion]) => exclusion);
    const unread = new Set([...sentInstances, ...this.failing.keys()]);
    const readable = (index: number) => !unread.has(instanceKey(this.log[index].stream));
    // The read starts at `start` and covers the lines it takes, `low` up to `high`: First, Since
    // and a `next` or `follow` read on from the start, Last, Until and a `prev` back from it, and
    // At both ways. A read back keeps its entries, each container before its own, in its `prev`.
    let start: number;
    let low: number;
    let high: number;
    let taken: number[];
    let entries: number[] = [];
    const { limit } = query;
    const continued = query.kind === 'Continue' ? (parse(query.cursor) as ParsedCursor) : null;
    if (query.kind === 'Last' || query.kind === 'Until' || continued?.kind === 'prev') {
      if (query.kind === 'Until') {
        start = this.firstAfter(query.at);
        entries = lineIndexes(query.seen);
      } else {
        start = continued === null ? n : continued.index;
        entries = continued?.entries ?? [];
      }
      const wants = this.backReader(entries);
      const behind = indexRange(0, start).filter((i) => readable(i) && wants(i));
      taken = behind.slice(-limit);
      low = behind.length > limit ? taken[0] : 0;
      high = start;
    } else if (query.kind === 'At') {
      start = this.firstAtOrAfter(query.at);
      const behind = indexRange(0, start).filter(readable);
      const ahead = indexRange(start, n).filter(readable);
      const before = behind.slice(-limit);
      const after = ahead.slice(0, limit);
      low = behind.length > limit ? before[0] : 0;
      high = ahead.length > limit ? after[limit - 1] + 1 : n;
      taken = [...before, ...after];
    } else {
      if (query.kind === 'Since') start = this.firstAtOrAfter(query.at);
      else start = continued === null ? 0 : continued.index;
      const seen = query.kind === 'Continue' || query.kind === 'Since' ? (query.seen ?? []) : [];
      const wants = this.reader(start, seen);
      const ahead = indexRange(start, n).filter((i) => readable(i) && wants(i));
      taken = ahead.slice(0, limit);
      low = start;
      high = ahead.length > limit ? taken[limit - 1] + 1 : n;
    }

    // A read the limit cut short goes on from the cut. Any other is the live end, `repeat` lines
    // before the newest, so a page or a follow from it sends some again — never from before
    // where the read started, or, for an empty read, before what it passed over.
    const cut = high < n;
    const liveAt = Math.max(n - this.repeat, empty ? start : low);
    if (empty) {
      const to = cut ? high : liveAt;
      if (to > low) this.passed.push({ from: low, to });
    }
    const kept = (indexes: number[]) =>
      empty ? [] : indexes.map((i) => this.log[i]).filter((line) => !this.isSkipped(line));
    return {
      lines: kept(taken),
      edges: {
        prev: low > 0 ? pageCursor('prev', low, entries) : null,
        next: cut ? pageCursor('next', high) : null,
        follow: cut ? null : pageCursor('follow', liveAt),
      },
      anchor: query.kind === 'At' ? kept(taken.filter((i) => i < start)).length : null,
      notices: [
        ...this.skipped.values(),
        ...news.map(({ stream, message }) => ({ code: 'stream-excluded', message: `${nameOf(stream)}: ${message}` })),
      ],
      excluded: [...sent, ...news],
    };
  }

  private isSkipped(line: LogLine): boolean {
    return this.skipped.has(streamKey(line.stream));
  }

  // The log is in time order, so a binary search finds it.
  private firstAtOrAfter(at: string): number {
    return this.firstWhere((timestamp) => compareTimestamps(timestamp, at) >= 0);
  }

  private firstAfter(at: string): number {
    return this.firstWhere((timestamp) => compareTimestamps(timestamp, at) > 0);
  }

  private firstWhere(test: (timestamp: string) => boolean): number {
    let low = 0;
    let high = this.log.length;
    while (low < high) {
      const mid = Math.floor((low + high) / 2);
      if (test(this.log[mid].timestamp)) high = mid;
      else low = mid + 1;
    }
    return low;
  }

  // Excludes each failing instance the follow still reads, in a `stream-excluded` notice that
  // carries the exclusion, as a tail does once its tries are spent.
  private excludeFailing(follower: LogTailer): void {
    this.failing.forEach((exclusion, key) => {
      if (follower.excluded.has(key)) return;
      follower.excluded.add(key);
      const { stream, message } = exclusion;
      follower.send({
        kind: 'Notice',
        notice: { code: 'stream-excluded', message: `${nameOf(stream)}: ${message}`, exclusion },
      });
    });
  }

  // Sends the lines `from`..`to` the follow wants, one stream's batch after another, as the
  // Local-Server's per-stream reads do. An instance the follow excluded sends nothing, even once
  // it recovers.
  private send(follower: LogTailer, from: number, to: number): void {
    const lines = indexRange(from, to)
      .filter(follower.wants)
      .map((i) => this.log[i])
      .filter((line) => !this.isSkipped(line) && !follower.excluded.has(instanceKey(line.stream)));
    this.streams.forEach(({ stream }) => {
      lines.filter((line) => line.stream === stream).forEach((line) => follower.send({ kind: 'Line', line }));
    });
  }

  private addLine(clock: number): void {
    const ms = Math.max(clock, this.lastMs);
    this.lastMs = ms;
    const index = this.log.length;
    const { stream, place } = this.streams[this.turns[index % this.turns.length]];
    this.log.push({
      timestamp: new Date(ms).toISOString(),
      cursor: lineCursor(index),
      message: `fake line ${index} from ${stream.podName}/${stream.containerName}`,
      truncatedBytes: this.truncate[index] ?? 0,
      stream,
      place,
      gap: this.gaps[index] ?? null,
    });
  }
}

// A line's cursor names its index; a page's names the gap before index `p`, so `p` runs
// 0..length, and the edge it came from, and a `prev` the entries it reads before. Each carries a
// prefix nothing else writes.
const lineCursor = (index: number): Cursor => `fake:line:${index}`;
const pageCursor = (edge: 'prev' | 'next' | 'follow', position: number, entries: number[] = []): Cursor =>
  `fake:${edge}:${position}${entries.length > 0 ? `:${entries.join('.')}` : ''}`;

const CURSOR = /^fake:(line|prev|next|follow):(\d+)(?::(\d+(?:\.\d+)*))?$/;

type ParsedCursor = { kind: 'line' | 'prev' | 'next' | 'follow'; index: number; entries: number[] };

function parse(cursor: Cursor): ParsedCursor | null {
  const match = CURSOR.exec(cursor);
  if (!match) return null;
  return {
    kind: match[1] as ParsedCursor['kind'],
    index: Number(match[2]),
    entries: match[3] ? match[3].split('.').map(Number) : [],
  };
}

/** The indexes of line cursors the fake wrote; `refuseSeen` has checked them. */
const lineIndexes = (seen: Cursor[]) => seen.map((cursor) => (parse(cursor) as ParsedCursor).index);

const indexRange = (from: number, to: number) => Array.from({ length: Math.max(to - from, 0) }, (_, k) => from + k);

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => {
    setTimeout(resolve, ms);
  });
}

const streamKey = ({ namespace, podName, containerName, previous }: LogLine['stream']) =>
  `${namespace}/${podName}/${containerName}/${previous}`;

const nameOf = ({ namespace, podName, containerName, previous }: LogLine['stream']) =>
  `${namespace}/${podName}/${containerName}${previous ? ' (previous)' : ''}`;
