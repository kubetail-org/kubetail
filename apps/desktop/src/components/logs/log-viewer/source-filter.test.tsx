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

import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { ScopeStream, ViewFilter } from '@/lib/log-source-filter';
import type { LogsViewAction } from '@/lib/logs-view';
import { stubResizeObserver } from '@/test-utils';

import { dotColor } from './columns';
import { SourceFilter, SourceFilterToggle } from './source-filter';

stubResizeObserver();

const stream = (podName: string, containerName: string, over: Partial<ScopeStream> = {}): ScopeStream => ({
  namespace: 'prod',
  podName,
  containerName,
  source: 0,
  place: { nodeName: 'n1', region: '', zone: 'eu-1a', os: 'linux', arch: 'arm64' },
  ...over,
});

const source = (name: string): LogsViewAction['sources'][number] => ({
  namespace: 'prod',
  kind: 'Deployment',
  name,
  containers: [],
  allContainers: true,
  previous: false,
  uid: '',
});

const STREAMS = [
  stream('web-1', 'app'),
  stream('web-1', 'istio-proxy'),
  stream('web-2', 'app', { place: { nodeName: 'n2', region: '', zone: 'eu-1a', os: 'linux', arch: 'arm64' } }),
  stream('job-1', 'main', { source: 1 }),
];

function panel(filters: ViewFilter[] = [], over: Partial<Parameters<typeof SourceFilter>[0]> = {}) {
  const onFiltersChange = vi.fn();
  render(
    <SourceFilter
      layout="sidebar"
      streams={STREAMS}
      listed={STREAMS}
      sources={[source('webapp'), source('batch')]}
      filters={filters}
      onFiltersChange={onFiltersChange}
      {...over}
    />,
  );
  return onFiltersChange;
}

const box = (name: string | RegExp, i = 0) => screen.getAllByRole('checkbox', { name })[i];
const sectionOf = (label: string) => screen.getByRole('button', { name: new RegExp(`^${label}`) }).closest('section')!;

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  localStorage.clear();
});

