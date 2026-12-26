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
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { createPortal } from 'react-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type { LogsViewAction } from '@/lib/logs-view';
import {
  MAC_USER_AGENT,
  NON_MAC_USER_AGENT,
  clusterRecord,
  mockTauriWindow,
  restoreUserAgent,
  setUserAgent,
} from '@/test-utils';

const { factory } = mockTauriWindow();
vi.mock('@tauri-apps/api/window', () => factory());

const { LogsWindowBar } = await import('./bar');

type Source = LogsViewAction['sources'][number];

const source = (name: string, over: Partial<Source> = {}): Source => ({
  namespace: 'prod',
  kind: 'Deployment',
  name,
  containers: [],
  allContainers: false,
  previous: false,
  uid: '',
  ...over,
});

const action = (sources: Source[], over: Partial<LogsViewAction> = {}): LogsViewAction => ({
  sources,
  filters: [],
  grep: '',
  anchor: { kind: 'Tail', at: null },
  pinToEnd: true,
  resolvedAt: '',
  ...over,
});

beforeEach(() => {
  setUserAgent(NON_MAC_USER_AGENT);
});

afterEach(() => {
  restoreUserAgent();
});

describe('LogsWindowBar', () => {
  // The native title names the cluster, so the bar keeps its room for the sources.
  it("draws the first source's name, and the cluster's only in the sources' popover", async () => {
    const user = userEvent.setup();
    render(<LogsWindowBar cluster={clusterRecord({ context: 'prod' })} action={action([source('worker')])} />);
    expect(screen.getByTestId('logs-window-sources')).toHaveTextContent(/^worker$/);
    expect(screen.queryByTestId('logs-window-cluster')).not.toBeInTheDocument();
    expect(screen.queryByTestId('cluster-dot')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'worker' }));
    expect(await screen.findByTestId('logs-window-cluster')).toHaveTextContent(/^prod$/);
  });

  it('names the sources after the controls, behind a logs icon', () => {
    render(<LogsWindowBar cluster={undefined} action={action([source('worker')])} />);
    const trigger = screen.getByRole('button', { name: 'worker' });
    expect(trigger.parentElement).toBe(screen.getByTestId('logs-window-title'));
    expect(trigger.previousElementSibling).toHaveAttribute('data-orientation', 'vertical');
    expect(screen.getByTestId('logs-window-title')).toHaveClass('col-start-2', 'pl-2');
    expect(trigger.querySelector('svg.lucide-scroll-text')).toHaveAttribute('aria-hidden', 'true');
  });

  it('says how much of the view the filter shows, after the sources, and nothing while it shows all', () => {
    const { rerender } = render(
      <LogsWindowBar cluster={undefined} action={action([source('worker')])} filtered={{ shown: 2, total: 6 }} />,
    );
    const note = screen.getByTestId('logs-filtered');
    expect(note).toHaveTextContent('2 of 6 containers');
    expect(note.previousElementSibling).toBe(screen.getByRole('button', { name: 'worker' }));
    rerender(<LogsWindowBar cluster={undefined} action={action([source('worker')])} filtered={null} />);
    expect(screen.queryByTestId('logs-filtered')).toBeNull();
  });

  it('counts the sources past the first', () => {
    render(<LogsWindowBar cluster={undefined} action={action([source('worker'), source('web'), source('db')])} />);
    expect(screen.getByTestId('logs-window-sources')).toHaveTextContent('worker and 2 more');
  });

  it('spells an invisible character in a source or the cluster out', async () => {
    const user = userEvent.setup();
    render(
      <LogsWindowBar cluster={clusterRecord({ context: 'pr\u202Eod' })} action={action([source('web\u202E-0')])} />,
    );
    expect(within(screen.getByTestId('logs-window-sources')).getAllByTitle('An invisible character')).toHaveLength(1);
    await user.click(screen.getByTestId('logs-window-sources'));
    const cluster = await screen.findByTestId('logs-window-cluster');
    expect(within(cluster).getAllByTitle('An invisible character')).toHaveLength(1);
  });

  it('draws no name for a cluster the map lacks, and no sources with no view', () => {
    render(<LogsWindowBar cluster={undefined} action={undefined} />);
    expect(screen.queryByTestId('logs-window-cluster')).not.toBeInTheDocument();
    expect(screen.queryByTestId('logs-window-sources')).not.toBeInTheDocument();
  });

  it('hands over a slot whose parts are items of its grid', () => {
    const toolbarSlotRef = vi.fn();
    render(<LogsWindowBar cluster={undefined} action={undefined} toolbarSlotRef={toolbarSlotRef} />);
    const slot = screen.getByTestId('logs-window-toolbar');
    expect(toolbarSlotRef).toHaveBeenCalledWith(slot);
    const bar = screen.getByTestId('logs-window-bar');
    expect(bar).toHaveClass('grid', 'grid-cols-[auto_minmax(0,1fr)_auto_auto]');
    expect(slot).toHaveClass('contents');
    expect(slot.parentElement).toBe(bar);
    expect(slot.nextElementSibling).toBe(screen.getByTestId('logs-window-title'));
  });

  // With no popover to name it, an object's cluster is drawn beside its name.
  it('names the cluster beside an object with no log view', () => {
    render(<LogsWindowBar cluster={clusterRecord({ context: 'pr\u202Eod' })} action={undefined} name="node-1" />);
    expect(screen.getByTestId('logs-window-sources')).toHaveTextContent('node-1');
    expect(within(screen.getByTestId('logs-window-cluster')).getAllByTitle('An invisible character')).toHaveLength(1);
  });

  // A call's view gone from its chat leaves the window its cluster alone.
  it('names the cluster with no view and no object', () => {
    render(<LogsWindowBar cluster={clusterRecord({ context: 'prod' })} action={undefined} />);
    expect(screen.getByTestId('logs-window-cluster')).toHaveTextContent('prod');
    expect(screen.queryByTestId('logs-window-sources')).not.toBeInTheDocument();
  });

  it('clicks the pressed element when the press drags the window', () => {
    render(<LogsWindowBar cluster={undefined} action={undefined} name="node-1" />);
    const title = screen.getByTestId('logs-window-sources');
    const onClick = vi.fn();
    title.addEventListener('click', onClick);
    fireEvent.pointerDown(title, { button: 0 });
    expect(onClick).toHaveBeenCalledOnce();
  });

  it('shows every source, the filters and where the view opens from the sources', async () => {
    const user = userEvent.setup();
    const reads = action([source('web', { previous: true }), source('web', { namespace: 'staging' })], {
      filters: [{ field: 'Node', values: ['node-a'] }],
    });
    render(<LogsWindowBar cluster={undefined} action={reads} />);
    await user.click(screen.getByRole('button', { name: 'web and 1 more' }));
    const details = await screen.findByTestId('logs-window-details');
    expect(details).toHaveTextContent('Deployment web in prod, previous instance');
    expect(details).toHaveTextContent('Deployment web in staging');
    expect(details).toHaveTextContent('node: node-a');
  });

  it("closes the toolbar's popover on a drag from the padding of a part a sibling portals in", async () => {
    // As the viewer does: the part is in the bar's DOM, but React bubbles its events
    // through the sibling that portals it.
    function Window() {
      const [slot, setSlot] = useState<HTMLDivElement | null>(null);
      return (
        <>
          <LogsWindowBar cluster={undefined} action={undefined} toolbarSlotRef={setSlot} />
          {slot &&
            createPortal(
              <div data-testid="part" className="px-2">
                <Popover>
                  <PopoverTrigger>Open</PopoverTrigger>
                  <PopoverContent>Popup body</PopoverContent>
                </Popover>
              </div>,
              slot,
            )}
        </>
      );
    }
    const user = userEvent.setup();
    render(<Window />);
    await user.click(screen.getByRole('button', { name: 'Open' }));
    await screen.findByText('Popup body');

    fireEvent.pointerDown(screen.getByTestId('part'), { button: 0 });
    await waitFor(() => expect(screen.queryByText('Popup body')).not.toBeInTheDocument());
  });

  it('lets the sources shrink and truncate rather than push the toolbar', () => {
    render(<LogsWindowBar cluster={undefined} action={action([source('a-very-long-deployment-name')])} />);
    expect(screen.getByRole('button', { name: 'a-very-long-deployment-name' })).toHaveClass('min-w-0', 'shrink');
    expect(screen.getByTestId('logs-window-sources')).toHaveClass('truncate');
  });

  it('wraps each detail and scrolls the popover past the window', async () => {
    const user = userEvent.setup();
    const many = Array.from({ length: 100 }, (_, i) => source(`web-${i}`, { containers: ['app', 'sidecar'] }));
    render(<LogsWindowBar cluster={undefined} action={action(many)} />);
    await user.click(screen.getByRole('button', { name: 'web-0 and 99 more' }));
    const details = await screen.findByTestId('logs-window-details');
    expect(details).toHaveClass('max-h-(--available-height)', 'overflow-y-auto');
    for (const item of details.querySelectorAll('li, p')) {
      expect(item).toHaveClass('wrap-break-word');
      expect(item).not.toHaveClass('truncate');
    }
  });

  it('names the object in place of the sources while there is no action', () => {
    render(<LogsWindowBar cluster={undefined} action={undefined} name="node-1" />);
    expect(screen.getByTestId('logs-window-sources')).toHaveTextContent(/^node-1$/);
    expect(screen.queryByRole('button', { name: 'node-1' })).not.toBeInTheDocument();
  });

  it('is a 40px drag region', () => {
    render(<LogsWindowBar cluster={undefined} action={undefined} />);
    const bar = screen.getByTestId('logs-window-bar');
    expect(bar).toHaveAttribute('data-tauri-drag-region', 'deep');
    expect(bar).toHaveClass('h-10');
  });

  it('draws the caption buttons and no menu off macOS', () => {
    render(<LogsWindowBar cluster={undefined} action={undefined} />);
    expect(screen.getByRole('button', { name: 'Close' })).toBeInTheDocument();
    expect(screen.getByTestId('logs-window-bar').style.paddingLeft).toBe('');
  });

  it('leaves the traffic lights their gutter on macOS, with no caption buttons', () => {
    setUserAgent(MAC_USER_AGENT);
    // On the bar itself, so a title with no toolbar beside it clears them too.
    render(<LogsWindowBar cluster={undefined} action={undefined} name="web-0" />);
    expect(screen.getByTestId('logs-window-bar').style.paddingLeft).toBe('88px');
    expect(screen.queryByRole('button', { name: 'Close' })).not.toBeInTheDocument();
  });
});
