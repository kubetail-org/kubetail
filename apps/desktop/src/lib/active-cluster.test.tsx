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

import { createRootRoute, createRoute, Link, Outlet, retainSearchParams } from '@tanstack/react-router';
import { act, screen, waitFor } from '@testing-library/react';
import { Provider as UrqlProvider } from 'urql';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  clusterOf,
  flushSubscriptionsSynchronously,
  mockTauriCore,
  pushClusterModified,
  pushClusters,
  pushCollectionWatchBookmark,
  renderWithRouter,
} from '@/test-utils';
import type { ClusterRow } from '@/test-utils';

// Mocks ---------------------------------------------------------------

// Frames pushed here are asserted on immediately.
flushSubscriptionsSynchronously();

const { invokeMock, channels, channelFor, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

// `_app`'s validator is the unit's input; the route's own tree is not.
vi.mock('@/routes/__root', async () => {
  const { createRootRoute: root } = await import('@tanstack/react-router');
  return { Route: root() };
});
vi.mock('@/layouts/app-layout', () => ({ AppLayout: () => null }));
vi.mock('@/components/shell/onboarding', () => ({ OnboardingGate: () => null }));
const writes = vi.hoisted(() => ({ settled: true }));
vi.mock('@/lib/cluster-writes', () => ({ useClusterWrites: () => ({ settled: writes.settled }) }));

const { createGraphqlClient } = await import('@/lib/graphql/client');
const { ClustersProvider } = await import('./clusters');
const { KubeConfigProvider } = await import('./kube-config');
const { validateAppSearch } = await import('@/routes/_app');
const { useActiveCluster, useFixWindowCluster } = await import('./active-cluster');

// Helpers -------------------------------------------------------------

// Every cluster ID the probe has drawn, in order, as the log windows read it.
const drawnIDs: (string | undefined)[] = [];

// Surfaces what the hook resolves, and a way to pick a cluster. Rendered on both pages.
function Probe() {
  const { scopeID, clusterID, cacheID, active, known, standing, ready, setCluster } = useActiveCluster();
  if (drawnIDs.at(-1) !== clusterID) drawnIDs.push(clusterID);
  return (
    <div>
      <div data-testid="active">
        {JSON.stringify({ scopeID: scopeID ?? null, clusterID: clusterID ?? null, standing, ready, known })}
      </div>
      <div data-testid="cache">{JSON.stringify({ cacheID: cacheID ?? null, active })}</div>
      <button type="button" onClick={() => setCluster('c')}>
        pick-c
      </button>
    </div>
  );
}

// Fixes the window's cluster in the param, as `AppLayout` does.
function Fixer() {
  useFixWindowCluster();
  return null;
}

// `_app`'s search, its validator and the middleware that carries it across a mode switch.
function buildTree({ fix = true } = {}) {
  const root = createRootRoute({
    component: () => (
      <UrqlProvider value={createGraphqlClient()}>
        <ClustersProvider>
          <KubeConfigProvider>
            {fix && <Fixer />}
            <Outlet />
          </KubeConfigProvider>
        </ClustersProvider>
      </UrqlProvider>
    ),
  });
  const app = createRoute({
    getParentRoute: () => root,
    id: 'app',
    validateSearch: validateAppSearch,
    search: { middlewares: [retainSearchParams(['cluster', 'resource', 'namespace', 'chat'])] },
    component: () => <Outlet />,
  });
  const chat = createRoute({
    getParentRoute: () => app,
    path: '/chat',
    component: () => (
      <>
        <Probe />
        <Link to="/dashboard">to-dashboard</Link>
      </>
    ),
  });
  const dashboard = createRoute({
    getParentRoute: () => app,
    path: '/dashboard',
    component: () => (
      <>
        <div>dashboard-page</div>
        <Probe />
      </>
    ),
  });
  return root.addChildren([app.addChildren([chat, dashboard])]);
}

const resolved = () => JSON.parse(screen.getByTestId('active').textContent ?? '');

type Router = Awaited<ReturnType<typeof renderWithRouter>>['router'];
const search = (router: Router) => router.state.location.search as Record<string, unknown>;

function send(frame: unknown) {
  channelFor('clusterCollectionWatch').onmessage!(JSON.stringify(frame));
}

// Lists the clusters on a stream the transport has opened, so the list reads live.
const opened = new WeakSet<object>();
function listClusters(rows: ClusterRow[]) {
  const channel = channelFor('clusterCollectionWatch');
  if (!opened.has(channel)) {
    opened.add(channel);
    send({ type: 'open' });
  }
  pushClusters(channelFor, rows);
}

// A change to the cluster `id` whose item could not be read.
function pushUnread(id: string, type = 'Modified') {
  send({ type: 'next', payload: { data: { clusterCollectionWatch: { type, id, cluster: null } } } });
}

// A change carrying a raw record, for shapes `clusterOf` does not draw.
function pushRecord(record: ReturnType<typeof clusterOf>, type = 'Modified') {
  send({ type: 'next', payload: { data: { clusterCollectionWatch: { type, id: record.id, cluster: record } } } });
}

// Drops the clusters watch's transport and opens its retry; its replay has not begun.
async function reconnectClusters() {
  await act(async () => {
    send({ type: 'complete' });
    await vi.advanceTimersByTimeAsync(1_000);
  });
  await act(async () => send({ type: 'open' }));
}

afterEach(() => {
  vi.useRealTimers();
});

beforeEach(() => {
  drawnIDs.length = 0;
  writes.settled = true;
  invokeMock.mockReset();
  channels.length = 0;
  let id = 0;
  invokeMock.mockImplementation(async (cmd: string) => {
    if (cmd === 'graphql_subscribe') {
      id += 1;
      return id;
    }
    if (cmd === 'graphql_unsubscribe') return undefined;
    throw new Error(`unexpected ${cmd}`);
  });
});

// Tests ---------------------------------------------------------------

describe('useActiveCluster', () => {
  it('takes the ID from the URL alone, before any clusters frame', async () => {
    await renderWithRouter(buildTree(), '/chat?cluster=a');
    expect(resolved()).toEqual({ scopeID: 'a', clusterID: null, standing: 'connecting', ready: false, known: true });
  });

  it('resolves the record the param names', async () => {
    await renderWithRouter(buildTree(), '/chat?cluster=b');
    await act(async () => {
      listClusters([
        { id: 'a', name: 'prod', current: true },
        { id: 'b', name: 'staging' },
      ]);
    });
    expect(resolved()).toEqual({ scopeID: 'b', clusterID: 'b', standing: 'ready', ready: true, known: true });
  });

  it("resolves the user's default cluster ahead of the kubeconfig's current context", async () => {
    await renderWithRouter(buildTree({ fix: false }), '/chat');
    await act(async () => {
      listClusters([
        { id: 'a', name: 'prod', current: true },
        { id: 'b', name: 'staging', isDefault: true },
      ]);
    });
    expect(resolved()).toMatchObject({ scopeID: 'b', clusterID: 'b', standing: 'ready' });
  });

  it('joins the cluster to its active cache', async () => {
    await renderWithRouter(buildTree(), '/chat?cluster=a');
    await act(async () => {
      listClusters([{ id: 'a', name: 'prod' }]);
    });
    expect(JSON.parse(screen.getByTestId('cache').textContent ?? '')).toEqual({ cacheID: null, active: false });

    await act(async () => {
      channelFor('clusterCacheCollectionWatch').onmessage!(
        JSON.stringify({
          type: 'next',
          payload: {
            data: {
              clusterCacheCollectionWatch: {
                type: 'Added',
                id: 'cache-a',
                cache: { id: 'cache-a', clusterID: 'a', spec: { serverUid: 'uid-a' } },
              },
            },
          },
        }),
      );
      pushCollectionWatchBookmark(channelFor, 'clusterCacheCollectionWatch', 'cache');
    });
    expect(JSON.parse(screen.getByTestId('cache').textContent ?? '')).toEqual({ cacheID: 'cache-a', active: true });
  });

  it('setCluster writes the ID, and the mode switch keeps it', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat');
    await act(async () => {
      listClusters([
        { id: 'a', name: 'prod', current: true },
        { id: 'c', name: 'staging' },
      ]);
    });

    act(() => screen.getByRole('button', { name: 'pick-c' }).click());
    await waitFor(() => expect(search(router).cluster).toBe('c'));
    expect(resolved()).toMatchObject({ clusterID: 'c', standing: 'ready' });

    act(() => screen.getByRole('link', { name: 'to-dashboard' }).click());
    await waitFor(() => expect(screen.getByText('dashboard-page')).toBeInTheDocument());
    expect(search(router).cluster).toBe('c');
  });

  it('moves no window on a rename', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat?cluster=a');
    await act(async () => {
      listClusters([{ id: 'a', name: 'staging', current: true }]);
    });
    const before = router.state.location.href;

    // Local-Server keeps the old record, its context gone, and makes a new one.
    await act(async () => {
      pushClusterModified(channelFor, { id: 'a', name: 'staging', present: false });
      pushRecord(clusterOf({ id: 'b', name: 'stg', current: true }), 'Added');
    });
    expect(search(router).cluster).toBe('a');
    expect(resolved()).toMatchObject({ clusterID: 'a', standing: 'context-gone', ready: false });
    expect(router.state.location.href).toBe(before);
  });

  it('chooses no default while a row never arrives, and a pick still writes', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat');
    await act(async () => {
      listClusters([{ id: 'c', name: 'prod', current: true }]);
      pushUnread('b', 'Added');
    });
    expect(resolved()).toEqual({ scopeID: null, clusterID: null, standing: 'unsettled', ready: false, known: false });
    expect(search(router).cluster).toBeUndefined();

    act(() => screen.getByRole('button', { name: 'pick-c' }).click());
    await waitFor(() => expect(search(router).cluster).toBe('c'));
    expect(resolved()).toMatchObject({ clusterID: 'c', standing: 'ready' });
  });

  it('waits on a default whose current row is unreadable', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat');
    const entries = router.history.length;
    await act(async () => {
      send({ type: 'open' });
      // B's last row says it is not the default, and its update cannot be read.
      send({
        type: 'next',
        payload: {
          data: { clusterCollectionWatch: { type: 'Added', id: 'b', cluster: clusterOf({ id: 'b', name: 'b' }) } },
        },
      });
      send({
        type: 'next',
        payload: {
          data: {
            clusterCollectionWatch: {
              type: 'Added',
              id: 'c',
              cluster: clusterOf({ id: 'c', name: 'c', current: true }),
            },
          },
        },
      });
      pushCollectionWatchBookmark(channelFor, 'clusterCollectionWatch', 'cluster');
      pushUnread('b');
    });
    expect(search(router).cluster).toBeUndefined();
    expect(resolved()).toMatchObject({ standing: 'unsettled' });

    await act(async () => {
      pushClusterModified(channelFor, { id: 'b', name: 'b', isDefault: true });
    });
    await waitFor(() => expect(search(router).cluster).toBe('b'));
    expect(router.history.length).toBe(entries);
  });

  it('waits for a settled list before replacing an absent ID', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat?cluster=a');
    const entries = router.history.length;
    await act(async () => {
      listClusters([{ id: 'c', name: 'c', current: true }]);
      pushUnread('b', 'Added');
    });
    expect(resolved()).toMatchObject({ scopeID: 'a', clusterID: null, standing: 'gone' });
    expect(search(router).cluster).toBe('a');

    await act(async () => {
      pushRecord(clusterOf({ id: 'b', name: 'b', isDefault: true }), 'Added');
    });
    await waitFor(() => expect(search(router).cluster).toBe('b'));
    expect(router.history.length).toBe(entries);
  });

  it('removes an absent ID when there is no default', async () => {
    const { router } = await renderWithRouter(buildTree(), '/dashboard?cluster=a&resource=pods');
    await act(async () => {
      listClusters([{ id: 'b', name: 'b' }]);
    });
    await waitFor(() => expect(search(router).cluster).toBeUndefined());
    expect(search(router).resource).toBe('pods');
    expect(resolved()).toMatchObject({ standing: 'none-selected', known: true });
  });

  it('says there are no clusters to pick when none is switchable', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat?cluster=a');
    await act(async () => {
      listClusters([{ id: 'b', name: 'b', enabled: false }]);
    });
    await waitFor(() => expect(search(router).cluster).toBeUndefined());
    expect(resolved()).toMatchObject({ standing: 'no-clusters' });
  });

  it('holds the window on a record it cannot read', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat?cluster=a');
    await act(async () => {
      listClusters([{ id: 'a', name: 'prod' }]);
      pushUnread('a');
    });
    expect(resolved()).toMatchObject({ clusterID: 'a', standing: 'unreadable', ready: false });
    expect(search(router).cluster).toBe('a');
  });

  it('holds the window on a record it has never read', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat?cluster=a');
    await act(async () => {
      listClusters([{ id: 'b', name: 'b', current: true }]);
      pushUnread('a', 'Added');
    });
    expect(resolved()).toMatchObject({ scopeID: 'a', clusterID: null, standing: 'unreadable' });
    expect(search(router).cluster).toBe('a');
  });

  it('shows the held row through a reconnect and starts no turn until the replay ends', async () => {
    vi.useFakeTimers();
    await renderWithRouter(buildTree(), '/chat?cluster=a');
    await act(async () => {
      listClusters([{ id: 'a', name: 'prod' }]);
    });
    expect(resolved()).toMatchObject({ standing: 'ready', ready: true });

    await reconnectClusters();
    expect(resolved()).toMatchObject({ clusterID: 'a', standing: 'ready', ready: false });

    await act(async () => {
      pushClusters(channelFor, [{ id: 'a', name: 'prod' }]);
    });
    expect(resolved()).toMatchObject({ standing: 'ready', ready: true });
  });

  // The replay may yet bring the default the window would open on.
  it('says a window with no cluster is connecting while the clusters reconnect', async () => {
    vi.useFakeTimers();
    await renderWithRouter(buildTree({ fix: false }), '/chat');
    await act(async () => {
      listClusters([{ id: 'a', name: 'prod', enabled: false }]);
    });
    expect(resolved()).toMatchObject({ standing: 'no-clusters' });

    await reconnectClusters();
    expect(resolved()).toMatchObject({ standing: 'connecting', known: false });
  });

  it('reads a record unread before a reconnect as unreadable through its replay', async () => {
    vi.useFakeTimers();
    await renderWithRouter(buildTree(), '/chat?cluster=a');
    await act(async () => {
      listClusters([{ id: 'a', name: 'prod' }]);
      pushUnread('a');
    });
    await reconnectClusters();
    expect(resolved()).toMatchObject({ standing: 'unreadable', ready: false });
  });

  it('waits through a reconnect on a record the held list lacks', async () => {
    vi.useFakeTimers();
    const { router } = await renderWithRouter(buildTree(), '/chat?cluster=a');
    await act(async () => {
      listClusters([{ id: 'a', name: 'prod' }]);
    });
    await reconnectClusters();
    await act(async () => {
      await router.navigate({ to: '.', search: (prev) => ({ ...prev, cluster: 'n' }) });
    });
    expect(resolved()).toMatchObject({ scopeID: 'n', clusterID: null, standing: 'connecting' });
    expect(search(router).cluster).toBe('n');

    await act(async () => {
      pushClusters(channelFor, [
        { id: 'a', name: 'prod' },
        { id: 'n', name: 'new' },
      ]);
    });
    expect(resolved()).toMatchObject({ clusterID: 'n', standing: 'ready' });
  });

  describe('reads each reason for what it is', () => {
    const base = () => clusterOf({ id: 'a', name: 'prod' });
    it.each([
      {
        standing: 'disabled',
        record: () => {
          const r = base();
          return { ...r, spec: { ...r.spec, enabled: false, source: { kubeconfig: null } } };
        },
      },
      {
        standing: 'not-from-kubeconfig',
        record: () => {
          const r = base();
          return { ...r, spec: { ...r.spec, source: { kubeconfig: null } } };
        },
      },
      { standing: 'context-gone', record: () => clusterOf({ id: 'a', name: 'prod', present: false }) },
      {
        standing: 'checking',
        record: () => {
          const r = base();
          return { ...r, status: { ...r.status, source: { kubeconfig: null } } };
        },
      },
    ])('$standing', async ({ standing, record }) => {
      await renderWithRouter(buildTree(), '/chat?cluster=a');
      await act(async () => {
        listClusters([{ id: 'b', name: 'b', current: true }]);
        pushRecord(record() as unknown as ReturnType<typeof clusterOf>, 'Added');
      });
      expect(resolved()).toMatchObject({ clusterID: 'a', standing, ready: false });
    });
  });

  it('ignores a legacy kubeContext key', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat?kubeContext=staging&resource=pods');
    const entries = router.history.length;
    await act(async () => {
      listClusters([
        { id: 'a', name: 'staging' },
        { id: 'b', name: 'prod', isDefault: true },
      ]);
    });
    await waitFor(() => expect(search(router).cluster).toBe('b'));
    expect(search(router)).toMatchObject({ cluster: 'b', resource: 'pods' });
    expect(resolved()).toMatchObject({ clusterID: 'b', standing: 'ready' });
    expect(router.history.length).toBe(entries);
  });

  it('resolves nothing from a legacy kubeContext key with no default', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat?kubeContext=staging');
    await act(async () => {
      listClusters([{ id: 'a', name: 'staging' }]);
    });
    expect(search(router).cluster).toBeUndefined();
    expect(resolved()).toMatchObject({ clusterID: null, standing: 'none-selected' });
  });

  // A stale row can say a chat belongs to another cluster while the default waits.
  it('does not know the window has no cluster while the default waits', async () => {
    await renderWithRouter(buildTree(), '/chat');
    await act(async () => {
      listClusters([{ id: 'b', name: 'b' }]);
      pushUnread('b');
    });
    expect(resolved()).toMatchObject({ scopeID: null, known: false });
  });
});