describe('SourceFilter', () => {
  it('draws the containers by source and pod, then each facet with values, in order, with counts', () => {
    panel();
    const headers = screen.getAllByRole('button', { expanded: true }).map((b) => b.textContent);
    // Region has only empty values, so it is not drawn.
    expect(headers).toEqual(['Pods and containers4', 'Node2', 'Zone1', 'OS1', 'Arch1']);
    const pods = sectionOf('Pods and containers');
    expect(
      within(pods)
        .getAllByRole('checkbox')
        .map((c) => c.closest('label')!.textContent),
    ).toEqual(['Deployment webapp', 'app', 'istio-proxy', 'app', 'Deployment batch', 'main']);
    expect(within(pods).getByText('web-1')).toBeInTheDocument();
    expect(
      within(sectionOf('Node'))
        .getAllByRole('checkbox')
        .map((c) => c.closest('label')!.textContent),
    ).toEqual(['n13', 'n21']);
  });

  it("draws each container's dot in its colour, and every name as visible text", () => {
    panel([], { listed: [stream('web\u202e', 'app')], streams: [stream('web\u202e', 'app')] });
    expect(screen.getByText('\\u{202E}', { exact: false })).toBeInTheDocument();
    const dot = screen.getByTestId('source-filter-dot');
    expect(dot.style.backgroundColor).not.toBe('');
    const probe = document.createElement('span');
    probe.style.backgroundColor = dotColor('prod', 'web\u202e', 'app');
    expect(dot.style.backgroundColor).toBe(probe.style.backgroundColor);
  });

  it('checks a container, and a source checks or unchecks all of its containers', () => {
    let onChange = panel();
    fireEvent.click(box('istio-proxy'));
    expect(onChange).toHaveBeenCalledWith([{ field: 'Stream', values: ['prod/web-1/istio-proxy'] }]);
    fireEvent.click(box('Deployment webapp'));
    expect(onChange).toHaveBeenLastCalledWith([
      { field: 'Stream', values: ['prod/web-1/app', 'prod/web-1/istio-proxy', 'prod/web-2/app'] },
    ]);
    cleanup();

    const all = [{ field: 'Stream' as const, values: ['prod/web-1/app', 'prod/web-1/istio-proxy', 'prod/web-2/app'] }];
    onChange = panel(all);
    expect(box('Deployment webapp')).toBeChecked();
    expect(box('Deployment batch')).not.toBeChecked();
    fireEvent.click(box('Deployment webapp'));
    expect(onChange).toHaveBeenCalledWith([]);
  });

  it('checks a facet value beside the containers checked', () => {
    const containers = { field: 'Stream' as const, values: ['prod/web-1/app'] };
    const onChange = panel([containers]);
    expect(box('app')).toBeChecked();
    fireEvent.click(box(/^n2/));
    expect(onChange).toHaveBeenCalledWith([containers, { field: 'Node', values: ['n2'] }]);
  });

  it('clears every box, and offers no Clear with none checked', () => {
    let onChange = panel();
    expect(screen.getByRole('button', { name: 'Clear' })).toBeDisabled();
    cleanup();
    onChange = panel([{ field: 'Os', values: ['linux'] }]);
    expect(box(/^linux/)).toBeChecked();
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }));
    expect(onChange).toHaveBeenCalledWith([]);
  });

  it('folds a section from its header', () => {
    panel();
    const header = screen.getByRole('button', { name: /^Node/ });
    fireEvent.click(header);
    expect(header).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByRole('checkbox', { name: /^n1/ })).toBeNull();
    fireEvent.click(header);
    expect(screen.getByRole('checkbox', { name: /^n1/ })).toBeInTheDocument();
  });

  it('says it is loading until the list is whole', () => {
    panel([], { streams: null, listed: [] });
    expect(screen.getByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByRole('checkbox')).toBeNull();
  });

  it('is a bordered column of its own as a sidebar, and bare in a popover', () => {
    panel();
    const sidebar = screen.getByTestId('source-filter-sidebar');
    expect(sidebar).toHaveClass('border-r', 'bg-sidebar');
    expect(sidebar).toContainElement(screen.getByTestId('source-filter'));
    cleanup();
    panel([], { layout: 'popover' });
    expect(screen.queryByTestId('source-filter-sidebar')).toBeNull();
  });

  it('opens the sidebar at its saved width, and keeps the width its edge is dragged to', () => {
    localStorage.setItem('kubetail:log-viewer-filter-sidebar-width', '300');
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(1000);
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(DOMRect.fromRect({ width: 300 }));
    panel();
    const sidebar = screen.getByTestId('source-filter-sidebar');
    expect(sidebar.style.width).toBe('300px');

    const edge = screen.getByRole('separator', { name: 'Resize filter' });
    fireEvent.keyDown(edge, { key: 'ArrowRight' });
    expect(sidebar.style.width).toBe('316px');
    expect(localStorage.getItem('kubetail:log-viewer-filter-sidebar-width')).toBe('316');
  });

  it('leaves the lines their room: the edge stops short of it', () => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(620);
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(DOMRect.fromRect({ width: 210 }));
    panel();
    fireEvent.keyDown(screen.getByRole('separator', { name: 'Resize filter' }), { key: 'ArrowRight' });
    expect(screen.getByTestId('source-filter-sidebar').style.width).toBe('220px');
  });
});

describe('SourceFilterToggle', () => {
  it('toggles the sidebar, pressed while it is open', () => {
    const onToggle = vi.fn();
    const { rerender } = render(<SourceFilterToggle layout="sidebar" open active={false} onToggle={onToggle} />);
    const button = screen.getByRole('button', { name: 'Filter' });
    expect(button).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(button);
    expect(onToggle).toHaveBeenCalledOnce();
    rerender(<SourceFilterToggle layout="sidebar" open={false} active={false} onToggle={onToggle} />);
    expect(button).toHaveAttribute('aria-pressed', 'false');
  });

  it('opens its panel in a popover', () => {
    const onOpenChange = vi.fn();
    const { rerender } = render(
      <SourceFilterToggle layout="popover" open={false} active={false} onOpenChange={onOpenChange} panel="the panel" />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Filter' }));
    expect(onOpenChange).toHaveBeenCalledWith(true, expect.anything());
    rerender(<SourceFilterToggle layout="popover" open active={false} onOpenChange={onOpenChange} panel="the panel" />);
    expect(screen.getByText('the panel')).toBeInTheDocument();
  });

  it('marks itself while a box is checked', () => {
    const { rerender } = render(<SourceFilterToggle layout="sidebar" open={false} active onToggle={() => {}} />);
    expect(screen.getByTestId('source-filter-active')).toBeInTheDocument();
    rerender(<SourceFilterToggle layout="sidebar" open={false} active={false} onToggle={() => {}} />);
    expect(screen.queryByTestId('source-filter-active')).toBeNull();
  });
});
