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

import { fireEvent, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { mockTauriCore } from '@/test-utils';

const { invokeMock, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

const { useAppShortcuts } = await import('./app-shortcuts');

beforeEach(() => {
  invokeMock.mockReset();
  invokeMock.mockResolvedValue(undefined);
});

describe('useAppShortcuts', () => {
  it('invokes new_window on Ctrl+N', async () => {
    renderHook(() => useAppShortcuts());
    fireEvent.keyDown(window, { key: 'n', ctrlKey: true });
    await waitFor(() => expect(invokeMock).toHaveBeenCalledWith('new_window'));
  });

  it('invokes quit on Ctrl+Q', async () => {
    renderHook(() => useAppShortcuts());
    fireEvent.keyDown(window, { key: 'q', ctrlKey: true });
    await waitFor(() => expect(invokeMock).toHaveBeenCalledWith('quit'));
  });

  it('also accepts the Cmd (meta) modifier', async () => {
    renderHook(() => useAppShortcuts());
    fireEvent.keyDown(window, { key: 'n', metaKey: true });
    await waitFor(() => expect(invokeMock).toHaveBeenCalledWith('new_window'));
  });

  it('ignores plain keypresses without a modifier', () => {
    renderHook(() => useAppShortcuts());
    fireEvent.keyDown(window, { key: 'n' });
    expect(invokeMock).not.toHaveBeenCalled();
  });

  it('ignores any other key with a modifier', () => {
    renderHook(() => useAppShortcuts());
    const event = new KeyboardEvent('keydown', { key: 'w', ctrlKey: true, cancelable: true });
    window.dispatchEvent(event);
    expect(event.defaultPrevented).toBe(false);
    expect(invokeMock).not.toHaveBeenCalled();
  });

  it('registers nothing while disabled', () => {
    renderHook(() => useAppShortcuts(false));
    fireEvent.keyDown(window, { key: 'q', ctrlKey: true });
    expect(invokeMock).not.toHaveBeenCalled();
  });
});
