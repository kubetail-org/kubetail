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
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { LogsViewAction } from '@/lib/logs-view';
import { fakeLogWindows, stubResizeObserver } from '@/test-utils';

stubResizeObserver();

// The seam: the client the viewer builds, over a log the fake invents.
const { clients } = vi.hoisted(() => ({ clients: [] as unknown[][] }));
vi.mock('urql', () => ({ useClient: () => ({}) }));
// The source filter's list of containers, which the test sets.
const { scopeStreams } = vi.hoisted(() => ({
  scopeStreams: { current: null as import('@/lib/log-source-filter').ScopeStream[] | null },
}));
vi.mock('@/lib/log-source-filter', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/log-source-filter')>()),
  useLogsStreamCollectionWatch: () => scopeStreams.current,
}));
vi.mock('@/lib/logs-client', async () => {
  const { FakeClient } = await import('@/lib/log-viewer/fake-client');
  return {
    createLogsClient: (...args: unknown[]) => {
      clients.push(args);
      return new FakeClient({ lines: 20 });
    },
  };
});

const { LogWindowsContext } = await import('@/lib/log-windows');
const { LIVE_PX, LogsViewLive, LogsViewReserved } = await import('./live');
const { value: logWindows } = fakeLogWindows();

const action: LogsViewAction = {
  sources: [
    { namespace: 'prod', kind: 'Pod', name: 'db-0', containers: [], allContainers: false, previous: false, uid: '' },
  ],
  filters: [],
  grep: 'error',
  anchor: { kind: 'Tail', at: null },
  pinToEnd: true,
  resolvedAt: '2026-10-08T14:04:00Z',
};

// Resolves once the first page is in, before which the toolbar is disabled.
const draw = async () => {
  const view = render(
    <LogWindowsContext.Provider value={logWindows}>
      <LogsViewLive chatID="chat-1" callID="call-1" clusterID="cluster-1" action={action} />
      <button type="button">outside</button>
    </LogWindowsContext.Provider>,
  );
  await waitFor(() => expect(screen.getByRole('button', { name: 'View' })).toBeEnabled());
  return view;
};

const box = () => screen.getByTestId('logs-live');
// jsdom lays nothing out, so nothing is under a pointer, and has no pointer capture.
document.elementsFromPoint = () => [];
HTMLElement.prototype.setPointerCapture = () => {};

const cover = () => screen.queryByTestId('log-lines-cover');
// A whole press on the lines: the cover holds it until the release.
const pressLines = () => {
  const el = cover()!;
  fireEvent.pointerDown(el, { pointerId: 1 });
  fireEvent.pointerUp(el, { pointerId: 1 });
  fireEvent.lostPointerCapture(el, { pointerId: 1 });
};
const outside = () => screen.getByRole('button', { name: 'outside' });
const expectEntered = (entered: boolean) => {
  expect(box()).toHaveAttribute('data-active', String(entered));
  // Entered, the lines take the wheel.
  if (entered) expect(cover()).not.toBeInTheDocument();
  else expect(cover()).toBeInTheDocument();
};

beforeEach(() => {
  clients.length = 0;
  vi.clearAllMocks();
});

