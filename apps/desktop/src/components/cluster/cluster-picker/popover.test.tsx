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

import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

// Mocks ---------------------------------------------------------------

// The window's cluster, the contexts it can switch to, and the dialog host its footer asks.
const { activeCluster, kubeContexts, unresolvedClusters, setCluster, openDialog } = vi.hoisted(() => ({
  activeCluster: { current: { clusterID: undefined as string | undefined, standing: '', phase: 'live' } },
  kubeContexts: { current: new Array<unknown>() },
  unresolvedClusters: { current: new Set<string>() },
  setCluster: vi.fn(),
  openDialog: vi.fn(),
}));
vi.mock('@/lib/active-cluster', () => ({ useActiveCluster: () => ({ ...activeCluster.current, setCluster }) }));
vi.mock('@/lib/kube-config', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/kube-config')>()),
  // Null before the clusters snapshot, as the provider's is.
  useKubeConfig: () => ({
    kubeConfig:
      activeCluster.current.phase === 'connecting'
        ? null
        : {
            contexts: kubeContexts.current,
            switchable: (kubeContexts.current as { clusterID: string }[]).filter(
              (c) => !unresolvedClusters.current.has(c.clusterID),
            ),
          },
  }),
}));
vi.mock('@/lib/dialog', () => ({ useDialog: () => ({ openDialog }) }));
// The records only; the lookups over them are the real ones.
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: () => ({
    clusters: [],
    unresolved: (id: string) => unresolvedClusters.current.has(id),
    settled: unresolvedClusters.current.size === 0,
  }),
}));

// The focused log view, which a switch clears.
const { clearView } = vi.hoisted(() => ({ clearView: vi.fn() }));
vi.mock('@/lib/logs-view', () => ({ useLogsView: () => ({ clear: clearView }) }));

// The picker navigates itself rather than going through `setCluster`, so the router
// is the seam for what it writes — and for where the window is, which decides
// whether the switch also has a chat route to leave.
const { navigate, location } = vi.hoisted(() => ({ navigate: vi.fn(), location: { pathname: '/dashboard' } }));
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigate,
  useLocation: ({ select }: { select: (loc: { pathname: string }) => unknown }) => select(location),
}));

const { ClusterPicker } = await import('./popover');

// Helpers -------------------------------------------------------------

// Each context's record is `id-<name>`; the window is ready on the first unless told.
function serveContexts(names: string[], over: { current?: string; phase?: string; standing?: string } = {}) {
  const current = over.current ?? names[0];
  activeCluster.current = {
    clusterID: current && `id-${current}`,
    standing: over.standing ?? (current ? 'ready' : 'none-selected'),
    phase: over.phase ?? 'live',
  };
  kubeContexts.current = names.map((name) => ({
    clusterID: `id-${name}`,
    name,
    cluster: name,
    user: name,
    clusterEntry: null,
  }));
}

async function openPicker() {
  const user = userEvent.setup();
  render(
    <ClusterPicker anchorRef={{ current: null }}>
      <button type="button">Open picker</button>
    </ClusterPicker>,
  );
  await user.click(screen.getByRole('button', { name: 'Open picker' }));
  await screen.findByText('Clusters');
  return user;
}

const row = (name: string) => screen.getByText(name, { selector: '[data-testid="cluster-name"]' }).closest('button')!;

beforeEach(() => {
  vi.clearAllMocks();
  location.pathname = '/dashboard';
  unresolvedClusters.current = new Set();
  serveContexts(['prod', 'staging']);
});

// Tests ---------------------------------------------------------------

