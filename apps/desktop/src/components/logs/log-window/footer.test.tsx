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

import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { LogFeed } from '@/components/logs/log-viewer';
import { mockTauriCore } from '@/test-utils';

const { invokeMock, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

const { onError } = await import('@/lib/error-bus');
const { LogsWindowFooter } = await import('./footer');

const feed = (over: Partial<LogFeed> = {}): LogFeed => ({ state: 'live', pods: 2, containers: 2, ...over });

const dot = () => screen.getByTestId('logs-window-feed').querySelector('[aria-hidden]');

beforeEach(() => {
  invokeMock.mockReset();
  invokeMock.mockResolvedValue(undefined);
});

describe('LogsWindowFooter', () => {
  it('says the feed is live, with a green dot, and counts its pods and containers', () => {
    render(<LogsWindowFooter feed={feed()} />);
    expect(screen.getByTestId('logs-window-feed')).toHaveTextContent('Live · 2 pods · 2 containers');
    expect(dot()).toHaveClass('bg-success');
  });

  it.each([
    ['paused', 'Paused'],
    ['ended', 'Ended'],
  ] as const)('says the feed is %s, with a muted dot', (state, word) => {
    render(<LogsWindowFooter feed={feed({ state })} />);
    expect(screen.getByTestId('logs-window-feed')).toHaveTextContent(word);
    expect(dot()).toHaveClass('bg-muted-foreground');
  });

  it('counts one pod and one container in the singular', () => {
    render(<LogsWindowFooter feed={feed({ pods: 1, containers: 1 })} />);
    expect(screen.getByTestId('logs-window-feed')).toHaveTextContent('Live · 1 pod · 1 container');
  });

  it('hides the counts until the first line arrives', () => {
    render(<LogsWindowFooter feed={feed({ pods: 0, containers: 0 })} />);
    expect(screen.getByTestId('logs-window-feed')).toHaveTextContent(/^Live$/);
  });

  it('draws no feed while no viewer draws', () => {
    render(<LogsWindowFooter feed={null} />);
    expect(screen.getByTestId('logs-window-feed')).toBeEmptyDOMElement();
  });

  it('draws no chat link in a window with no chat', () => {
    render(<LogsWindowFooter feed={feed()} />);
    expect(screen.queryByText('From chat:')).not.toBeInTheDocument();
    expect(screen.queryByRole('button')).not.toBeInTheDocument();
  });

  it('names the chat through VisibleText, in a link that asks the host to show it', () => {
    const reordered = 'Debug\u202E worker';
    render(<LogsWindowFooter feed={feed()} chatTitle={reordered} />);
    expect(screen.getByText('From chat:')).toBeInTheDocument();
    expect(screen.getByTitle('An invisible character')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /Debug/ }));
    expect(invokeMock).toHaveBeenCalledWith('log_window_show_chat');
  });

  it("offers Show chat while the chat's title is not known yet", () => {
    render(<LogsWindowFooter feed={null} chatTitle={null} />);
    fireEvent.click(screen.getByRole('button', { name: 'Show chat' }));
    expect(invokeMock).toHaveBeenCalledWith('log_window_show_chat');
    expect(screen.queryByText('From chat:')).not.toBeInTheDocument();
  });

  it.each([
    ['loading', 'Loading'],
    ['failed', 'Not loaded'],
  ] as const)('draws %s as %s', (state, label) => {
    render(<LogsWindowFooter feed={feed({ state, pods: 0, containers: 0 })} />);
    expect(screen.getByTestId('logs-window-feed')).toHaveTextContent(new RegExp(`^${label}$`));
  });

  it('lets a long chat title shrink and truncate', () => {
    render(<LogsWindowFooter feed={null} chatTitle={'W'.repeat(80)} />);
    const link = screen.getByRole('button', { name: 'W'.repeat(80) });
    expect(link).toHaveClass('min-w-0', 'shrink');
  });

  it('reports a show the host refuses', async () => {
    const reported = vi.fn();
    const off = onError(reported);
    invokeMock.mockRejectedValue(new Error('no pair'));
    render(<LogsWindowFooter feed={null} chatTitle="Debug worker crash" />);
    fireEvent.click(screen.getByRole('button', { name: 'Debug worker crash' }));
    await waitFor(() =>
      expect(reported).toHaveBeenCalledWith(
        expect.objectContaining({ message: 'no pair', failedWrite: 'Kubetail could not do that.' }),
      ),
    );
    off();
  });
});
