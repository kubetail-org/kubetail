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

import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ProblemPod } from '@/lib/overview';

const { openObject, askAbout, onViewYaml, ready } = vi.hoisted(() => ({
  openObject: vi.fn(),
  onViewYaml: vi.fn(),
  askAbout: vi.fn(),
  ready: { logs: true, ask: true },
}));
vi.mock('@/lib/log-windows', () => ({ useLogWindows: () => ({ ready: ready.logs, openObject }) }));
vi.mock('@/components/dashboard/ask-about-object', () => ({
  useAskAboutObject: () => ({ ask: askAbout, canAsk: ready.ask }),
}));

const { CompactNeedsAttention, NeedsAttention } = await import('./needs-attention');
const { bodyRows, renderOnDashboard } = await import('./testutil');

function problem(name: string, label = 'CrashLoopBackOff', verdict: 'failing' | 'pending' = 'failing'): ProblemPod {
  return {
    uid: `u-${name}`,
    namespace: 'shop',
    name,
    ownerKind: 'StatefulSet',
    ownerName: 'db',
    status: { label, verdict },
    sinceMs: Date.now() - 4 * 60 * 60 * 1000,
    sinceSeen: false,
  };
}

// `rows` as all there are.
const all = (rows: ProblemPod[]) => ({ problems: { count: rows.length, rows }, onViewYaml });

const rows = () => bodyRows('Needs attention');
const POD_REF = { apiVersion: 'v1', resource: 'pods', kind: 'Pod', uid: 'u-db-0', namespace: 'shop', name: 'db-0' };

beforeEach(() => {
  vi.clearAllMocks();
  ready.logs = true;
  ready.ask = true;
});

describe('NeedsAttention', () => {
  it('draws each pod with its owner, namespace, problem and since', async () => {
    await renderOnDashboard(
      <NeedsAttention {...all([problem('db-0'), problem('db-1', 'ContainerCreating', 'pending')])} />,
    );
    expect(screen.getByRole('region', { name: 'Needs attention' })).toHaveTextContent(/^Needs attention2/);
    const cells = within(rows()[0]).getAllByRole('cell');
    // jsdom draws both layouts: the narrow card's namespace on the owner line, and the wide
    // card's Namespace and Since columns.
    expect(cells.map((c) => c.textContent)).toEqual([
      'db-0shop · Pod · StatefulSet db',
      'shop',
      'CrashLoopBackOff',
      '4h',
      '',
    ]);
    expect(within(rows()[1]).getByText('ContainerCreating').closest('[data-tone]')).toHaveAttribute(
      'data-tone',
      'pending',
    );
  });

  // A 320px page leaves the card too narrow for the fixed columns.
  it('folds Namespace and Since away in a narrow card, keeping the problem and the menu', async () => {
    await renderOnDashboard(<NeedsAttention {...all([problem('db-0')])} />);
    const headers = screen.getAllByRole('columnheader');
    const wideOnly = headers.filter((h) => h.classList.contains('hidden')).map((h) => h.textContent);
    expect(wideOnly).toEqual(['Namespace', 'Since']);
    expect(within(rows()[0]).getByText('shop ·', { exact: false })).toHaveClass('@xl:hidden');
  });

  it('draws a dash for a pod with no time to count from', async () => {
    await renderOnDashboard(<NeedsAttention {...all([{ ...problem('db-0'), sinceMs: Number.NaN }])} />);
    expect(within(rows()[0]).getAllByRole('cell')[3]).toHaveTextContent('—');
  });

  it('says when its time is Kubetail’s first sight, which the problem may predate', async () => {
    await renderOnDashboard(<NeedsAttention {...all([{ ...problem('db-0'), sinceSeen: true }, problem('db-1')])} />);
    const since = (i: number) => within(rows()[i]).getAllByRole('cell')[3].querySelector('[title]');
    expect(since(0)).toHaveAttribute('title', 'First seen by Kubetail; it may have begun earlier');
    expect(since(1)).toBeNull();
  });

  it('opens a row’s logs in a log window, and asks about it in a new chat', async () => {
    const user = userEvent.setup();
    await renderOnDashboard(<NeedsAttention {...all([problem('db-0')])} />);
    const pick = async (item: string) => {
      await user.click(screen.getByRole('button', { name: 'Actions for db-0' }));
      await user.click(await screen.findByRole('menuitem', { name: item }));
    };
    await pick('View logs');
    expect(openObject).toHaveBeenCalledWith(POD_REF);
    await pick('Ask about this pod');
    expect(askAbout).toHaveBeenCalledWith(POD_REF);
  });

  // Until the log windows' host answers, a press would open nothing.
  it('disables View logs until the log windows are ready, and Ask while the new chat cannot take it', async () => {
    ready.logs = false;
    ready.ask = false;
    const user = userEvent.setup();
    await renderOnDashboard(<NeedsAttention {...all([problem('db-0')])} />);
    await user.click(screen.getByRole('button', { name: 'Actions for db-0' }));
    expect(await screen.findByRole('menuitem', { name: 'View logs' })).toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByRole('menuitem', { name: 'Ask about this pod' })).toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByRole('menuitem', { name: 'View YAML' })).not.toHaveAttribute('aria-disabled');
  });

  it('hands a row’s View YAML to the page', async () => {
    const user = userEvent.setup();
    await renderOnDashboard(<NeedsAttention {...all([problem('db-0')])} />);
    await user.click(screen.getByRole('button', { name: 'Actions for db-0' }));
    await user.click(await screen.findByRole('menuitem', { name: 'View YAML' }));
    expect(onViewYaml).toHaveBeenCalledWith(POD_REF);
  });

  // The rows are the first few: the count is every problem pod's.
  it('counts every problem pod, and opens the Pods page when it shows only some', async () => {
    await renderOnDashboard(
      <NeedsAttention problems={{ count: 5, rows: ['a', 'b', 'c'].map((n) => problem(n)) }} onViewYaml={onViewYaml} />,
    );
    expect(screen.getByRole('region', { name: 'Needs attention' })).toHaveTextContent(/^Needs attention5/);
    expect(rows()).toHaveLength(3);
    expect(screen.getByRole('link', { name: 'Open Pods' })).toHaveAttribute('href', '/dashboard?resource=pods');
  });

  it('says when nothing needs attention', async () => {
    await renderOnDashboard(<NeedsAttention {...all([])} />);
    expect(screen.getByRole('region', { name: 'Needs attention' })).toHaveTextContent(/^Needs attention0/);
    expect(rows().map((r) => r.textContent)).toEqual(['Nothing needs attention']);
  });

  it('claims nothing while the cache is still syncing', async () => {
    await renderOnDashboard(<NeedsAttention {...all([])} syncing />);
    expect(rows().map((r) => r.textContent)).toEqual(['No problem pods found yet']);
  });

  it('waits for the pods behind a spinner', async () => {
    await renderOnDashboard(<NeedsAttention onViewYaml={onViewYaml} />);
    expect(screen.getByText('Loading…')).toBeInTheDocument();
  });
});

