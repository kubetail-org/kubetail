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

import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { onError } from '@/lib/error-bus';
import { storageKey } from '@/lib/storage-key';
import { mockTauriCore } from '@/test-utils';

const { invokeMock, channels, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

const { installUpdate, openReleasePage, readOffer, useShownUpdateOffer, useUpdateOffer } =
  await import('./update-offer');

// Helpers -------------------------------------------------------------

// Tauri's channel hands its callback the parsed frame.
const send = (frame: unknown) => act(() => channels.at(-1)!.onmessage!(frame as string));

beforeEach(() => {
  localStorage.clear();
  invokeMock.mockReset();
  invokeMock.mockResolvedValue(undefined);
});

// Tests ---------------------------------------------------------------

describe('readOffer', () => {
  it.each([
    ['a Linux offer', { version: '1.2.3', action: 'Download' }, { version: '1.2.3', action: 'Download' }],
    ['an install offer', { version: '10.0.12', action: 'Install' }, { version: '10.0.12', action: 'Install' }],
    ['no offer', null, null],
    [
      'a version of u64 numbers',
      { version: '1.0.18446744073709551615', action: 'Install' },
      { version: '1.0.18446744073709551615', action: 'Install' },
    ],
    ['a number past a u64', { version: '1.0.18446744073709551616', action: 'Install' }, null],
    ['a number with a leading zero', { version: '01.2.3', action: 'Download' }, null],
    ['a pre-release', { version: '1.2.3-rc.1', action: 'Download' }, null],
    ['a version with markup', { version: '1.2.3<b>', action: 'Download' }, null],
    ['a version with a reordering character', { version: '1.2.‮3', action: 'Download' }, null],
    ['an action this build lacks', { version: '1.2.3', action: 'Uninstall' }, null],
    ['no version', { action: 'Download' }, null],
    ['a string', '1.2.3', null],
  ])('reads %s', (_, frame, want) => {
    expect(readOffer(frame)).toEqual(want);
  });
});

describe('useUpdateOffer', () => {
  it('is undefined until the host’s first frame, then each frame it sends while mounted', () => {
    const { result, unmount } = renderHook(() => useUpdateOffer());
    expect(result.current).toBeUndefined();
    const channel = channels.at(-1)!;
    expect(invokeMock).toHaveBeenCalledWith('update_offer_state_watch', { channel });

    send(null);
    expect(result.current).toBeNull();
    send({ version: '1.2.3', action: 'Download' });
    expect(result.current).toEqual({ version: '1.2.3', action: 'Download' });
    send({ version: 'not a version', action: 'Download' });
    expect(result.current).toBeNull();

    unmount();
    channel.onmessage!({ version: '1.2.4', action: 'Download' } as unknown as string);
  });

  it('reports a watch the host refused', async () => {
    const reported = vi.fn();
    const stop = onError(reported);
    invokeMock.mockRejectedValue('denied');
    renderHook(() => useUpdateOffer());
    await waitFor(() => expect(reported).toHaveBeenCalledOnce());
    stop();
  });
});

describe('useShownUpdateOffer', () => {
  const dismissedKey = (version: string) => storageKey(`update-dismissed-${version}`);
  const storageEvent = (key: string | null) =>
    act(() => void window.dispatchEvent(new StorageEvent('storage', { key })));

  it('hides a dismissed version for good and shows a newer one', () => {
    const { result, unmount } = renderHook(() => useShownUpdateOffer());
    send({ version: '1.2.3', action: 'Download' });
    expect(result.current[0]).toEqual({ version: '1.2.3', action: 'Download' });

    act(() => result.current[1]());
    expect(result.current[0]).toBeNull();
    expect(localStorage.getItem(dismissedKey('1.2.3'))).not.toBeNull();
    unmount();

    // A window that opens later keeps it hidden.
    const later = renderHook(() => useShownUpdateOffer());
    send({ version: '1.2.3', action: 'Download' });
    expect(later.result.current[0]).toBeNull();

    send({ version: '1.3.0', action: 'Download' });
    expect(later.result.current[0]).toEqual({ version: '1.3.0', action: 'Download' });
  });

  it('follows a dismiss made in another window', () => {
    const { result, unmount } = renderHook(() => useShownUpdateOffer());
    send({ version: '1.2.3', action: 'Download' });

    // Another window's write to another key changes nothing.
    localStorage.setItem(dismissedKey('1.2.3'), '');
    storageEvent(storageKey('sidebar-open'));
    expect(result.current[0]).not.toBeNull();

    storageEvent(dismissedKey('1.2.3'));
    expect(result.current[0]).toBeNull();

    // A cleared store names no key.
    localStorage.clear();
    storageEvent(null);
    expect(result.current[0]).toEqual({ version: '1.2.3', action: 'Download' });

    unmount();
    localStorage.setItem(dismissedKey('1.2.3'), '');
    window.dispatchEvent(new StorageEvent('storage', { key: dismissedKey('1.2.3') }));
  });

  it('keeps a dismiss another window makes before this one listens', () => {
    // The other window writes between this one's first render and its subscription.
    const listen = vi.spyOn(window, 'addEventListener').mockImplementation((type) => {
      if (type === 'storage') localStorage.setItem(dismissedKey('1.2.3'), '');
    });
    const { result } = renderHook(() => useShownUpdateOffer());
    listen.mockRestore();

    send({ version: '1.2.3', action: 'Download' });
    expect(result.current[0]).toBeNull();
  });

  it('keeps each version dismissed and hides no other when the release is put back', () => {
    const { result } = renderHook(() => useShownUpdateOffer());
    send({ version: '1.2.0', action: 'Download' });
    act(() => result.current[1]());
    send({ version: '1.4.0', action: 'Download' });
    act(() => result.current[1]());

    send({ version: '1.2.0', action: 'Download' });
    expect(result.current[0]).toBeNull();
    // A final the user never dismissed, older than one they did.
    send({ version: '1.3.0', action: 'Download' });
    expect(result.current[0]).toEqual({ version: '1.3.0', action: 'Download' });
  });

  it('keeps a dismiss another window makes of another version, whichever writes last', () => {
    const { result } = renderHook(() => useShownUpdateOffer());
    send({ version: '1.2.0', action: 'Download' });

    // Another window dismisses 1.3.0 while this one, still drawing 1.2.0, dismisses that.
    act(() => result.current[1]());
    localStorage.setItem(dismissedKey('1.3.0'), '');
    storageEvent(dismissedKey('1.3.0'));

    expect(result.current[0]).toBeNull();
    send({ version: '1.3.0', action: 'Download' });
    expect(result.current[0]).toBeNull();
  });

  it('hides a dismissed version in its window when the store is full', () => {
    const { result } = renderHook(() => useShownUpdateOffer());
    send({ version: '1.2.3', action: 'Download' });
    const full = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('full', 'QuotaExceededError');
    });

    act(() => result.current[1]());
    full.mockRestore();

    expect(result.current[0]).toBeNull();
    expect(localStorage.getItem(dismissedKey('1.2.3'))).toBeNull();
    send({ version: '1.3.0', action: 'Download' });
    expect(result.current[0]).toEqual({ version: '1.3.0', action: 'Download' });
  });

  it('reads a key of any value as dismissed', () => {
    localStorage.setItem(dismissedKey('1.2.3'), 'never');
    const { result } = renderHook(() => useShownUpdateOffer());
    send({ version: '1.2.3', action: 'Download' });
    expect(result.current[0]).toBeNull();
  });

  it('dismisses nothing before an offer arrives', () => {
    const { result } = renderHook(() => useShownUpdateOffer());
    act(() => result.current[1]());
    expect(localStorage.length).toBe(0);
  });
});

describe('the actions', () => {
  it('call host commands that take no argument', () => {
    installUpdate();
    openReleasePage();
    expect(invokeMock.mock.calls).toEqual([['install_update'], ['open_release_page']]);
  });

  it('report a command the host refused', async () => {
    const reported = vi.fn();
    const stop = onError(reported);
    invokeMock.mockRejectedValue('denied');
    installUpdate();
    openReleasePage();
    await waitFor(() => expect(reported).toHaveBeenCalledTimes(2));
    stop();
    // The user asked for both, so the shell's notice shows them.
    expect(reported.mock.calls.map(([e]) => e.failedWrite)).toEqual([
      'Kubetail could not do that.',
      'Kubetail could not do that.',
    ]);
  });
});
