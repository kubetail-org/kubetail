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

// How many pods and containers the lines a viewer holds come from, kept by reference counts
// as lines enter and leave the held keys, so a live batch costs what it adds and drops.
import { type CoreRows, type LogLine, containerKey } from '@/lib/log-viewer';

export type StreamCounts = { pods: number; containers: number };

type HeldLines = Pick<CoreRows, 'firstKey' | 'count' | 'lineOfKey'>;

type Held = { line: LogLine; pod: string; container: string };

function bump(counts: Map<string, number>, name: string, by: number) {
  const next = (counts.get(name) ?? 0) + by;
  if (next === 0) counts.delete(name);
  else counts.set(name, next);
}

/** Returns a counter for one landing: call it with the rows each time they may have changed. */
export function createStreamCounter(): (rows: HeldLines) => StreamCounts {
  const held = new Map<number, Held>();
  const pods = new Map<string, number>();
  const containers = new Map<string, number>();
  let first = 0;
  let end = 0;

  const remove = (key: number) => {
    const h = held.get(key);
    if (!h) return;
    held.delete(key);
    bump(pods, h.pod, -1);
    bump(containers, h.container, -1);
  };
  const add = (rows: HeldLines, key: number) => {
    remove(key);
    const line = rows.lineOfKey(key);
    if (!line) return;
    const { stream } = line;
    const h = { line, pod: `${stream.namespace}/${stream.podName}`, container: containerKey(stream) };
    held.set(key, h);
    bump(pods, h.pod, 1);
    bump(containers, h.container, 1);
  };
  // A key a drop freed comes back on another line at the edge it left from, so a key still
  // held may hold a new line, but only in a run from an edge.
  const recheck = (rows: HeldLines, from: number, to: number, step: 1 | -1) => {
    for (let key = from; key !== to && held.get(key)?.line !== rows.lineOfKey(key); key += step) add(rows, key);
  };

  return (rows) => {
    const nextFirst = rows.firstKey;
    const nextEnd = rows.firstKey + rows.count;
    for (let key = first; key < Math.min(end, nextFirst); key += 1) remove(key);
    for (let key = Math.max(first, nextEnd); key < end; key += 1) remove(key);
    const lo = Math.max(first, nextFirst);
    const hi = Math.min(end, nextEnd);
    if (lo < hi) {
      recheck(rows, lo, hi, 1);
      recheck(rows, hi - 1, lo - 1, -1);
    }
    for (let key = nextFirst; key < Math.min(nextEnd, first); key += 1) add(rows, key);
    for (let key = Math.max(nextFirst, end); key < nextEnd; key += 1) add(rows, key);
    first = nextFirst;
    end = nextEnd;
    return { pods: pods.size, containers: containers.size };
  };
}
