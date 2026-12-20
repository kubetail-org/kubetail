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
import { afterEach, describe, expect, it, vi } from 'vitest';

import { DEFAULT_TIMESTAMP_STYLE, type TimestampStyle } from '@/lib/timestamp-format';

import { AbsoluteTime } from './absolute-time';

// A locale form with right-to-left marks, which the test machine's own locale may not write.
const MARKED = '\u200f20\u200f/12\u200f/2026, 09:38:01.442';
vi.mock('@/lib/timestamp-format', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/timestamp-format')>();
  return {
    ...actual,
    formatTimestamp: (timestamp: string, style: TimestampStyle) =>
      style.format === 'LOCALE' && actual.isReadableTime(timestamp) ? MARKED : actual.formatTimestamp(timestamp, style),
  };
});

afterEach(() => {
  vi.useRealTimers();
});

const AT = '2026-12-20T09:38:01.442123456Z';
const tokyo = { ...DEFAULT_TIMESTAMP_STYLE, timezone: 'Asia/Tokyo', precision: 6 };

describe('AbsoluteTime', () => {
  it('writes a time in full as the style says', () => {
    const { container } = render(<AbsoluteTime timestamp={AT} style={tokyo} />);
    expect(container.textContent).toBe('2026-12-20T18:38:01.442123+09:00');
  });

  it('writes its time of day when short', () => {
    // The same day in Tokyo, so the date is left out.
    vi.useFakeTimers({ now: new Date('2026-12-20T10:00:00Z'), toFake: ['Date'] });
    const { container } = render(<AbsoluteTime timestamp={AT} style={tokyo} short />);
    expect(container.textContent).toBe('18:38:01.442123+09:00');
  });

  it('draws the locale form as written, its direction marks unmarked', () => {
    const style = { ...DEFAULT_TIMESTAMP_STYLE, format: 'LOCALE' as const };
    const { container } = render(<AbsoluteTime timestamp={AT} style={style} />);
    expect(container.textContent).toBe(MARKED);
    expect(container.querySelector('mark')).toBeNull();
  });

  it('spells out a time it cannot read, in full or short', () => {
    for (const short of [false, true]) {
      const { container, unmount } = render(
        <AbsoluteTime timestamp={'soon\u202e'} style={DEFAULT_TIMESTAMP_STYLE} short={short} />,
      );
      expect(container).toHaveTextContent('soon\\u{202E}');
      unmount();
    }
  });
});
