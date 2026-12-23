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
import { beforeEach, describe, expect, it } from 'vitest';

import type { AppMode } from '@/lib/app-mode';
import type { CallSource, LogWindow } from '@/lib/log-windows';
import { fakeLogWindows } from '@/test-utils';

const { LogWindowsContext } = await import('@/lib/log-windows');
const { LogsViewButtons, MovedViewButtons, useViewPlace } = await import('./buttons');

const { windows: calls, value: logWindows } = fakeLogWindows();
const { open, focus, close } = logWindows;

function Card({ mode, clusterID }: { mode: AppMode; clusterID: string | undefined }) {
  const place = useViewPlace('chat-1', 'call-1', mode);
  return (
    <>
      <output data-testid="place">{place}</output>
      {mode === 'chat' && (
        <LogsViewButtons label="Expand" place={place} chatID="chat-1" callID="call-1" clusterID={clusterID} />
      )}
    </>
  );
}

const draw = ({
  mode = 'chat',
  windows = [],
  clusterID = 'cluster-1',
  ready = true,
}: { mode?: AppMode; windows?: LogWindow<CallSource>[]; clusterID?: string | null; ready?: boolean } = {}) => {
  calls.splice(0, calls.length, ...windows);
  return render(
    <LogWindowsContext.Provider value={{ ...logWindows, ready }}>
      <Card mode={mode} clusterID={clusterID ?? undefined} />
    </LogWindowsContext.Provider>,
  );
};

const inWindow: LogWindow<CallSource> = {
  type: 'call',
  label: 'logs-1',
  clusterId: 'cluster-1',
  chatId: 'chat-1',
  callId: 'call-1',
  focusSeq: 1,
};

beforeEach(() => {
  open.mockReset();
  focus.mockReset();
  close.mockReset();
});

describe('a view’s place', () => {
  it('is its card, whose button opens the call in a window', () => {
    draw();
    expect(screen.getByTestId('place')).toHaveTextContent('card');
    fireEvent.click(screen.getByRole('button', { name: 'Expand' }));
    expect(open).toHaveBeenCalledWith({ clusterId: 'cluster-1', chatId: 'chat-1', callId: 'call-1' });
  });

  it('is a window while its call has one, with Show window surfacing it', () => {
    draw({ windows: [inWindow] });
    expect(screen.getByTestId('place')).toHaveTextContent('window');
    expect(screen.getByText('Showing in a window')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Expand' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show window' }));
    expect(focus).toHaveBeenCalledWith('chat-1', 'call-1');
  });

  it('is its card on the dashboard, whatever holds the call, with no buttons', () => {
    draw({ mode: 'dashboard', windows: [inWindow] });
    expect(screen.getByTestId('place')).toHaveTextContent('card');
    expect(screen.queryByRole('button', { name: /Expand|Show window/ })).not.toBeInTheDocument();
  });

  it('holds its button until the chat’s cluster is known', () => {
    draw({ clusterID: null });
    expect(screen.getByRole('button', { name: 'Expand' })).toBeDisabled();
  });

  it('holds its button until the provider is ready', () => {
    draw({ ready: false });
    expect(screen.getByRole('button', { name: 'Expand' })).toBeDisabled();

    draw({ ready: false, windows: [inWindow] });
    expect(screen.getByRole('button', { name: 'Show window' })).toBeDisabled();
  });
});

describe('the buttons of a view in a window', () => {
  const drawMoved = (ready: boolean) =>
    render(
      <LogWindowsContext.Provider value={{ ...logWindows, ready }}>
        <MovedViewButtons chatID="chat-1" callID="call-1" />
      </LogWindowsContext.Provider>,
    );

  it('surface the window, or close it', () => {
    drawMoved(true);
    fireEvent.click(screen.getByRole('button', { name: 'Show window' }));
    expect(focus).toHaveBeenCalledWith('chat-1', 'call-1');
    expect(close).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Move back to chat' }));
    expect(close).toHaveBeenCalledWith('chat-1', 'call-1');
  });

  it('wait until the provider is ready', () => {
    drawMoved(false);
    screen.getAllByRole('button').forEach((button) => expect(button).toBeDisabled());
  });
});
