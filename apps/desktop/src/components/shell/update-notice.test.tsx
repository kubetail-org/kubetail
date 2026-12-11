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
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { mockTauriCore } from '@/test-utils';

const { invokeMock, channels, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

const { UpdateNotice } = await import('./update-notice');

// Helpers -------------------------------------------------------------

// Tauri's channel hands its callback the parsed frame.
const offer = (frame: unknown) => act(() => channels.at(-1)!.onmessage!(frame as string));

const notice = () => screen.queryByTestId('update-notice');

beforeEach(() => {
  localStorage.clear();
  invokeMock.mockReset();
  invokeMock.mockResolvedValue(undefined);
});

// Tests ---------------------------------------------------------------

describe('UpdateNotice', () => {
  it('shows nothing until the host offers an update', () => {
    render(<UpdateNotice />);
    expect(notice()).not.toBeInTheDocument();
    offer(null);
    expect(notice()).not.toBeInTheDocument();
  });

  it('on Linux, names the version and opens its release page', () => {
    render(<UpdateNotice />);
    offer({ version: '1.2.3', action: 'Download' });
    expect(notice()).toHaveTextContent('Kubetail 1.2.3 is available');

    fireEvent.click(screen.getByRole('button', { name: 'Download' }));
    expect(invokeMock).toHaveBeenLastCalledWith('open_release_page');
  });

  it('on macOS and Windows, runs the tray’s install', () => {
    render(<UpdateNotice />);
    offer({ version: '1.2.3', action: 'Install' });

    fireEvent.click(screen.getByRole('button', { name: 'Restart to Update' }));
    expect(invokeMock).toHaveBeenLastCalledWith('install_update');
  });

  it('goes when the host withdraws the offer, as while an install runs', () => {
    render(<UpdateNotice />);
    offer({ version: '1.2.3', action: 'Install' });
    offer(null);
    expect(notice()).not.toBeInTheDocument();
  });

  it('hides a dismissed version and shows the next', () => {
    render(<UpdateNotice />);
    offer({ version: '1.2.3', action: 'Download' });
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
    expect(notice()).not.toBeInTheDocument();

    offer({ version: '1.2.3', action: 'Download' });
    expect(notice()).not.toBeInTheDocument();
    offer({ version: '1.2.4', action: 'Download' });
    expect(notice()).toHaveTextContent('Kubetail 1.2.4 is available');
  });
});
