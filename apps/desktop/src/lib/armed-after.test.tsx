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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useArmedAfter } from '@/lib/armed-after';

function Probe({ ms }: { ms: number }) {
  return <p>{String(useArmedAfter(ms))}</p>;
}

const armed = () => screen.getByRole('paragraph').textContent;

describe('useArmedAfter', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it('arms the wait after it mounts', async () => {
    render(<Probe ms={500} />);
    await act(() => vi.advanceTimersByTimeAsync(499));
    expect(armed()).toBe('false');
    await act(() => vi.advanceTimersByTimeAsync(1));
    expect(armed()).toBe('true');
  });

  it('waits again when the window takes focus', async () => {
    render(<Probe ms={500} />);
    await act(() => vi.advanceTimersByTimeAsync(600));
    expect(armed()).toBe('true');

    act(() => {
      window.dispatchEvent(new FocusEvent('focus'));
    });
    expect(armed()).toBe('false');
    await act(() => vi.advanceTimersByTimeAsync(499));
    expect(armed()).toBe('false');
    await act(() => vi.advanceTimersByTimeAsync(1));
    expect(armed()).toBe('true');
  });

  it('arms at once with no wait', () => {
    render(<Probe ms={0} />);
    expect(armed()).toBe('true');
  });

  it('stops waiting once unmounted', async () => {
    const { unmount } = render(<Probe ms={500} />);
    unmount();
    await act(() => vi.advanceTimersByTimeAsync(600));
    expect(vi.getTimerCount()).toBe(0);
  });
});
