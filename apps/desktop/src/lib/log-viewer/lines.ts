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
import { DoubleTailedArray } from './double-tailed-array';
import type { Cursor, LogLine } from './types';

/** Orders two RFC 3339 timestamps as instants, whatever offset each is written in. */
export function compareTimestamps(a: string, b: string): number {
  const x = instant(a);
  const y = instant(b);
  if (x.seconds !== y.seconds) return x.seconds < y.seconds ? -1 : 1;
  if (x.fraction === y.fraction) return 0;
  return x.fraction < y.fraction ? -1 : 1;
}

// The seconds, the fraction and the offset (`Z` or `±HH:MM`).
const RFC3339 = /^(.{19})(?:\.(\d+))?(.*)$/;

// `Date.parse` cuts a fraction to milliseconds, so it reads the whole seconds with the offset,
// and the fraction, padded to nine digits, orders as text.
function instant(timestamp: string): { seconds: number; fraction: string } {
  const [, seconds = '', fraction = '', offset = ''] = RFC3339.exec(timestamp) ?? [];
  return { seconds: Date.parse(seconds + offset), fraction: fraction.padEnd(9, '0') };
}

/** The nanosecond before a stamp, RFC 3339 in UTC with nine fraction digits. */
export function previousNanosecond(timestamp: string): string {
  const { seconds, fraction } = instant(timestamp);
  const nanos = Number(fraction);
  const whole = nanos === 0 ? seconds - 1000 : seconds;
  const rest = nanos === 0 ? 999_999_999 : nanos - 1;
  return `${new Date(whole).toISOString().slice(0, 19)}.${String(rest).padStart(9, '0')}Z`;
}

/** A line's container instance as the server keys `seen` and an exclusion: the runtime's id alone may repeat across containers. */
export function instanceKey({ namespace, podName, containerName, instance }: LogLine['stream']): string {
  return `${namespace}/${podName}/${containerName}/${instance ?? ''}`;
}

// What the window holds: the lines in the order the client answered them, and every
// held line's key by its cursor. A line whose cursor is held is a repeat — what a page or a
// reopened follow sends again at the edge it went on from — and is dropped, unless its batch
// gives its instance a hole at its timestamp: a read that gives a timestamp again after a
// rotation puts a hole on its oldest line and may reuse held cursors, so each line of it
// takes the held line's place and key.
export class Lines {
  private items = new DoubleTailedArray<LogLine>();

  private held = new Map<Cursor, number>();

  get length(): number {
    return this.items.length;
  }

  /** Starts over with key 0 at the index `zeroAt`, kept within the lines. */
  reset(lines: readonly LogLine[], zeroAt: number): void {
    const zero = Math.max(Math.min(zeroAt, lines.length - 1), 0);
    this.items = new DoubleTailedArray<LogLine>();
    this.held = new Map<Cursor, number>();
    // The lines before `zero` go in as a prepend, which keys them below 0.
    this.prepend(lines.slice(0, zero));
    this.append(lines.slice(zero));
  }

  /**
   * Adds the lines not held, each once, after the last. Answers how many it added; a line put in a
   * held line's place is not one. `holes` are those of lines appended earlier in the same batch.
   */
  append(lines: readonly LogLine[], holes: readonly LogLine[] = []): number {
    const fresh = this.fresh(lines, holes);
    this.items.append(fresh);
    this.hold(fresh, this.length - fresh.length);
    return fresh.length;
  }

  /** Adds the lines not held, each once and in their own order, before the first. Answers how many it added; a line put in a held line's place is not one. */
  prepend(lines: readonly LogLine[]): number {
    const fresh = this.fresh(lines);
    this.items.prepend(fresh);
    this.hold(fresh, 0);
    return fresh.length;
  }

  /** Drops the first `n` lines, or all of them, and lets go of their cursors. Answers the lines dropped, in order. */
  dropFirst(n: number): LogLine[] {
    return this.forget(this.items.dropFirst(n));
  }

  /** Drops the last `n` lines, or all of them, and lets go of their cursors. Answers the lines dropped, in order. */
  dropLast(n: number): LogLine[] {
    return this.forget(this.items.dropLast(n));
  }

  at(index: number): LogLine {
    return this.items.at(index);
  }

  keyAt(index: number): number {
    return this.items.keyAt(index);
  }

  indexOfKey(key: number): number {
    return this.items.indexOfKey(key);
  }

  first(): LogLine | undefined {
    return this.items.first();
  }

  last(): LogLine | undefined {
    return this.items.last();
  }

  forEach(fn: (line: LogLine) => void): void {
    for (let i = 0; i < this.length; i += 1) fn(this.items.at(i));
  }

  private forget(lines: LogLine[]): LogLine[] {
    lines.forEach((line) => this.held.delete(line.cursor));
    return lines;
  }

  private hold(added: readonly LogLine[], from: number): void {
    added.forEach((line, i) => this.held.set(line.cursor, this.items.keyAt(from + i)));
  }

  // The lines not held, each cursor once. A repeat, of a held line or of one earlier in the
  // batch, that its batch gives a hole at its instance's timestamp takes that line's place.
  private fresh(lines: readonly LogLine[], earlier: readonly LogLine[] = []): LogLine[] {
    const holes = [...earlier, ...lines.filter((line) => line.gap !== null)];
    const fresh: LogLine[] = [];
    const added = new Map<Cursor, number>();
    lines.forEach((line) => {
      const replaces = holes.some((hole) => sameMoment(hole, line));
      const key = this.held.get(line.cursor);
      const at = added.get(line.cursor);
      if (key !== undefined) {
        if (replaces) this.items.set(this.items.indexOfKey(key), line);
      } else if (at !== undefined) {
        if (replaces) fresh[at] = line;
      } else {
        added.set(line.cursor, fresh.length);
        fresh.push(line);
      }
    });
    return fresh;
  }
}

// Whether two lines are of one instance at one timestamp.
function sameMoment(a: LogLine, b: LogLine): boolean {
  return instanceKey(a.stream) === instanceKey(b.stream) && compareTimestamps(a.timestamp, b.timestamp) === 0;
}
