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

import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

// Mocks ---------------------------------------------------------------

// The window's cluster and the contexts its picker lists. A context provider draws its
// readers again when its value changes; `kubeChanged` does that after a `serveContexts`.
const { active, kubeContexts, records, openDialog, kube } = vi.hoisted(() => ({
  active: { current: {} as { clusterID?: string; standing: string; phase: string; heldRow?: boolean } },
  kubeContexts: { current: [] as unknown[] },
  // The cluster records the dot reads its verdict from.
  records: { current: [] as import('@/lib/clusters').Cluster[] },
  openDialog: vi.fn(),
  kube: { version: 0, listeners: new Set<() => void>() },
}));
vi.mock('@/lib/active-cluster', async () => {
  const { useSyncExternalStore } = await import('react');
  const subscribe = (listener: () => void) => {
    kube.listeners.add(listener);
    return () => kube.listeners.delete(listener);
  };
  return {
    useActiveCluster: () => {
      useSyncExternalStore(subscribe, () => kube.version);
      const { clusterID, standing, phase } = active.current;
      return { cluster: records.current.find((r) => r.id === clusterID), clusterID, standing, phase };
    },
  };
});
vi.mock('@/lib/kube-config', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/kube-config')>()),
  useKubeConfig: () => ({
    kubeConfig: { contexts: kubeContexts.current, switchable: kubeContexts.current },
    canSwitchTo: () => true,
  }),
}));
const kubeChanged = () =>
  act(() => {
    kube.version += 1;
    kube.listeners.forEach((l) => l());
  });
vi.mock('@/lib/dialog', () => ({ useDialog: () => ({ openDialog }), useDialogHost: () => null }));

// The status popover's streams, for the record the window is on.
vi.mock('@/lib/cluster-diagnostics', () => ({
  useClusterCacheStatsStateWatch: () => null,
  useClusterDataRateSampleFeed: () => null,
  useClusterScheduleStateWatch: () => ({ atMs: null, probing: false, failures: 0 }),
}));

// Its retry sends a mutation; nothing here presses it.
vi.mock('@/components/primitives/retry-button', () => ({ RetryButton: () => null }));

// The focused log view, which a switch clears.
const { clearView } = vi.hoisted(() => ({ clearView: vi.fn() }));
vi.mock('@/lib/logs-view', () => ({ useLogsView: () => ({ clear: clearView }) }));

// The lookups over the records are the real ones.
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: () => ({ clusters: records.current, unresolved: () => false }),
}));

// The picker navigates itself rather than going through `setCluster`, so
// the router is the seam for what it writes — and for where the window is, which
// decides whether the switch also has a chat route to leave. `mode-tabs.test.tsx` runs
// the tabs on the real router.
const { navigate, location } = vi.hoisted(() => ({ navigate: vi.fn(), location: { pathname: '/dashboard' } }));
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigate,
  useLocation: ({ select }: { select: (loc: { pathname: string }) => unknown }) => select(location),
  Link: ({ to, children, ...props }: { to: string; children?: ReactNode } & Record<string, unknown>) => (
    <a href={to} {...props}>
      {children}
    </a>
  ),
}));

const { ContextOmnibox } = await import('./omnibox');
const { clusterRecord } = await import('@/test-utils');
type Cluster = import('@/lib/clusters').Cluster;

// Helpers -------------------------------------------------------------

// One record per name, `id-<name>`, the window on the first unless told: ready while it
// has a record, else as `standing` says.
function serveContexts(
  names: string[],
  over: { context?: string; phase?: string; standing?: string; clusterEntry?: Record<string, unknown> | null } = {},
) {
  const context = over.context ?? names[0] ?? '';
  records.current = names.map((name) => {
    const record = clusterRecord({ context: name });
    if (name === context && over.clusterEntry !== undefined) {
      record.status.source.kubeconfig!.cluster.entry = over.clusterEntry as never;
    }
    return record;
  });
  kubeContexts.current = names.map((name) => ({
    clusterID: `id-${name}`,
    name,
    cluster: name,
    user: name,
    clusterEntry: records.current.find((r) => r.id === `id-${name}`)!.status.source.kubeconfig!.cluster.entry,
  }));
  let standing = over.standing;
  if (!standing) {
    if (context !== '') standing = 'ready';
    else if (over.phase === 'connecting') standing = 'connecting';
    else standing = names.length > 0 ? 'none-selected' : 'no-clusters';
  }
  active.current = {
    clusterID: context === '' ? undefined : `id-${context}`,
    standing,
    phase: over.phase ?? 'live',
  };
}

