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

import { render } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import { DEFAULT_TIMESTAMP_STYLE } from '@/lib/timestamp-format';

vi.mock('@/lib/timestamp-settings', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/timestamp-settings')>()),
  useTimestampStyle: () => ({ ...DEFAULT_TIMESTAMP_STYLE, timezone: 'Asia/Tokyo', format: 'RFC_3339' }),
}));

const { AnchorLine } = await import('./anchor-line');

const text = (anchor: Parameters<typeof AnchorLine>[0]['anchor']) =>
  render(<AnchorLine anchor={anchor} />).container.textContent;

describe('AnchorLine', () => {
  it('names each edge, and the moment in the window’s style', () => {
    expect(text({ kind: 'Head', at: null })).toBe('from the start');
    expect(text({ kind: 'Tail', at: null })).toBe('at the newest line');
    expect(text({ kind: 'At', at: '2026-10-08T14:02:00Z' })).toBe('from 2026-10-08 23:02:00.000+09:00');
    expect(text({ kind: 'At', at: null })).toBe('from ');
  });

  it('spells out an anchor time it cannot read', () => {
    expect(text({ kind: 'At', at: 'soon\u202e' })).toBe('from soon\\u{202E}');
  });
});
