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

import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@/lib/timestamp-settings', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/timestamp-settings')>()),
  useTimestampStyle: () => ({ timezone: 'Asia/Tokyo', format: 'RFC_3339', precision: 3 }),
}));

const { SeenRow } = await import('./seen-row');

const NOW = Date.parse('2026-11-22T11:14:00Z');

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(NOW);
});
afterEach(() => vi.useRealTimers());

const show = (timestamp: string | null) =>
  render(
    <dl>
      <SeenRow label="Created" timestamp={timestamp} />
    </dl>,
  );

const value = () => screen.getByText('Created').nextElementSibling!;

describe('SeenRow', () => {
  it('draws the moment in the window’s style, and how long ago it was', () => {
    show('2026-11-22T09:14:00Z');
    expect(value()).toHaveTextContent('2026-11-22 18:14:00.000+09:00 · 2h ago');
  });

  it('titles the moment with its age as the pointer arrives', () => {
    show('2026-11-22T09:04:00Z');
    expect(value()).toHaveAttribute('title', '2026-11-22 18:04:00.000+09:00');
    fireEvent.pointerEnter(value());
    expect(value()).toHaveAttribute('title', '2026-11-22 18:04:00.000+09:00 · 130m ago');
  });

  it('spells out a moment it cannot read, in its text and its title', () => {
    show('soon\u202e');
    expect(value()).toHaveTextContent('soon\\u{202E}');
    expect(value()).not.toHaveTextContent('ago');
    expect(value()).toHaveAttribute('title', 'soon\\u{202E}');
  });

  it('dashes a missing moment', () => {
    show(null);
    expect(value()).toHaveTextContent('—');
  });
});
