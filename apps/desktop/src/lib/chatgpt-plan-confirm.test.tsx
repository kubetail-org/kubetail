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

import { act, renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ChatGPTConnection } from './connectors';

const { useFirstConnectionConfirm } = await import('./chatgpt-plan-confirm');

function chatgpt(c: Partial<ChatGPTConnection> = {}): ChatGPTConnection {
  return { phase: 'SignedOut', email: null, failure: null, registered: false, revocationUnconfirmed: false, ...c };
}

const CONNECTED = chatgpt({ phase: 'Connected', email: 'ada@example.com' });

function mount(initial: ChatGPTConnection | undefined) {
  return renderHook(({ connection }) => useFirstConnectionConfirm(connection), {
    initialProps: { connection: initial },
  });
}

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
});

describe('useFirstConnectionConfirm', () => {
  it('is confirmed once, in the window that connected', () => {
    const view = mount(chatgpt());
    act(() => view.result.current.sent());

    view.rerender({ connection: CONNECTED });
    expect(view.result.current.open).toBe(true);

    act(() => view.result.current.dismiss());
    expect(view.result.current.open).toBe(false);
    expect(localStorage.getItem('kubetail:chatgpt-plan-confirmed')).not.toBeNull();
  });

  // The view that sent it can unmount: a hidden Settings tab, or onboarding's dialog.
  it('is shown when the view remounts after the sign-in finished elsewhere', () => {
    const first = mount(chatgpt());
    act(() => first.result.current.sent());
    first.unmount();

    const second = mount(CONNECTED);
    expect(second.result.current.open).toBe(true);
    act(() => second.result.current.dismiss());
    second.unmount();

    // Dismissed, the window has nothing pending, whatever the shared key says.
    localStorage.clear();
    expect(mount(CONNECTED).result.current.open).toBe(false);
  });

  // Cancelled here, then connected elsewhere: the confirmation is the other window's.
  it('is not shown once the sign-in sent here has ended', () => {
    const view = mount(chatgpt());
    act(() => view.result.current.sent());
    view.rerender({ connection: chatgpt({ phase: 'SigningIn' }) });
    view.rerender({ connection: chatgpt({ phase: 'SignedOut' }) });

    view.rerender({ connection: CONNECTED });
    expect(view.result.current.open).toBe(false);
  });

  // The attempt failed while the view was unmounted: mounting onto it ends it.
  it('is not shown after remounting onto a failed sign-in', () => {
    const first = mount(chatgpt());
    act(() => first.result.current.sent());
    first.unmount();

    const second = mount(chatgpt({ phase: 'Failed', failure: 'Declined' }));
    second.rerender({ connection: CONNECTED });
    expect(second.result.current.open).toBe(false);
  });

  it('is not shown again once another window has shown it', () => {
    localStorage.setItem('kubetail:chatgpt-plan-confirmed', '1');
    const view = mount(chatgpt());
    act(() => view.result.current.sent());

    view.rerender({ connection: CONNECTED });
    expect(view.result.current.open).toBe(false);
  });

  // Storage that refuses reads and writes cannot say the confirmation was seen,
  // so it is shown.
  it('is shown when storage refuses', () => {
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('refused');
    });
    const set = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('refused');
    });
    const remove = vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => {
      throw new Error('refused');
    });
    try {
      const view = mount(chatgpt());
      act(() => view.result.current.sent());
      view.rerender({ connection: CONNECTED });
      expect(view.result.current.open).toBe(true);
      act(() => view.result.current.dismiss());
      expect(view.result.current.open).toBe(false);
    } finally {
      get.mockRestore();
      set.mockRestore();
      remove.mockRestore();
    }
  });

  it('is not shown by a window that did not connect', () => {
    const view = mount(chatgpt());
    view.rerender({ connection: CONNECTED });

    expect(view.result.current.open).toBe(false);
    expect(localStorage.getItem('kubetail:chatgpt-plan-confirmed')).toBeNull();
  });

  it('waits for the first frame', () => {
    const view = mount(undefined);
    act(() => view.result.current.sent());
    expect(view.result.current.open).toBe(false);
  });
});