describe('LogsViewLive', () => {
  it('draws the viewer over the view, its toolbar a row in a box of one height', async () => {
    await draw();
    expect(box()).toHaveStyle({ height: `${LIVE_PX}px` });
    expect(box()).toContainElement(screen.getByRole('textbox', { name: 'Search' }));
    expect(clients).toEqual([[{}, 'cluster-1', action]]);
  });

  it('says in a footer at the bottom of its box whether lines are coming in', async () => {
    await draw();
    const footer = screen.getByTestId('logs-live-footer');
    expect(box().lastElementChild).toBe(footer);
    await waitFor(() => expect(footer).toHaveTextContent(/^Live$/));
    fireEvent.click(screen.getByRole('button', { name: 'Pause' }));
    await waitFor(() => expect(footer).toHaveTextContent(/^Paused$/));
  });

  it('opens the call in a log window from Expand, at the end of its toolbar', async () => {
    await draw();
    const expand = screen.getByRole('button', { name: 'Expand' });
    expect(screen.getByRole('button', { name: 'View' }).nextElementSibling).toBe(expand);
    fireEvent.click(expand);
    expect(logWindows.open).toHaveBeenCalledWith({ clusterId: 'cluster-1', chatId: 'chat-1', callId: 'call-1' });
  });

  it('claims nothing until the user enters it', async () => {
    await draw();
    expectEntered(false);
    expect(logWindows.claimView).not.toHaveBeenCalled();
  });

  it('is entered by a press on its lines, marked, and left by one outside', async () => {
    await draw();
    pressLines();
    expectEntered(true);
    expect(box()).toHaveClass('border-muted-foreground/50');
    expect(logWindows.claimView).toHaveBeenCalledWith({
      chatId: 'chat-1',
      callId: 'call-1',
      viewport: expect.objectContaining({ get: expect.any(Function) }),
    });
    fireEvent.pointerDown(outside());
    expectEntered(false);
    expect(box()).not.toHaveClass('border-muted-foreground/50');
  });

  it('focuses its lines on a press there, so their keys work at once', async () => {
    await draw();
    pressLines();
    expect(document.activeElement).toHaveStyle({ overflow: 'auto' });
    expect(box()).toContainElement(document.activeElement as HTMLElement);
  });

  // Safari-family webviews focus no button on a click.
  it('is entered by a press on its toolbar that focuses nothing', async () => {
    await draw();
    fireEvent.pointerDown(screen.getByRole('button', { name: 'Pause' }));
    expectEntered(true);
  });

  it('is entered by keyboard focus, and left as focus goes elsewhere', async () => {
    await draw();
    act(() => screen.getByRole('button', { name: 'Pause' }).focus());
    expectEntered(true);
    act(() => outside().focus());
    expectEntered(false);
  });

  it('stays entered while a popover of its toolbar, drawn outside it, is used', async () => {
    await draw();
    await userEvent.click(screen.getByRole('button', { name: 'View' }));
    const wrap = await screen.findByRole('checkbox', { name: 'Wrap' });
    expect(box()).not.toContainElement(wrap);
    await userEvent.click(wrap);
    expectEntered(true);
  });

  it('stays entered while its filter, drawn outside it, is used', async () => {
    scopeStreams.current = [
      {
        namespace: 'prod',
        podName: 'web-0',
        containerName: 'app',
        source: 0,
        place: { nodeName: 'n1', region: '', zone: '', os: 'linux', arch: 'arm64' },
      },
    ];
    await draw();
    await userEvent.click(screen.getByRole('button', { name: 'Filter' }));
    const app = await screen.findByRole('checkbox', { name: 'app' });
    expect(box()).not.toContainElement(app);
    await userEvent.click(app);
    expectEntered(true);
    scopeStreams.current = null;
  });

  it('claims on every press, so one after a log window’s focus counts', async () => {
    await draw();
    fireEvent.pointerDown(box());
    fireEvent.pointerDown(box());
    expect(logWindows.claimView).toHaveBeenCalledTimes(2);
  });

  it('claims nothing as the window gives focus back to it', async () => {
    await draw();
    const pause = screen.getByRole('button', { name: 'Pause' });
    act(() => pause.focus());
    expect(logWindows.claimView).toHaveBeenCalledTimes(1);

    fireEvent.blur(window);
    fireEvent.focusIn(pause);
    expect(logWindows.claimView).toHaveBeenCalledTimes(1);
    expectEntered(true);
    // Only the first focus is the window's.
    fireEvent.focusIn(pause);
    expect(logWindows.claimView).toHaveBeenCalledTimes(2);
  });

  it.each([
    ['a key', 1, (el: HTMLElement) => fireEvent.keyDown(el, { key: 'a' })],
    ['a wheel', 1, (el: HTMLElement) => fireEvent.wheel(el, { deltaY: 10 })],
    ['a Tab out', 0, (el: HTMLElement) => fireEvent.keyDown(el, { key: 'Tab' })],
  ])('after the window gives focus back, %s claims %i times', async (_, claims, use) => {
    await draw();
    const search = screen.getByRole('textbox', { name: 'Search' });
    act(() => search.focus());
    fireEvent.blur(window);
    fireEvent.focusIn(search);
    logWindows.claimView.mockClear();
    use(search);
    expect(logWindows.claimView).toHaveBeenCalledTimes(claims);
  });

  it('claims nothing for a wheel over it until entered', async () => {
    await draw();
    fireEvent.wheel(cover()!, { deltaY: 10 });
    expectEntered(false);
    expect(logWindows.claimView).not.toHaveBeenCalled();
  });

  // The composer is stuck over the transcript with no z-index of its own.
  it('stacks its overlays within itself', async () => {
    await draw();
    expect(box()).toHaveClass('isolate');
  });

  it('releases its claim with its viewer, not as the user leaves it', async () => {
    const { unmount } = await draw();
    fireEvent.pointerDown(box());
    const [{ viewport }] = logWindows.claimView.mock.calls[0];
    fireEvent.pointerDown(outside());
    expect(logWindows.releaseView).not.toHaveBeenCalled();
    unmount();
    expect(logWindows.releaseView).toHaveBeenCalledWith(viewport);
  });
});

describe('LogsViewReserved', () => {
  it('holds the viewer’s height', () => {
    render(<LogsViewReserved />);
    expect(box()).toHaveStyle({ height: `${LIVE_PX}px` });
    expect(box()).toHaveAttribute('aria-busy', 'true');
  });
});