describe('useFixWindowCluster', () => {
  it('writes nothing before the clusters snapshot is complete', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat');
    expect(search(router).cluster).toBeUndefined();
  });

  it('writes the default into the param, replacing the history entry', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat');
    const entries = router.history.length;
    await act(async () => {
      listClusters([
        { id: 'a', name: 'prod', current: true },
        { id: 'b', name: 'staging' },
      ]);
    });
    await waitFor(() => expect(search(router).cluster).toBe('a'));
    expect(router.history.length).toBe(entries);
  });

  it("waits for the list to show the window's own cluster writes", async () => {
    writes.settled = false;
    const { router } = await renderWithRouter(buildTree(), '/chat');
    await act(async () => {
      listClusters([
        { id: 'a', name: 'prod', current: true },
        { id: 'b', name: 'staging' },
      ]);
    });
    expect(search(router).cluster).toBeUndefined();

    writes.settled = true;
    await act(async () => {
      pushClusterModified(channelFor, { id: 'b', name: 'staging', isDefault: true });
    });
    await waitFor(() => expect(search(router).cluster).toBe('b'));
  });

  // The log windows close on a change from one cluster to another, so the default's ID,
  // provisional until the param holds it, must not move while the fix writes it.
  it('keeps the default’s ID while the fix writes it, closing no log window', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat');
    await act(async () => {
      listClusters([
        { id: 'a', name: 'prod', current: true },
        { id: 'b', name: 'staging' },
      ]);
    });
    await waitFor(() => expect(search(router).cluster).toBe('a'));
    expect(drawnIDs.filter((id) => id !== undefined)).toEqual(['a']);
  });

  it('keeps the window where it is when the default changes', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat');
    await act(async () => {
      listClusters([
        { id: 'a', name: 'prod', current: true },
        { id: 'b', name: 'staging' },
      ]);
    });
    await waitFor(() => expect(search(router).cluster).toBe('a'));

    await act(async () => {
      pushClusterModified(channelFor, { id: 'b', name: 'staging', isDefault: true });
    });
    expect(search(router).cluster).toBe('a');
    expect(resolved()).toMatchObject({ clusterID: 'a' });
  });

  it('writes nothing while no default resolves, then fixes the one that does', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat');
    await act(async () => {
      listClusters([{ id: 'a', name: 'prod' }]);
    });
    expect(search(router).cluster).toBeUndefined();
    expect(resolved()).toMatchObject({ standing: 'none-selected' });

    await act(async () => {
      pushClusterModified(channelFor, { id: 'a', name: 'prod', isDefault: true });
    });
    await waitFor(() => expect(search(router).cluster).toBe('a'));
  });

  it('never rewrites a param whose record is held, however it reads', async () => {
    const { router } = await renderWithRouter(buildTree(), '/chat?cluster=a');
    await act(async () => {
      listClusters([
        { id: 'a', name: 'prod', enabled: false },
        { id: 'b', name: 'staging', isDefault: true },
      ]);
    });
    expect(search(router).cluster).toBe('a');
    expect(resolved()).toMatchObject({ standing: 'disabled' });
  });
});
