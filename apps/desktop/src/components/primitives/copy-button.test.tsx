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

import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { onError, type AppError } from '@/lib/error-bus';

import { CopyButton } from './copy-button';

// A clipboard whose writes settle when the test says.
function heldClipboard() {
  const writes: { resolve: () => void; reject: (error: Error) => void }[] = [];
  const writeText = vi.fn(
    () =>
      new Promise<void>((resolve, reject) => {
        writes.push({ resolve, reject });
      }),
  );
  Object.assign(navigator, { clipboard: { writeText } });
  return writes;
}

describe('CopyButton', () => {
  beforeEach(() => {
    Object.assign(navigator, { clipboard: { writeText: vi.fn().mockResolvedValue(undefined) } });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('copies its text and says so once the write lands', async () => {
    const writes = heldClipboard();
    render(<CopyButton text="kubectl get pods" label="Copy message" />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy message' }));
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith('kubectl get pods');
    expect(screen.getByRole('button', { name: 'Copy message' })).toBeInTheDocument();
    await act(async () => writes[0].resolve());
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument();
  });

  it('clears the check when a repeat copy is refused', async () => {
    const writes = heldClipboard();
    render(<CopyButton text="x" label="Copy message" />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy message' }));
    await act(async () => writes[0].resolve());
    fireEvent.click(screen.getByRole('button', { name: 'Copied' }));
    await act(async () => writes[1].reject(new Error('denied')));
    expect(screen.getByRole('button', { name: 'Copy message' })).toBeInTheDocument();
  });

  it('shows no check while a repeat copy is pending', async () => {
    const writes = heldClipboard();
    render(<CopyButton text="x" label="Copy message" />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy message' }));
    await act(async () => writes[0].resolve());
    fireEvent.click(screen.getByRole('button', { name: 'Copied' }));
    expect(screen.getByRole('button', { name: 'Copy message' })).toBeInTheDocument();
    await act(async () => writes[1].resolve());
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument();
  });

  it('shows no check once the text has changed from what it copied', async () => {
    const writes = heldClipboard();
    const { rerender } = render(<CopyButton text="kind: Pod" label="Copy code" />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy code' }));
    rerender(<CopyButton text={'kind: Pod\nmetadata:'} label="Copy code" />);
    await act(async () => writes[0].resolve());
    expect(screen.getByRole('button', { name: 'Copy code' })).toBeInTheDocument();
  });

  it('lets only the latest click decide the icon', async () => {
    const writes = heldClipboard();
    render(<CopyButton text="x" label="Copy message" />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy message' }));
    fireEvent.click(screen.getByRole('button', { name: 'Copy message' }));
    await act(async () => writes[1].reject(new Error('denied')));
    await act(async () => writes[0].resolve());
    expect(screen.getByRole('button', { name: 'Copy message' })).toBeInTheDocument();
  });

  it('shows no check and reports a failed write when the clipboard refuses', async () => {
    Object.assign(navigator, { clipboard: { writeText: vi.fn().mockRejectedValue(new Error('denied')) } });
    const seen: AppError[] = [];
    const unsubscribe = onError((e) => seen.push(e));
    render(<CopyButton text="x" label="Copy message" />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy message' }));
    await waitFor(() => expect(seen).toHaveLength(1));
    unsubscribe();
    expect(seen[0].failedWrite).toBeDefined();
    expect(screen.getByRole('button', { name: 'Copy message' })).toBeInTheDocument();
  });

  it('shows the check for 1.5 seconds after the latest click', async () => {
    vi.useFakeTimers();
    const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
    // Each click's write lands before the clock moves on.
    const click = (name: string) => act(async () => fireEvent.click(screen.getByRole('button', { name })));
    render(<CopyButton text="x" label="Copy message" />);
    await click('Copy message');
    await advance(1000);
    await click('Copied');
    await advance(1000);
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument();
    await advance(500);
    expect(screen.getByRole('button', { name: 'Copy message' })).toBeInTheDocument();
  });

  it('copies nothing while disabled', () => {
    render(<CopyButton text="x" label="Copy message" disabled />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy message' }));
    expect(navigator.clipboard.writeText).not.toHaveBeenCalled();
  });
});
