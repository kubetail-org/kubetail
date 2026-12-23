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

import { act, fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';

import { mockTauriCore, mockTauriWindow } from '@/test-utils';

const { invokeMock, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());
const { windowMock, factory: windowFactory } = mockTauriWindow();
vi.mock('@tauri-apps/api/window', () => windowFactory());

const { onError } = await import('@/lib/error-bus');
const { MoveBackButton } = await import('./move-back-button');

const press = async () => {
  render(<MoveBackButton />);
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Move back to chat' }));
  });
};

beforeEach(() => {
  invokeMock.mockReset();
  windowMock.close.mockClear();
});

describe('MoveBackButton', () => {
  it('closes the window once the chat is shown', async () => {
    let shown!: (asked: boolean) => void;
    invokeMock.mockImplementation(
      () =>
        new Promise<boolean>((resolve) => {
          shown = resolve;
        }),
    );
    await press();
    expect(invokeMock).toHaveBeenCalledWith('log_window_show_chat');
    expect(windowMock.close).not.toHaveBeenCalled();
    await act(async () => shown(true));
    expect(windowMock.close).toHaveBeenCalledTimes(1);
  });

  it.each([
    ['is refused', () => Promise.reject(new Error('gone')), 'gone'],
    ['reaches no app window', () => Promise.resolve(false), 'the app window could not be asked'],
  ])('keeps the window, and says so, when showing the chat %s', async (_, answer, message) => {
    const reported = vi.fn();
    onTestFinished(onError(reported));
    invokeMock.mockImplementation(answer);
    await press();
    expect(windowMock.close).not.toHaveBeenCalled();
    expect(reported).toHaveBeenCalledWith(
      expect.objectContaining({ message, failedWrite: 'Kubetail could not do that.' }),
    );
  });
});