describe('CompactNeedsAttention', () => {
  const onAsk = vi.fn();
  const compactRows = () => within(screen.getByRole('table', { name: 'Needs attention' })).getAllByRole('row');

  it('draws three rows at most, with no visible column headers or footer link, counting every pod', async () => {
    await renderOnDashboard(
      <CompactNeedsAttention
        problems={{ count: 5, rows: ['a', 'b', 'c', 'd'].map((n) => problem(n)) }}
        onAsk={onAsk}
        canAsk
      />,
    );
    expect(screen.getByRole('region', { name: 'Needs attention' })).toHaveTextContent(/^Needs attention5/);
    const [headers, ...podRows] = compactRows();
    expect(headers).toHaveClass('sr-only');
    expect(podRows).toHaveLength(3);
    expect(screen.queryByRole('link')).not.toBeInTheDocument();
  });

  it('draws each pod over its namespace, its problem and a since a narrow window or card hides', async () => {
    await renderOnDashboard(<CompactNeedsAttention {...all([problem('db-0')])} onAsk={onAsk} canAsk />);
    const cells = within(compactRows()[1]).getAllByRole('cell');
    expect(cells.map((c) => c.textContent)).toEqual(['db-0Pod · shop', 'CrashLoopBackOff', '4h', 'Ask']);
    expect(cells[2]).toHaveClass('hidden', 'min-[960px]:@lg:block');
    expect(screen.getByRole('columnheader', { name: 'Since' })).toHaveClass('hidden', 'min-[960px]:@lg:block');
    expect(within(cells[0]).getByText('db-0')).toHaveClass('font-mono', 'text-foreground');
  });

  it('asks about a pod in place of its menu', async () => {
    const user = userEvent.setup();
    await renderOnDashboard(
      <CompactNeedsAttention {...all([problem('db-0'), problem('db-1')])} onAsk={onAsk} canAsk />,
    );
    expect(screen.queryByRole('button', { name: 'Actions for db-0' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Ask about shop/db-1' }));
    expect(onAsk).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ name: 'db-1', namespace: 'shop' }));
  });

  it('draws Ask disabled while it cannot run', async () => {
    await renderOnDashboard(<CompactNeedsAttention {...all([problem('db-0')])} onAsk={onAsk} canAsk={false} />);
    expect(screen.getByRole('button', { name: 'Ask about shop/db-0' })).toBeDisabled();
  });

  it('says when nothing needs attention', async () => {
    await renderOnDashboard(<CompactNeedsAttention {...all([])} onAsk={onAsk} canAsk />);
    expect(
      compactRows()
        .slice(1)
        .map((r) => r.textContent),
    ).toEqual(['Nothing needs attention']);
  });

  it('waits for the pods behind a spinner', async () => {
    await renderOnDashboard(<CompactNeedsAttention onAsk={onAsk} canAsk />);
    expect(screen.getByText('Loading…')).toBeInTheDocument();
  });
});