const trigger = () => screen.getByRole('button', { name: /^cluster:/i });
const statusButton = () => screen.getByRole('button', { name: /^cluster status:/i });

// The picker portals in asynchronously, so wait for its heading rather than reading it.
const pickerOpened = () => screen.findByText('Clusters', { selector: 'p' });
const pickerRow = (name: string) =>
  screen.getByText(name, { selector: '[data-testid="cluster-name"]' }).closest('button')!;

beforeEach(() => {
  vi.clearAllMocks();
  location.pathname = '/dashboard';
  serveContexts(['prod', 'staging']);
});

// Tests ---------------------------------------------------------------

describe('ContextOmnibox', () => {
  it('reads as one control, the cluster the window is on', () => {
    render(<ContextOmnibox />);
    expect(screen.getByTestId('context-omnibox').contains(trigger())).toBe(true);
  });

  it('is a 38px white outlined pill with a shadow', () => {
    render(<ContextOmnibox />);
    const box = screen.getByTestId('context-omnibox');
    expect(box).toHaveClass('h-9.5', 'min-w-0', 'rounded-full', 'px-1', 'py-0.75');
    expect(box).toHaveClass('bg-white', 'dark:bg-input/30', 'shadow-xs', 'inset-ring-app-bar-control-border');
    // No cap of its own: a long name shows whole while the column has room for it.
    expect(box.className).not.toMatch(/max-w-/);
  });

  // It fits its content, so the container that compacts it is the column around it.
  it('fits its content, centred in a container that fills the column', () => {
    render(<ContextOmnibox />);
    const box = screen.getByTestId('context-omnibox');
    expect(box).not.toHaveClass('w-full');
    expect(box).not.toHaveClass('@container');
    expect(box.parentElement).toHaveClass('@container', 'w-full', 'justify-center');
  });

  it('holds the cluster chip, then the Chat and Dashboard tabs', () => {
    render(<ContextOmnibox />);
    const [group, tabs] = Array.from(screen.getByTestId('context-omnibox').children);
    const chip = group.firstElementChild!;
    expect(chip).toBe(screen.getByTestId('cluster-chip'));
    expect(chip.contains(statusButton())).toBe(true);
    expect(chip.contains(trigger())).toBe(true);
    expect(tabs).toBe(screen.getByRole('navigation', { name: 'View' }));
    expect(screen.getByRole('link', { name: 'Chat' })).toHaveAttribute('href', '/chat');
    expect(screen.getByRole('link', { name: 'Dashboard' })).toHaveAttribute('href', '/dashboard');
  });

  it('draws the chip as the status button and a left-aligned, semibold 13px name', () => {
    render(<ContextOmnibox />);
    expect(screen.getByTestId('cluster-chip')).toHaveClass('h-8', 'pl-1.5', 'gap-0.5');
    expect(statusButton()).toHaveClass('size-7', 'rounded-full', 'text-muted-foreground');
    const name = screen.getByTestId('cluster-trigger-name');
    expect(name).toHaveClass('truncate', 'font-semibold', 'text-foreground');
    expect(name.parentElement).toHaveClass('text-[13px]');
    expect(name.parentElement).not.toHaveClass('justify-center');
    expect(trigger()).toHaveClass('pl-1.5', 'pr-1');
  });

  // jsdom lays nothing out, so the classes stand in for the order things give way.
  it('gives up the room after the name before truncating it', () => {
    render(<ContextOmnibox />);
    const group = screen.getByTestId('cluster-chip-group');
    expect(group).toHaveClass('flex', 'min-w-0');
    const [chip, room] = Array.from(group.children);
    expect(chip).toHaveClass('shrink-0', 'max-w-full');
    expect(room).toHaveClass('w-2');
    expect(room).not.toHaveClass('shrink-0');
    expect(room).toHaveAttribute('aria-hidden', 'true');
  });

  // The two controls in the chip hover apart, each its own round wash.
  it('gives the status button and the trigger a hover each, not the chip', () => {
    render(<ContextOmnibox />);
    expect(screen.getByTestId('cluster-chip')).not.toHaveClass('hover:bg-app-bar-hover');
    expect(statusButton()).toHaveClass('rounded-full', 'hover:bg-app-bar-hover');
    expect(trigger()).toHaveClass('rounded-full', 'hover:bg-app-bar-hover');
  });

  // A strip of the pill outside every control would take a press and open nothing.
  it('covers the pill’s padding and gaps with its controls’ hit areas', () => {
    render(<ContextOmnibox />);
    // From inside the status button's own 1px border: the chip's 6px and the pill's 4px to
    // its left, half the 2px gap to its right, and the chip's 2px and the pill's 3px above
    // and below.
    expect(statusButton()).toHaveClass(
      'border',
      'border-transparent',
      'after:-left-2.75',
      'after:-right-0.5',
      'after:-inset-y-1.5',
    );
    // The trigger's reaches the other half of that gap, the room after the chip and the
    // pill's top and bottom.
    expect(trigger()).toHaveClass('h-full', 'after:-left-px', 'after:-right-2', 'after:-inset-y-0.75');
    // The track's reaches to the pill's edge.
    expect(screen.getByRole('navigation', { name: 'View' })).toHaveClass(
      'shrink-0',
      'after:left-0',
      'after:-right-1',
      'after:-inset-y-0.75',
    );
  });

  // Over the content, the hit area would take the hover from the TLS badge and the status
  // dot, and their tooltips with it. `isolate` keeps it above the pill's own fill.
  it('lays each control’s hit area behind its content', () => {
    render(<ContextOmnibox />);
    for (const control of [statusButton(), trigger(), screen.getByRole('navigation', { name: 'View' })]) {
      expect(control).toHaveClass('relative', 'isolate', 'after:absolute', 'after:-z-10');
    }
  });

  it('compacts to a narrow pill, keeping every control and the TLS warning', () => {
    serveContexts(['prod'], { clusterEntry: { server: 'https://prod:6443', insecureSkipTLSVerify: true } });
    render(<ContextOmnibox />);
    expect(screen.getByTestId('context-omnibox').parentElement).toHaveClass('@container');
    expect(screen.getByTestId('cluster-chip')).toHaveClass('@max-[14rem]:pl-0');
    expect(statusButton()).toHaveClass('@max-[14rem]:after:-left-1.25');
    expect(screen.getByTestId('cluster-trigger-name')).toHaveClass('truncate');
    expect(screen.getByTestId('cluster-trigger-name').parentElement).toHaveClass('@max-[14rem]:gap-1');
    // The words give way to an icon, the warning's tooltip and spoken name kept.
    const badge = screen.getByTitle(/insecure-skip-tls-verify/);
    expect(badge).toHaveClass('shrink-0', '@max-sm:px-0.5');
    expect(badge.querySelector('svg')).toHaveClass('hidden', '@max-sm:block');
    expect(screen.getByText('Unverified TLS')).toHaveClass('@max-sm:sr-only');
  });

  it('opts out of the app bar’s drag region', () => {
    render(<ContextOmnibox />);
    // Pressing a control's padding should no more move the window than a
    // browser's address bar does.
    expect(screen.getByTestId('context-omnibox')).toHaveAttribute('data-tauri-drag-region', 'false');
  });

  it('shows the cluster in view', () => {
    serveContexts(['prod', 'staging'], { context: 'staging' });
    render(<ContextOmnibox />);
    expect(trigger()).toHaveTextContent('staging');
  });

  it.each([
    ['name', () => screen.getByText('prod', { selector: '[data-testid="cluster-trigger-name"]' })],
    ['TLS badge', () => screen.getByText('Unverified TLS')],
  ])('opens the cluster picker from the trigger’s %s', async (_part, target) => {
    serveContexts(['prod'], { clusterEntry: { server: 'https://prod:6443', insecureSkipTLSVerify: true } });
    const user = userEvent.setup();
    render(<ContextOmnibox />);

    await user.click(target());
    expect(await pickerOpened()).toBeInTheDocument();
  });

  it('opens the cluster’s status, and not the picker, from the server icon', async () => {
    const user = userEvent.setup();
    render(<ContextOmnibox />);

    await user.click(statusButton());
    expect(await screen.findByTestId('cluster-status')).toHaveAccessibleName('Cluster status');
    expect(screen.queryByText('Clusters', { selector: 'p' })).not.toBeInTheDocument();
  });

  // jsdom lays nothing out, so the positioner's alignment stands in for where it hangs.
  it('centres the status under the omnibox, as the picker is', async () => {
    const user = userEvent.setup();
    render(<ContextOmnibox />);

    await user.click(statusButton());
    const popup = await screen.findByTestId('cluster-status');
    await waitFor(() => expect(popup.closest('[data-align]')).toHaveAttribute('data-align', 'center'));
  });

  it('switches cluster from a picker row', async () => {
    const user = userEvent.setup();
    render(<ContextOmnibox />);

    await user.click(trigger());
    await pickerOpened();
    await user.click(pickerRow('staging'));

    expect(navigate).toHaveBeenCalledTimes(1);
    expect(navigate.mock.calls[0][0].search({ cluster: 'id-prod' })).toEqual({
      cluster: 'id-staging',
      namespace: undefined,
      chat: undefined,
    });
  });

  it('colours the server icon’s dot with the window’s cluster’s verdict, its summary as the title', () => {
    const dot = () => within(statusButton()).getByTestId('cluster-dot');
    records.current = [clusterRecord({ context: 'prod' })];
    const { unmount } = render(<ContextOmnibox />);
    expect(dot()).toHaveAttribute('data-tone', 'ok');
    expect(dot()).toHaveAttribute('title', 'Active · Current');
    expect(statusButton()).toHaveAccessibleName('Cluster status: Active · Current');
    unmount();

    records.current = [clusterRecord({ context: 'prod', connected: 'False' })];
    render(<ContextOmnibox />);
    expect(dot()).toHaveAttribute('data-tone', 'error');
    expect(dot()).toHaveAttribute('title', 'Disconnected · Stalled');
  });

  it('turns an arrow in place of the dot while the cluster syncs, held still under reduced motion', () => {
    records.current = [clusterRecord({ context: 'prod', reason: 'Syncing' })];
    const { unmount } = render(<ContextOmnibox />);
    const dot = within(statusButton()).getByTestId('cluster-dot');
    expect(dot).toHaveAttribute('data-syncing');
    expect(dot).toHaveAttribute('data-tone', 'ok');
    expect(dot).toHaveAttribute('title', 'Active · Syncing');
    expect(dot.querySelector('svg')).toHaveClass('animate-spin', 'motion-reduce:animate-none');
    unmount();

    records.current = [clusterRecord({ context: 'prod' })];
    render(<ContextOmnibox />);
    expect(within(statusButton()).getByTestId('cluster-dot')).not.toHaveAttribute('data-syncing');
  });

  it('warns when the cluster is reached with its certificate unchecked', () => {
    serveContexts(['prod'], { clusterEntry: { server: 'https://prod:6443', insecureSkipTLSVerify: true } });
    render(<ContextOmnibox />);
    // The one place the app says a connection goes unverified.
    expect(screen.getByText('Unverified TLS').parentElement).toHaveAttribute(
      'title',
      expect.stringContaining('insecure-skip-tls-verify'),
    );
  });

  it('warns for a plain http server too', () => {
    serveContexts(['prod'], { clusterEntry: { server: 'http://localhost:8080', insecureSkipTLSVerify: false } });
    render(<ContextOmnibox />);
    expect(screen.getByText('Unverified TLS').parentElement).toHaveAttribute(
      'title',
      expect.stringContaining('plain http'),
    );
  });

  // The button's name replaces its contents for a screen reader, the badge's words with them.
  it.each([
    { reason: 'insecure-skip-tls-verify', entry: { server: 'https://prod:6443', insecureSkipTLSVerify: true } },
    { reason: 'a plain http server', entry: { server: 'http://localhost:8080', insecureSkipTLSVerify: false } },
  ])('announces the warning with the cluster for $reason', ({ entry }) => {
    serveContexts(['prod'], { clusterEntry: entry });
    render(<ContextOmnibox />);
    expect(trigger()).toHaveAccessibleName('Cluster: prod, unverified TLS');
  });

  it('announces a verified cluster by name alone', () => {
    serveContexts(['prod'], { clusterEntry: { server: 'https://prod:6443', insecureSkipTLSVerify: false } });
    render(<ContextOmnibox />);
    expect(trigger()).toHaveAccessibleName('Cluster: prod');
  });

  it('stays quiet for a verified cluster', () => {
    serveContexts(['prod'], { clusterEntry: { server: 'https://prod:6443', insecureSkipTLSVerify: false } });
    render(<ContextOmnibox />);
    expect(screen.queryByText('Unverified TLS')).not.toBeInTheDocument();
  });

  it('keeps the cluster in view while the context list grows', () => {
    render(<ContextOmnibox />);
    serveContexts(['prod', 'staging', 'qa']);
    kubeChanged();
    expect(trigger()).toHaveTextContent('prod');
  });

  it('keeps saying it is connecting while the context watch answers again', () => {
    serveContexts([], { phase: 'connecting' });
    render(<ContextOmnibox />);
    kubeChanged();
    expect(trigger()).toHaveTextContent('Connecting…');
  });

  it('says it is still connecting rather than "No kubeconfig"', () => {
    serveContexts([], { phase: 'connecting' });
    render(<ContextOmnibox />);
    expect(screen.getByRole('button', { name: 'Cluster: connecting' })).toHaveTextContent('Connecting…');
  });

  // About 22px is left for the words at the window's 600px minimum: the spinner and the
  // bare icon say it, and the button's name keeps the words.
  it.each([
    { phase: 'connecting' as const, words: 'Connecting…', name: 'Cluster: connecting' },
    { phase: 'live' as const, words: 'No kubeconfig', name: 'Cluster: no kubeconfig' },
    { phase: 'live' as const, words: 'No cluster selected', name: 'Cluster: none selected', listed: ['prod'] },
  ])('drops "$words" in a narrow box, keeping it as the name', ({ phase, words, name, listed = [] }) => {
    serveContexts(listed, { phase, context: '' });
    render(<ContextOmnibox />);
    expect(screen.getByText(words)).toHaveClass('@max-[14rem]:hidden');
    expect(screen.getByRole('button', { name })).toBeInTheDocument();
  });

  // A window waits on its record in many ways, and says which.
  it.each([
    { standing: 'disabled', words: 'Disabled', name: 'Cluster: prod, disabled' },
    { standing: 'not-from-kubeconfig', words: 'Not from kubeconfig', name: 'Cluster: prod, not from kubeconfig' },
    { standing: 'context-gone', words: 'Not in kubeconfig', name: 'Cluster: prod, not in kubeconfig' },
    { standing: 'checking', words: 'Checking…', name: 'Cluster: prod, checking' },
    { standing: 'unreadable', words: 'Can’t read', name: 'Cluster: prod, can’t read' },
  ])('names the cluster and says it is $standing', ({ standing, words, name }) => {
    serveContexts(['prod'], { standing });
    render(<ContextOmnibox />);
    expect(trigger()).toHaveAccessibleName(name);
    expect(screen.getByTestId('cluster-trigger-name')).toHaveTextContent('prod');
    expect(screen.getByText(words)).toHaveClass('@max-[14rem]:hidden');
    expect(screen.queryByText('Unverified TLS')).not.toBeInTheDocument();
  });

  // The status reads a kubeconfig context and offers a reconnect Local-Server refuses on
  // any record that is not switchable.
  it.each([
    { what: 'disabled', standing: 'disabled', edit: (r: Cluster) => ({ ...r, spec: { ...r.spec, enabled: false } }) },
    {
      what: 'not from the kubeconfig',
      standing: 'not-from-kubeconfig',
      edit: (r: Cluster) => ({ ...r, spec: { ...r.spec, source: { kubeconfig: null } } }),
    },
    {
      what: 'out of the kubeconfig',
      standing: 'context-gone',
      edit: (r: Cluster) => ({
        ...r,
        status: { ...r.status, source: { kubeconfig: { ...r.status.source.kubeconfig!, isPresent: false } } },
      }),
    },
  ])('draws no status for a record $what, the bare icon in its place', ({ standing, edit }) => {
    serveContexts(['prod'], { standing });
    records.current = records.current.map(edit);
    render(<ContextOmnibox />);
    expect(screen.queryByRole('button', { name: /^cluster status/i })).not.toBeInTheDocument();
    expect(screen.getByTestId('cluster-trigger-name')).toHaveTextContent('prod');
  });

  // A held row's last word on TLS stands while its current one cannot be read.
  it('keeps the status and the TLS warning of an unreadable record’s held row', () => {
    serveContexts(['prod'], {
      standing: 'unreadable',
      clusterEntry: { server: 'https://prod:6443', insecureSkipTLSVerify: true },
    });
    render(<ContextOmnibox />);
    expect(trigger()).toHaveAccessibleName('Cluster: prod, can’t read, unverified TLS');
    expect(screen.getByText('Unverified TLS')).toBeInTheDocument();
    expect(statusButton()).toBeInTheDocument();
  });

  // Cluster names are attacker-controlled: two that differ only by an invisible character
  // must not read the same in the control that names the window's destination.
  it.each(['ready', 'disabled'])('spells out an invisible character in the name at %s', (standing) => {
    serveContexts(['prod'], { standing });
    records.current = records.current.map((r) => ({ ...r, spec: { ...r.spec, name: 'prod\u202e' } }));
    render(<ContextOmnibox />);
    expect(within(screen.getByTestId('cluster-trigger-name')).getByTitle('An invisible character')).toBeInTheDocument();
    expect(trigger().textContent).not.toContain('\u202e');
    expect(trigger().getAttribute('aria-label')).not.toContain('\u202e');
  });

  it.each([
    { standing: 'unreadable', words: 'Can’t read', name: 'Cluster: unknown, can’t read', title: 'Unknown cluster' },
    { standing: 'gone', words: 'Cluster removed', name: 'Cluster: removed', title: 'Cluster removed' },
    { standing: 'unsettled', words: 'Choose a cluster', name: 'Cluster: not picked', title: 'Choose a cluster' },
  ])('says $words with no record to name', ({ standing, words, name, title }) => {
    serveContexts(['prod'], { context: '', standing });
    render(<ContextOmnibox />);
    expect(trigger()).toHaveAccessibleName(name);
    expect(trigger()).toHaveTextContent(words);
    expect(trigger()).toHaveTextContent(title);
    expect(screen.queryByRole('button', { name: /^cluster status/i })).not.toBeInTheDocument();
  });

  // The picker still opens: a user with no kubeconfig reaches the dialog's orphaned
  // caches, and one whose window resolves no cluster picks one there.
  it.each([
    {
      what: 'there is no kubeconfig once connected with nothing in it',
      listed: [],
      name: 'Cluster: no kubeconfig',
      words: 'No kubeconfig',
    },
    {
      what: 'no cluster is selected when contexts are listed and none resolves',
      listed: ['prod', 'staging'],
      name: 'Cluster: none selected',
      words: 'No cluster selected',
    },
  ])('says $what, and still opens the picker', async ({ listed, name, words }) => {
    serveContexts(listed, { context: '', phase: 'live' });
    const user = userEvent.setup();
    render(<ContextOmnibox />);

    const empty = screen.getByRole('button', { name });
    expect(empty).toHaveTextContent(words);
    // No cluster, no status: the bare icon is the picker's.
    expect(screen.queryByRole('button', { name: /^cluster status/i })).not.toBeInTheDocument();
    expect(within(empty).getByTestId('cluster-glyph')).toBeInTheDocument();
    // Its hit area takes the status button's reach over the chip's and the pill's padding.
    expect(empty).toHaveClass('after:-left-2.5', '@max-[14rem]:after:-left-1');
    expect(empty).not.toHaveClass('pl-1.5');
    await user.click(empty);
    expect(await pickerOpened()).toBeInTheDocument();
  });
});
