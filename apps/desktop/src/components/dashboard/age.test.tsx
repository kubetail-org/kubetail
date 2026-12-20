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

import { act, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

vi.mock('@/lib/timestamp-settings', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/timestamp-settings')>()),
  useTimestampStyle: () => ({ timezone: 'Asia/Tokyo', format: 'RFC_3339', precision: 3 }),
}));

const { Age, ageSortValue } = await import('./age');

afterEach(() => vi.useRealTimers());

describe('Age', () => {
  it('draws the largest unit alone, and ticks', () => {
    vi.useFakeTimers();
    vi.setSystemTime(Date.parse('2026-07-20T10:00:00Z'));
    render(<Age timestamp="2026-07-20T09:59:15Z" />);
    expect(screen.getByText('45s').parentElement).toHaveClass('text-xs', 'text-muted-foreground');
    // Each tick schedules the next as it draws.
    for (let i = 0; i < 20; i += 1) {
      act(() => {
        vi.advanceTimersByTime(1000);
      });
    }
    expect(screen.getByText('1m')).toBeInTheDocument();
  });

  it('titles the age with its time in the window’s style', () => {
    render(<Age timestamp="2026-07-20T09:59:15Z" />);
    expect(screen.getByTitle('2026-07-20 18:59:15.000+09:00')).toBeInTheDocument();
  });

  it('titles the dash of a time it cannot read with the time spelled out', () => {
    const { container } = render(<Age timestamp={'soon\u202e'} />);
    expect(container.firstElementChild).toHaveTextContent('—');
    expect(container.firstElementChild).toHaveAttribute('title', 'soon\\u{202E}');
  });

  it('draws an untitled dash for no time, and for a field that holds no string', () => {
    for (const timestamp of [null, '', 42 as unknown as string]) {
      const { container, unmount } = render(<Age timestamp={timestamp} />);
      expect(container.firstElementChild).toHaveTextContent('—');
      expect(container.firstElementChild).not.toHaveAttribute('title');
      unmount();
    }
  });

  it('draws a dash for no time or one that did not parse, in the caller’s style', () => {
    for (const timestamp of [null, 'soon']) {
      const { container, unmount } = render(<Age timestamp={timestamp} className="text-sm" />);
      expect(container.firstElementChild).toHaveTextContent('—');
      expect(container.firstElementChild).toHaveClass('text-sm');
      unmount();
    }
  });
});

describe('ageSortValue', () => {
  it('sorts the youngest first, and a missing time last', () => {
    expect(ageSortValue(2)).toBeLessThan(ageSortValue(1)!);
    expect(ageSortValue(Number.NaN)).toBeUndefined();
  });
});
