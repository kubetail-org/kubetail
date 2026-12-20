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

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { lineTime, lineTimestamp } from './line-time';

// Built in local time, since `lineTime` draws local time.
const local = (...parts: [number, number, number, number, number, number, number]) => new Date(...parts).toISOString();

describe('lineTimestamp', () => {
  it('writes ISO 8601 in UTC to the millisecond', () => {
    expect(lineTimestamp('2026-12-20T09:38:01.442Z')).toBe('2026-12-20T09:38:01.442Z');
  });

  it('converts an offset to UTC', () => {
    expect(lineTimestamp('2026-12-20T09:38:01.442+03:00')).toBe('2026-12-20T06:38:01.442Z');
  });

  it('keeps three of nine fraction digits', () => {
    expect(lineTimestamp('2026-12-20T09:38:01.442123456Z')).toBe('2026-12-20T09:38:01.442Z');
  });

  it('pads a time with no fraction to three digits', () => {
    expect(lineTimestamp('2026-12-20T09:38:01Z')).toBe('2026-12-20T09:38:01.000Z');
  });
});

describe('lineTime', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 20, 12, 0, 0));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('writes the time alone for a line from today', () => {
    expect(lineTime(local(2026, 11, 20, 9, 38, 1, 442))).toBe('09:38:01.442');
  });

  it('puts the date before a time from another day', () => {
    expect(lineTime(local(2026, 11, 19, 23, 59, 59, 5))).toBe('Dec 19 23:59:59.005');
  });

  it('keeps three of nine fraction digits', () => {
    expect(lineTime(local(2026, 11, 20, 9, 38, 1, 442).replace(/Z$/, '123456Z'))).toBe('09:38:01.442');
  });
});
