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

import { describe, expect, it, vi } from 'vitest';

import type { LogLine } from '@/lib/log-viewer';

import { createStreamCounter } from './log-stream-counts';

function line(podName: string, containerName = 'main', namespace = 'default'): LogLine {
  return { stream: { namespace, podName, containerName, previous: false } } as LogLine;
}

// Held lines at keys from `firstKey`, as the core's rows give them.
function rows(firstKey: number, lines: LogLine[]) {
  const lineOfKey = vi.fn((key: number) => lines[key - firstKey]);
  return { firstKey, count: lines.length, lineOfKey };
}

describe('createStreamCounter', () => {
  it('counts the distinct pods and containers held', () => {
    const count = createStreamCounter();
    expect(count(rows(0, []))).toEqual({ pods: 0, containers: 0 });
    expect(count(rows(0, [line('a'), line('a', 'sidecar'), line('b'), line('a', 'main', 'other')]))).toEqual({
      pods: 3,
      containers: 4,
    });
  });

  it('reads only the lines that enter or leave, and the edges', () => {
    const count = createStreamCounter();
    const lines = Array.from({ length: 100 }, (_, i) => line(`p${i % 3}`));
    count(rows(0, lines));
    const next = rows(1, [...lines.slice(1), line('p3')]);
    expect(count(next)).toEqual({ pods: 4, containers: 4 });
    expect(next.lineOfKey.mock.calls.length).toBeLessThan(5);
  });

  it('counts nothing for a key the rows hold no line at', () => {
    const count = createStreamCounter();
    expect(count({ firstKey: 0, count: 2, lineOfKey: (key) => (key === 0 ? line('a') : undefined) })).toEqual({
      pods: 1,
      containers: 1,
    });
  });

  it('lets a stream go when its last line is dropped', () => {
    const count = createStreamCounter();
    count(rows(0, [line('a'), line('b'), line('b')]));
    expect(count(rows(1, [line('b'), line('b')]))).toEqual({ pods: 1, containers: 1 });
  });

  it('recounts a key that came back on another line at either edge', () => {
    const count = createStreamCounter();
    const b = line('b');
    count(rows(0, [line('a'), b, line('c')]));
    expect(count(rows(0, [line('b'), b, line('b')]))).toEqual({ pods: 1, containers: 1 });
  });

  it('counts afresh after a jump that holds none of the same keys', () => {
    const count = createStreamCounter();
    count(rows(0, [line('a'), line('b')]));
    expect(count(rows(10, [line('c')]))).toEqual({ pods: 1, containers: 1 });
    expect(count(rows(-5, [line('d'), line('e')]))).toEqual({ pods: 2, containers: 2 });
  });
});
