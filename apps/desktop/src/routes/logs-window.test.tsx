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
import { act, fireEvent, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import { renderWithRouter } from '@/test-utils';

vi.mock('@/routes/_logs', async () => {
  const { createRootRoute, createRoute, Outlet } = await import('@tanstack/react-router');
  const testRoot = createRootRoute();
  return {
    testRoot,
    Route: createRoute({ getParentRoute: () => testRoot, id: 'logs-window', component: () => <Outlet /> }),
  };
});
vi.mock('@/components/logs/log-window/window', () => ({
  LogsWindow: ({
    grep,
    onGrepApplied,
    filters,
    onFiltersApplied,
  }: {
    grep: string | undefined;
    onGrepApplied: (grep: string) => void;
    filters: unknown;
    onFiltersApplied: (filters: { field: string; values: string[] }[]) => void;
  }) => (
    <div data-testid="logs-window" data-grep={grep ?? 'none'} data-filters={JSON.stringify(filters ?? 'none')}>
      <button type="button" onClick={() => onGrepApplied('panic')}>
        apply panic
      </button>
      <button type="button" onClick={() => onFiltersApplied([{ field: 'Node', values: ['n1'] }])}>
        filter n1
      </button>
      <button type="button" onClick={() => onFiltersApplied([])}>
        clear filters
      </button>
    </div>
  ),
}));

const { testRoot, Route: layoutRoute } = (await import('@/routes/_logs')) as unknown as {
  testRoot: import('@tanstack/react-router').AnyRoute;
  Route: import('@tanstack/react-router').AnyRoute;
};
const { Route: logsWindowRoute, validateLogsWindowSearch } = await import('./logs-window');

const draw = (path: string) =>
  renderWithRouter(testRoot.addChildren([layoutRoute.addChildren([logsWindowRoute])]), path);

describe('the log window route', () => {
  it('draws the log window at /logs, with no grep', async () => {
    await draw('/logs');
    expect(screen.getByTestId('logs-window')).toHaveAttribute('data-grep', 'none');
  });

  it("hands the page the URL's grep", async () => {
    await draw('/logs?grep=warn');
    expect(screen.getByTestId('logs-window')).toHaveAttribute('data-grep', 'warn');
  });

  it.each(['/logs?grep=42', '/logs?grep=a&grep=b', '/logs?grep=%7B%7D'])(
    'hands the page no grep for %s',
    async (path) => {
      const { router } = await draw(path);
      expect(screen.getByTestId('logs-window')).toHaveAttribute('data-grep', 'none');
      expect(router.state.location.search).not.toHaveProperty('grep', expect.anything());
    },
  );

  it('keeps an applied grep in the URL, replacing the history entry', async () => {
    const { router } = await draw('/logs?grep=warn');
    const entries = router.history.length;
    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'apply panic' })));
    expect(router.state.location.search).toEqual({ grep: 'panic' });
    expect(router.history.length).toBe(entries);
    expect(screen.getByTestId('logs-window')).toHaveAttribute('data-grep', 'panic');
  });

  it("hands the page the URL's filters, keeps the user's with a replace, and drops none", async () => {
    const node = [{ field: 'Node', values: ['n1'] }];
    const { router } = await draw(
      `/logs?filters=${encodeURIComponent(JSON.stringify([{ field: 'Os', values: ['linux'] }]))}`,
    );
    expect(screen.getByTestId('logs-window')).toHaveAttribute(
      'data-filters',
      JSON.stringify([{ field: 'Os', values: ['linux'] }]),
    );
    const entries = router.history.length;
    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'filter n1' })));
    expect(router.state.location.search).toEqual({ filters: node });
    expect(router.history.length).toBe(entries);
    expect(screen.getByTestId('logs-window')).toHaveAttribute('data-filters', JSON.stringify(node));

    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'clear filters' })));
    expect(router.state.location.search).toEqual({});
    expect(screen.getByTestId('logs-window')).toHaveAttribute('data-filters', '"none"');
  });

  it('reads back a grep that looks like another type as the text written', async () => {
    const { router } = await draw('/logs');
    await act(() => router.navigate({ to: '/logs', search: { grep: '42' } }));
    const href = router.state.location.href;
    const again = await draw(href);
    expect(again.router.state.location.search).toEqual({ grep: '42' });
  });
});

describe('validateLogsWindowSearch', () => {
  it('keeps a string grep, an empty one included, and clears anything else', () => {
    const grepOf = (search: Record<string, unknown>) => validateLogsWindowSearch(search).grep;
    expect(grepOf({ grep: 'err|warn' })).toBe('err|warn');
    expect(grepOf({ grep: '' })).toBe('');
    expect(grepOf({ grep: 42 })).toBeUndefined();
    expect(grepOf({ grep: ['a'] })).toBeUndefined();
    expect(validateLogsWindowSearch({})).toStrictEqual({ grep: undefined, filters: undefined });
  });

  it('keeps a list of filters, and clears anything else', () => {
    const filters = [
      { field: 'Stream', values: ['prod/web-0/app'] },
      { field: 'Node', values: ['n1', 'n2'] },
    ];
    expect(validateLogsWindowSearch({ filters }).filters).toStrictEqual(filters);
    for (const bad of [
      {},
      'Node',
      [null],
      [{ field: 'Pod', values: ['a'] }],
      [{ field: 'Node', values: [1] }],
      [{ field: 'Node' }],
    ]) {
      expect(validateLogsWindowSearch({ filters: bad }).filters).toBeUndefined();
    }
  });
});