describe('ClusterPicker', () => {
  // A chat and a namespace belong to a cluster, so neither follows a cluster switch —
  // and the rest of the window's state does.
  it('switches cluster from a row, closing the panel’s chat and the namespace scope', async () => {
    const user = await openPicker();
    await user.click(row('staging'));

    expect(navigate).toHaveBeenCalledTimes(1);
    const { to, search } = navigate.mock.calls[0][0];
    expect(to).toBe('.');
    expect(search({ cluster: 'id-prod', resource: 'pods', namespace: 'checkout', chat: 'c1' })).toEqual({
      cluster: 'id-staging',
      resource: 'pods',
      namespace: undefined,
      chat: undefined,
    });
    expect(setCluster).not.toHaveBeenCalled();
    expect(screen.queryByText('Clusters')).not.toBeInTheDocument();
  });

  it('clears the focused log view on a switch', async () => {
    const user = await openPicker();
    await user.click(row('staging'));

    expect(clearView).toHaveBeenCalledTimes(1);
  });

  // In chat mode the open chat is the route, so the switch has to leave it: a chat of
  // the cluster the window just left would otherwise greet it with the out-of-scope
  // notice, which is for arriving at such a chat rather than for stepping off one.
  it('leaves an open chat for the new cluster’s unstarted one', async () => {
    location.pathname = '/chat/c1';
    const user = await openPicker();
    await user.click(row('staging'));

    const { to, search } = navigate.mock.calls[0][0];
    expect(to).toBe('/chat');
    expect(search({ cluster: 'id-prod' })).toEqual({ cluster: 'id-staging', namespace: undefined, chat: undefined });
  });

  it('closes without navigating when the window’s own cluster is picked', async () => {
    const user = await openPicker();
    await user.click(row('prod'));

    expect(navigate).not.toHaveBeenCalled();
    expect(clearView).not.toHaveBeenCalled();
    expect(screen.queryByText('Clusters')).not.toBeInTheDocument();
  });

  // Its retained row may say it is switchable when its current one cannot be read.
  it('omits an unresolved cluster', async () => {
    unresolvedClusters.current = new Set(['id-staging']);
    await openPicker();
    expect(screen.queryByText('staging', { selector: '[data-testid="cluster-name"]' })).not.toBeInTheDocument();
    expect(row('prod')).toBeInTheDocument();
  });

  // The window waits on its record, so a pick of it is a pick to make.
  it('marks no row current and writes a pick while the window is not ready', async () => {
    serveContexts(['prod', 'staging'], { standing: 'unsettled', current: '' });
    const user = await openPicker();
    expect(row('prod')).not.toHaveAttribute('aria-current');
    await user.click(row('prod'));
    expect(navigate.mock.calls[0][0].search({})).toMatchObject({ cluster: 'id-prod' });
  });

  // A replay may delete the row: the pick would leave the chat and then fall back.
  it('shows a reconnecting list’s rows, but holds a pick until it is live', async () => {
    serveContexts(['prod', 'staging'], { phase: 'reconnecting' });
    const user = await openPicker();
    expect(screen.getByText('Reconnecting… You can switch once it’s done.')).toBeInTheDocument();
    expect(row('staging')).toBeDisabled();
    await user.click(row('staging'));
    expect(navigate).not.toHaveBeenCalled();
  });

  // The trigger says it can't read the cluster, so the popup must not say there is none.
  it('says it cannot read the clusters when every cluster is unresolved', async () => {
    serveContexts(['prod']);
    unresolvedClusters.current = new Set(['id-prod']);
    await openPicker();
    expect(screen.getByText('Kubetail can’t read your clusters’ settings.')).toBeInTheDocument();
    expect(screen.queryByText('No kubeconfig')).not.toBeInTheDocument();
  });

  // A first frame that names an ID with no readable row leaves no context to list.
  it('says it cannot read the clusters when an unresolved cluster has nothing held', async () => {
    serveContexts([]);
    unresolvedClusters.current = new Set(['id-prod']);
    await openPicker();
    expect(screen.getByText('Kubetail can’t read your clusters’ settings.')).toBeInTheDocument();
  });

  it('opens the Clusters dialog from its footer, and closes', async () => {
    const user = await openPicker();
    await user.click(screen.getByRole('button', { name: 'Manage clusters…' }));

    expect(openDialog).toHaveBeenCalledWith('clusters');
    expect(screen.queryByText('Clusters')).not.toBeInTheDocument();
  });

  it('says it is still connecting, its footer still there', async () => {
    serveContexts([], { phase: 'connecting' });
    await openPicker();

    expect(screen.getByText('Connecting…')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Manage clusters…' })).toBeInTheDocument();
  });

  // The footer is how a user with no kubeconfig reaches the dialog's orphaned caches.
  it('says there is no kubeconfig once connected with none, its footer still there', async () => {
    serveContexts([], { phase: 'live' });
    await openPicker();

    expect(screen.getByText('No kubeconfig')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Manage clusters…' })).toBeInTheDocument();
  });

  it('focuses the filter on open', async () => {
    serveContexts(['a', 'b', 'c', 'd', 'e', 'f']);
    await openPicker();

    // The popup moves focus once it has opened.
    await waitFor(() => expect(screen.getByRole('textbox', { name: 'Filter clusters' })).toHaveFocus());
  });

  // jsdom lays nothing out, so this checks the style that sizes it.
  it('is at least 640px wide, wider than the omnibox it hangs from, and capped to the frame', async () => {
    serveContexts(['a']);
    await openPicker();
    const popup = screen.getByTestId('cluster-picker');
    expect(popup.style.width).toBe('max(var(--anchor-width), 640px)');
    // The room `OmniboxPopover`'s positioner leaves inside the window frame.
    expect(popup.style.maxWidth).toBe('var(--available-width)');
  });
});
