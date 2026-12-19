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

import { act, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { mockMatchMedia, mockTauriCore, mockTauriEvent } from '@/test-utils';

const { invokeMock, factory: coreFactory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => coreFactory());

const { emitEvent, factory: eventFactory } = mockTauriEvent();
vi.mock('@tauri-apps/api/event', () => eventFactory());

const { ThemeProvider, applyPreference, readInjectedPreference, useColorScheme } = await import('@/lib/theme');
const { onError } = await import('@/lib/error-bus');

beforeEach(() => {
  document.documentElement.classList.remove('dark');
  invokeMock.mockReset();
  invokeMock.mockResolvedValue(undefined);
});

// The injected global is per-window state; each test sets what it needs.
afterEach(() => {
  delete window.__KUBETAIL_DESKTOP_SETTINGS__;
});

describe('readInjectedPreference', () => {
  it('reads the host-injected preference', () => {
    window.__KUBETAIL_DESKTOP_SETTINGS__ = { schemaVersion: 1, colorSchemePreference: 'dark' };
    expect(readInjectedPreference()).toBe('dark');
  });

  it('defaults to system when the global is absent', () => {
    expect(readInjectedPreference()).toBe('system');
  });

  it('defaults to system for an unknown value', () => {
    window.__KUBETAIL_DESKTOP_SETTINGS__ = { schemaVersion: 1, colorSchemePreference: 'chartreuse' };
    expect(readInjectedPreference()).toBe('system');
  });
});

describe('applyPreference', () => {
  it('adds the dark class for the dark preference', () => {
    mockMatchMedia(false);
    applyPreference('dark');
    expect(document.documentElement.classList.contains('dark')).toBe(true);
  });

  it('removes the dark class for the light preference', () => {
    mockMatchMedia(true);
    document.documentElement.classList.add('dark');
    applyPreference('light');
    expect(document.documentElement.classList.contains('dark')).toBe(false);
  });

  it('follows the OS for the system preference', () => {
    mockMatchMedia(true);
    applyPreference('system');
    expect(document.documentElement.classList.contains('dark')).toBe(true);
  });
});

function Harness() {
  const { preference, setPreference } = useColorScheme();
  return (
    <div>
      <span data-testid="preference">{preference}</span>
      <button type="button" onClick={() => setPreference('dark')}>
        dark
      </button>
      <button type="button" onClick={() => setPreference('light')}>
        light
      </button>
    </div>
  );
}

function renderProvider() {
  return render(
    <ThemeProvider>
      <Harness />
    </ThemeProvider>,
  );
}

describe('ThemeProvider', () => {
  it('initializes from the host-injected preference', () => {
    mockMatchMedia(false);
    window.__KUBETAIL_DESKTOP_SETTINGS__ = { schemaVersion: 1, colorSchemePreference: 'dark' };
    renderProvider();
    expect(document.documentElement.classList.contains('dark')).toBe(true);
    expect(screen.getByTestId('preference').textContent).toBe('dark');
  });

  it('applies an explicit choice and persists it through the host', async () => {
    mockMatchMedia(false);
    renderProvider();
    act(() => screen.getByText('dark').click());
    expect(document.documentElement.classList.contains('dark')).toBe(true);
    expect(screen.getByTestId('preference').textContent).toBe('dark');
    await waitFor(() =>
      expect(invokeMock).toHaveBeenCalledWith('update_desktop_settings', { patch: { colorSchemePreference: 'dark' } }),
    );
  });

  // Writes that settle when the test says. The catch-up read finds no preference.
  function heldWrites() {
    const writes: { resolve: () => void; reject: (error: Error) => void }[] = [];
    invokeMock.mockImplementation((cmd: string) => {
      if (cmd !== 'update_desktop_settings') return Promise.resolve(undefined);
      return new Promise<void>((resolve, reject) => {
        writes.push({ resolve, reject });
      });
    });
    return writes;
  }

  const shown = () => screen.getByTestId('preference').textContent;

  it('reports a refused write and shows the saved scheme', async () => {
    mockMatchMedia(false);
    window.__KUBETAIL_DESKTOP_SETTINGS__ = { schemaVersion: 1, colorSchemePreference: 'light' };
    const writes = heldWrites();
    const failedWrites: (string | undefined)[] = [];
    const unsubscribe = onError((e) => failedWrites.push(e.failedWrite));
    renderProvider();
    act(() => screen.getByText('dark').click());
    expect(shown()).toBe('dark');
    await act(async () => writes[0].reject(new Error('disk full')));
    unsubscribe();
    expect(failedWrites).toHaveLength(1);
    expect(failedWrites[0]).toBeDefined();
    expect(shown()).toBe('light');
    expect(document.documentElement.classList.contains('dark')).toBe(false);
  });

  it('keeps a saved choice whose broadcast never arrives, and reports nothing', async () => {
    mockMatchMedia(false);
    const writes = heldWrites();
    const errors: unknown[] = [];
    const unsubscribe = onError((e) => errors.push(e));
    renderProvider();
    act(() => screen.getByText('dark').click());
    await act(async () => writes[0].resolve());
    unsubscribe();
    expect(errors).toEqual([]);
    expect(shown()).toBe('dark');
    emitEvent('desktop-settings-updated', { schemaVersion: 1, colorSchemePreference: 'light' });
    expect(shown()).toBe('light');
  });

  it("settles a choice by its own broadcast, then follows a later window's choice", async () => {
    mockMatchMedia(false);
    const writes = heldWrites();
    renderProvider();
    act(() => screen.getByText('dark').click());
    emitEvent('desktop-settings-updated', { schemaVersion: 1, colorSchemePreference: 'dark' });
    expect(shown()).toBe('dark');
    // Another window saves Light before this window's write returns.
    emitEvent('desktop-settings-updated', { schemaVersion: 1, colorSchemePreference: 'light' });
    await act(async () => writes[0].resolve());
    expect(shown()).toBe('light');
  });

  it('lets only the latest choice settle, even when an earlier one had its value', async () => {
    mockMatchMedia(false);
    const writes = heldWrites();
    renderProvider();
    act(() => screen.getByText('dark').click());
    act(() => screen.getByText('light').click());
    act(() => screen.getByText('dark').click());
    await act(async () => writes[0].reject(new Error('disk full')));
    expect(shown()).toBe('dark');
  });

  it('does not let an earlier refused choice undo a later one', async () => {
    mockMatchMedia(false);
    const writes = heldWrites();
    renderProvider();
    act(() => screen.getByText('dark').click());
    act(() => screen.getByText('light').click());
    await act(async () => writes[0].reject(new Error('disk full')));
    expect(shown()).toBe('light');
  });

  it('does not let an earlier saved choice undo a later pending one', async () => {
    mockMatchMedia(false);
    const writes = heldWrites();
    renderProvider();
    act(() => screen.getByText('dark').click());
    act(() => screen.getByText('light').click());
    emitEvent('desktop-settings-updated', { schemaVersion: 1, colorSchemePreference: 'dark' });
    await act(async () => writes[0].resolve());
    expect(shown()).toBe('light');
    await act(async () => writes[1].reject(new Error('disk full')));
    expect(shown()).toBe('dark');
  });

  it("falls back to another window's choice saved while its own write was refused", async () => {
    mockMatchMedia(false);
    window.__KUBETAIL_DESKTOP_SETTINGS__ = { schemaVersion: 1, colorSchemePreference: 'light' };
    const writes = heldWrites();
    renderProvider();
    act(() => screen.getByText('dark').click());
    emitEvent('desktop-settings-updated', { schemaVersion: 1, colorSchemePreference: 'system' });
    expect(shown()).toBe('dark');
    await act(async () => writes[0].reject(new Error('disk full')));
    expect(shown()).toBe('system');
  });

  it('hands its readers the same value while the preference stands still', () => {
    mockMatchMedia(false);
    const seen: unknown[] = [];
    function Reader() {
      seen.push(useColorScheme());
      return null;
    }
    const { rerender } = render(
      <ThemeProvider>
        <Reader />
      </ThemeProvider>,
    );
    rerender(
      <ThemeProvider>
        <Reader />
      </ThemeProvider>,
    );
    expect(seen).toHaveLength(2);
    expect(seen[1]).toBe(seen[0]);
  });

  it('follows desktop-settings-updated events (cross-window sync)', () => {
    mockMatchMedia(false);
    renderProvider();
    expect(screen.getByTestId('preference').textContent).toBe('system');
    emitEvent('desktop-settings-updated', { schemaVersion: 1, colorSchemePreference: 'dark' });
    expect(document.documentElement.classList.contains('dark')).toBe(true);
    expect(screen.getByTestId('preference').textContent).toBe('dark');
  });

  it('ignores events with an unknown preference', () => {
    mockMatchMedia(false);
    window.__KUBETAIL_DESKTOP_SETTINGS__ = { schemaVersion: 1, colorSchemePreference: 'dark' };
    renderProvider();
    emitEvent('desktop-settings-updated', { schemaVersion: 1, colorSchemePreference: 'chartreuse' });
    expect(screen.getByTestId('preference').textContent).toBe('dark');
  });

  it('re-applies when the OS scheme flips while on system', () => {
    const setDark = mockMatchMedia(false);
    renderProvider();
    expect(document.documentElement.classList.contains('dark')).toBe(false);
    setDark(true);
    expect(document.documentElement.classList.contains('dark')).toBe(true);
  });

  it('ignores OS changes once an explicit choice is made', () => {
    const setDark = mockMatchMedia(false);
    renderProvider();
    act(() => screen.getByText('dark').click());
    setDark(false);
    expect(document.documentElement.classList.contains('dark')).toBe(true);
  });
});
