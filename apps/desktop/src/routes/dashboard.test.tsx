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
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { DEFAULT_DASHBOARD_RESOURCE } from '@/lib/dashboard-resources';
import type { ServerKind } from '@/lib/dashboard-resources';
import { clusterRecord, renderWithRouter } from '@/test-utils';

// Mocks ---------------------------------------------------------------

// Stand in for the layout route, so the real dashboard route mounts without the
// provider stack `__root` builds. The test root comes back with it, to hang the
// tree from.
vi.mock('@/routes/_app', async () => {
  const { createRootRoute, createRoute, Outlet } = await import('@tanstack/react-router');
  const testRoot = createRootRoute();
  return {
    testRoot,
    // Stands in for the real layout route, which owns the `resource` and `namespace` params.
    Route: createRoute({
      getParentRoute: () => testRoot,
      id: 'app',
      validateSearch: (search: Record<string, unknown>) => ({
        ...(typeof search.resource === 'string' && search.resource.length > 0 ? { resource: search.resource } : {}),
        ...(typeof search.namespace === 'string' ? { namespace: search.namespace } : {}),
      }),
      component: () => <Outlet />,
    }),
  };
});

// The bar is covered by its own suite; this one checks what it is handed.
vi.mock('@/components/dashboard/breadcrumb-bar', () => ({
  DashboardBreadcrumbBar: ({
    resource,
    label,
    kind,
    object,
  }: {
    resource: string;
    label: string;
    kind?: ServerKind;
    object?: { namespace: string; name: string };
  }) => (
    <div
      data-testid="breadcrumb-bar"
      data-resource={resource}
      data-kind={kind?.kind}
      data-object={object && `${object.namespace}/${object.name}`}
    >
      {label}
    </div>
  ),
}));
// Both panels are covered by their own suites; this one is about which is picked and
// what each is handed.
// Its rows open and close an event through `onOpen`; two buttons stand in.
vi.mock('@/components/dashboard/events-table', () => ({
  EventsTable: ({ onOpen, ...props }: { onOpen: (uid: string | undefined) => void }) => (
    <>
      <div data-testid="events-table">{JSON.stringify(props)}</div>
      <button type="button" onClick={() => onOpen('a')}>
        open a
      </button>
      <button type="button" onClick={() => onOpen(undefined)}>
        close
      </button>
    </>
  ),
}));
// The table's rows press their actions through `onAction`, and open and close an object
// through `onOpen`; a button for each stands in.
vi.mock('@/components/dashboard/objects-table/table', () => ({
  ObjectsTable: ({
    onAction,
    onOpen,
    incidentsOf,
    ...props
  }: {
    onAction: (action: string, o: unknown) => void;
    onOpen: (uid: string | undefined) => void;
    incidentsOf: unknown;
  }) => (
    <>
      <div data-testid="objects-table">{JSON.stringify(props)}</div>
      {incidentsOf === objectIncidents && <div data-testid="object-incidents" />}
      <button type="button" onClick={() => onOpen('a')}>
        open object a
      </button>
      <button type="button" onClick={() => onOpen(undefined)}>
        close object
      </button>
      {['yaml', 'logs', 'ask'].map((action) => (
        <button
          key={action}
          type="button"
          onClick={() => onAction(action, { uid: 'u1', namespace: 'shop', name: 'web', rawJSON: {} })}
        >
          {action}
        </button>
      ))}
    </>
  ),
}));

// The YAML dialog has its own suite; this stand-in names the object it is handed.
type YamlDialogProps = { object?: { namespace: string; name: string }; onClose: () => void };
vi.mock('@/components/dashboard/object-yaml-dialog', () => ({
  ObjectYamlDialog: ({ object, onClose }: YamlDialogProps) =>
    object ? (
      <div data-testid="yaml-dialog" data-object={`${object.namespace}/${object.name}`}>
        <button type="button" onClick={onClose}>
          close yaml
        </button>
      </div>
    ) : null,
}));

// The join of incidents onto objects, which the page hands the table.
const { objectIncidents } = vi.hoisted(() => ({ objectIncidents: () => [] }));
vi.mock('@/lib/object-incidents', () => ({ useObjectIncidents: () => objectIncidents }));

const { askAbout, ready } = vi.hoisted(() => ({ askAbout: vi.fn(), ready: { logs: true, ask: true } }));
vi.mock('@/components/dashboard/ask-about-object', () => ({
  useAskAboutObject: () => ({ ask: askAbout, canAsk: ready.ask }),
}));
const { openObject } = vi.hoisted(() => ({ openObject: vi.fn() }));
vi.mock('@/lib/log-windows', () => ({ useLogWindows: () => ({ ready: ready.logs, openObject }) }));
// The page the dashboard chat's send would name, as the route last wrote it.
const { shownPage } = vi.hoisted(() => ({ shownPage: { current: [] as unknown[] } }));
vi.mock('@/lib/dashboard-view', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/dashboard-view')>()),
  useShowDashboardPage: (...args: unknown[]) => {
    shownPage.current = args;
  },
}));

const { useClusterCachedDataObjectsMock, useClusterCachedDataEventsMock } = vi.hoisted(() => ({
  useClusterCachedDataObjectsMock: vi.fn(),
  useClusterCachedDataEventsMock: vi.fn(),
}));
vi.mock('@/lib/cluster-cached-data-objects', () => ({ useClusterCachedDataObjects: useClusterCachedDataObjectsMock }));
vi.mock('@/lib/cluster-cached-data-events', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/cluster-cached-data-events')>()),
  useClusterCachedDataEvents: useClusterCachedDataEventsMock,
}));
// Whether the cluster has an active cache, which the Overview reads, and what the window
// waits on, which decides whether a page draws at all.
const { activeCache } = vi.hoisted(() => {
  const cache: { active: boolean; standing: string; cluster: unknown } = {
    active: true,
    standing: 'ready',
    cluster: undefined,
  };
  return { activeCache: cache };
});
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => ({
    cluster: activeCache.cluster,
    active: activeCache.active,
    standing: activeCache.standing,
  }),
}));
// The Overview's one read, before its first value.
vi.mock('@/lib/cluster-cached-data-overview', () => ({
  useClusterCachedDataOverviewStateWatch: () => ({ overview: undefined, phase: 'connecting' }),
}));
// The window's namespaces provider sits in the layout, above the route.
vi.mock('@/lib/cluster-namespaces', () => ({
  useClusterNamespaces: () => ({ namespaces: [], active: true, phase: 'live' }),
}));

// The catalog draws the page again on `catalog.emit()`, as its watch does on each frame.
const { useClusterCachedDataKindsMock, catalog } = vi.hoisted(() => {
  const listeners = new Set<() => void>();
  const state = { version: 0 };
  return {
    useClusterCachedDataKindsMock: vi.fn(),
    catalog: {
      state,
      subscribe: (listener: () => void) => {
        listeners.add(listener);
        return () => listeners.delete(listener);
      },
      emit: () => {
        state.version += 1;
        listeners.forEach((l) => l());
      },
    },
  };
});
vi.mock('@/lib/cluster-cached-data-kinds', async () => {
  const { useSyncExternalStore } = await import('react');
  return {
    useClusterCachedDataKinds: () => {
      useSyncExternalStore(catalog.subscribe, () => catalog.state.version);
      return useClusterCachedDataKindsMock();
    },
  };
});

const { testRoot, Route: appRoute } = (await import('@/routes/_app')) as unknown as {
  testRoot: import('@tanstack/react-router').AnyRoute;
  Route: import('@tanstack/react-router').AnyRoute;
};
const { Route: dashboardRoute } = await import('./dashboard');

// Helpers -------------------------------------------------------------

const KIND: ServerKind = {
  apiVersion: 'apps/v1',
  kind: 'Deployment',
  resource: 'deployments',
  scope: 'Namespaced',
  isCRD: false,
  count: 3,
  failingCount: 0,
  printerColumns: [],
};

const pod = (uid: string, namespace: string) => ({ uid, namespace, name: uid });
const event = (uid: string, involvedNamespace: string) => ({ uid, involvedNamespace });

beforeEach(() => {
  activeCache.active = true;
  activeCache.standing = 'ready';
  activeCache.cluster = undefined;
  askAbout.mockClear();
  ready.logs = true;
  ready.ask = true;
  openObject.mockClear();
  useClusterCachedDataObjectsMock.mockReturnValue({ objects: [], active: true, phase: 'live' });
  useClusterCachedDataEventsMock.mockReturnValue({ events: [], active: true, phase: 'live' });
});

// What the mocked component was last handed.
const propsOf = (testId: string) => JSON.parse(screen.getByTestId(testId).textContent ?? '{}');
const crumb = () => screen.getByTestId('breadcrumb-bar');

function render(path: string, kinds: ServerKind[] = []) {
  useClusterCachedDataKindsMock.mockReturnValue({ kinds, active: true, cacheID: 'cache-1', phase: 'live' });
  return renderWithRouter(testRoot.addChildren([appRoute.addChildren([dashboardRoute])]), path);
}

// The catalog's next state, drawn as its watch would draw it.
function emit(value: { kinds: ServerKind[]; active: boolean; cacheID?: string; phase: string }) {
  useClusterCachedDataKindsMock.mockReturnValue(value);
  act(() => catalog.emit());
}

// Tests ---------------------------------------------------------------

describe('dashboard route', () => {
  it('shows the events timeline for the events view', async () => {
    await render('/dashboard?resource=events');
    expect(screen.getByTestId('events-table')).toBeInTheDocument();
    expect(screen.queryByTestId('objects-table')).not.toBeInTheDocument();
  });

  it('asks about a row’s object in a new chat', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    fireEvent.click(screen.getByRole('button', { name: 'ask' }));
    expect(askAbout).toHaveBeenCalledWith({
      apiVersion: 'apps/v1',
      resource: 'deployments',
      kind: 'Deployment',
      uid: 'u1',
      namespace: 'shop',
      name: 'web',
    });
    expect(openObject).not.toHaveBeenCalled();
  });

  it('hands the table the actions that cannot run yet', async () => {
    ready.logs = false;
    ready.ask = false;
    await render('/dashboard?resource=deployments', [KIND]);
    expect(propsOf('objects-table').disabledActions).toEqual(['logs', 'ask']);
  });

  it('opens a row’s object’s logs in a log window', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    fireEvent.click(screen.getByRole('button', { name: 'logs' }));
    expect(openObject).toHaveBeenCalledWith({
      apiVersion: 'apps/v1',
      resource: 'deployments',
      kind: 'Deployment',
      uid: 'u1',
      namespace: 'shop',
      name: 'web',
    });
  });

  it('shows the generic table for a discovered kind, told what it is listing', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    expect(screen.getByTestId('objects-table')).toHaveTextContent('"apiVersion":"apps/v1"');
    expect(screen.getByTestId('objects-table')).toHaveTextContent('"resource":"deployments"');
    // `scope` is the table's namespaced flag.
    expect(screen.getByTestId('objects-table')).toHaveTextContent('"namespaced":true');
    expect(screen.getByTestId('object-incidents')).toBeInTheDocument();
  });

  it('waits for the catalog before calling a deep-linked kind unknown', async () => {
    useClusterCachedDataKindsMock.mockReturnValue({ kinds: [], active: true, cacheID: 'cache-1', phase: 'connecting' });
    await renderWithRouter(testRoot.addChildren([appRoute.addChildren([dashboardRoute])]), '/dashboard?resource=pods');
    expect(screen.getByText(/loading resources/i)).toBeInTheDocument();
  });

  it('shows the Overview page at once, with no catalog to wait for', async () => {
    useClusterCachedDataKindsMock.mockReturnValue({ kinds: [], active: true, cacheID: 'cache-1', phase: 'connecting' });
    await renderWithRouter(
      testRoot.addChildren([appRoute.addChildren([dashboardRoute])]),
      '/dashboard?resource=overview',
    );
    expect(screen.getByRole('region', { name: 'Needs attention' })).toBeInTheDocument();
    expect(screen.queryByText(/loading resources/i)).not.toBeInTheDocument();
  });

  it('reads a group id as a kind this cluster does not serve', async () => {
    await render('/dashboard?resource=workloads');
    expect(screen.queryByTestId('objects-table')).not.toBeInTheDocument();
    expect(screen.getByText(/this cluster does not serve workloads/i)).toBeInTheDocument();
  });

  it('names a discovered kind by the kind the catalog gives it', async () => {
    const hpa = {
      ...KIND,
      apiVersion: 'autoscaling/v2',
      kind: 'HorizontalPodAutoscaler',
      resource: 'horizontalpodautoscalers',
    };
    await render('/dashboard?resource=autoscaling/horizontalpodautoscalers', [hpa]);
    expect(crumb()).toHaveTextContent(/^HorizontalPodAutoscaler$/);
  });

  it('says a kind the synced catalog lacks is not served by this cluster', async () => {
    await render('/dashboard?resource=ingresses', [KIND]);
    expect(screen.getByText(/this cluster does not serve ingresses/i)).toBeInTheDocument();
  });

  // Contexts are listed but none resolves: every page gives way to the one note.
  it.each(['events', 'deployments', 'overview'])('says no cluster is selected in place of %s', async (resource) => {
    activeCache.standing = 'none-selected';
    await render(`/dashboard?resource=${resource}`, [KIND]);
    expect(screen.getByText(/no cluster selected/i)).toBeInTheDocument();
    expect(screen.queryByTestId('events-table')).not.toBeInTheDocument();
    expect(screen.queryByTestId('objects-table')).not.toBeInTheDocument();
  });

  // The clusters read was refused, so no cluster or cache resolves: the pages would read
  // as having no synced cache.
  it.each(['events', 'deployments', 'overview'])(
    'says the clusters could not be loaded in place of %s',
    async (resource) => {
      activeCache.standing = 'failed';
      await render(`/dashboard?resource=${resource}`, [KIND]);
      expect(screen.getByTestId('dashboard-note')).toHaveTextContent(/^The clusters could not be loaded\.$/);
      expect(screen.queryByText(/no synced cache/i)).not.toBeInTheDocument();
      expect(screen.queryByTestId('events-table')).not.toBeInTheDocument();
      expect(screen.queryByTestId('objects-table')).not.toBeInTheDocument();
    },
  );

  // A window that waits on its record says why, in place of every page.
  it.each([
    { standing: 'disabled', note: 'prod is disabled.' },
    { standing: 'not-from-kubeconfig', note: 'prod has no kubeconfig context.' },
    { standing: 'context-gone', note: 'prod’s context is no longer in your kubeconfig.' },
    { standing: 'checking', note: 'Kubetail is still checking prod.' },
    { standing: 'gone', note: 'This cluster no longer exists.' },
  ])('draws the $standing note in place of the page', async ({ standing, note }) => {
    activeCache.standing = standing;
    activeCache.cluster = clusterRecord({ context: 'prod' });
    await render('/dashboard?resource=deployments', [KIND]);
    const drawn = screen.getByTestId('dashboard-note');
    expect(drawn).toHaveTextContent(`${note} Pick one from the cluster menu at the top of the window.`);
    expect(screen.queryByTestId('objects-table')).not.toBeInTheDocument();
  });

  it('says a kind is not synced while the cluster has no active cache', async () => {
    useClusterCachedDataKindsMock.mockReturnValue({
      kinds: [],
      active: false,
      cacheID: undefined,
      phase: 'connecting',
    });
    await renderWithRouter(testRoot.addChildren([appRoute.addChildren([dashboardRoute])]), '/dashboard?resource=pods');
    expect(screen.getByText(/no synced cache for this cluster yet/i)).toBeInTheDocument();
    expect(screen.queryByText(/loading resources/i)).not.toBeInTheDocument();
  });

  it('says the Overview is not synced while the cluster has no active cache', async () => {
    useClusterCachedDataKindsMock.mockReturnValue({
      kinds: [],
      active: false,
      cacheID: undefined,
      phase: 'connecting',
    });
    activeCache.active = false;
    await renderWithRouter(
      testRoot.addChildren([appRoute.addChildren([dashboardRoute])]),
      '/dashboard?resource=overview',
    );
    expect(screen.getByText(/no synced cache for this cluster yet — the overview/i)).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Needs attention' })).not.toBeInTheDocument();
  });

  it('keeps the table it shows as the catalog’s counts churn', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    emit({ kinds: [{ ...KIND, count: 4 }], active: true, cacheID: 'cache-1', phase: 'live' });
    expect(screen.getByTestId('objects-table')).toHaveTextContent('"resource":"deployments"');
  });

  it('keeps the table mounted while a reconnect replays the catalog', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    const table = screen.getByTestId('objects-table');

    // The catalog holds its last list through the replay.
    emit({ kinds: [KIND], active: true, cacheID: 'cache-1', phase: 'reconnecting' });
    expect(screen.getByTestId('objects-table')).toBe(table);
    expect(screen.queryByText(/loading resources/i)).not.toBeInTheDocument();

    emit({ kinds: [KIND], active: true, cacheID: 'cache-1', phase: 'live' });
    expect(screen.getByTestId('objects-table')).toBe(table);
  });

  // A refused replay holds nothing, so the page has no kind to draw.
  it('unmounts the kind page when Local-Server refuses the catalog’s replay', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    emit({ kinds: [KIND], active: true, cacheID: 'cache-1', phase: 'reconnecting' });
    emit({ kinds: [], active: true, cacheID: 'cache-1', phase: 'failed' });
    expect(screen.queryByTestId('objects-table')).not.toBeInTheDocument();
    expect(screen.getByText('The resources could not be loaded.')).toBeInTheDocument();
    expect(screen.queryByText(/loading resources/i)).not.toBeInTheDocument();

    // Its retry lists from nothing, and the page waits for it.
    emit({ kinds: [], active: true, cacheID: 'cache-1', phase: 'connecting' });
    expect(screen.queryByTestId('objects-table')).not.toBeInTheDocument();
    expect(screen.getByText(/loading resources/i)).toBeInTheDocument();
  });

  // The Local Server refuses a send naming a kind its cache lacks, so a kind only held
  // through a namespace switch's first listing is named, for the chips, but not served.
  it('names the live kind to the chat as served, and the held one as not', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    expect(shownPage.current[0]).toMatchObject({
      page: 'KIND',
      apiVersion: 'apps/v1',
      resource: 'deployments',
      served: true,
    });

    emit({ kinds: [], active: true, cacheID: 'cache-1', phase: 'connecting' });
    expect(screen.getByTestId('objects-table')).toBeInTheDocument();
    expect(shownPage.current[0]).toMatchObject({ page: 'KIND', resource: 'deployments', served: false });

    emit({ kinds: [KIND], active: true, cacheID: 'cache-1', phase: 'live' });
    expect(shownPage.current[0]).toMatchObject({ page: 'KIND', resource: 'deployments', served: true });
  });

  // A reconnecting catalog still holds its rows, which the cache may have dropped.
  it('names the kind as not served while the catalog reconnects', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    emit({ kinds: [KIND], active: true, cacheID: 'cache-1', phase: 'reconnecting' });
    expect(shownPage.current[0]).toMatchObject({ page: 'KIND', resource: 'deployments', served: false });
  });

  // Through a namespace switch's first listing too, so the namespace the chat is told holds still.
  it('names the namespace to the chat for a held namespaced kind', async () => {
    await render('/dashboard?resource=deployments&namespace=checkout', [KIND]);
    emit({ kinds: [], active: true, cacheID: 'cache-1', phase: 'connecting' });
    expect(shownPage.current).toEqual([expect.objectContaining({ served: false }), 'checkout']);
  });

  // A held catalog lacks the kinds added since, so it cannot say one is not served.
  it('waits for a live catalog before saying a kind it lacks is not served', async () => {
    await render('/dashboard?resource=ingresses', [KIND]);
    emit({ kinds: [KIND], active: true, cacheID: 'cache-1', phase: 'reconnecting' });
    expect(screen.getByText(/loading resources/i)).toBeInTheDocument();
    expect(screen.queryByText(/does not serve/i)).not.toBeInTheDocument();

    emit({ kinds: [KIND], active: true, cacheID: 'cache-1', phase: 'live' });
    expect(screen.getByText(/this cluster does not serve ingresses/i)).toBeInTheDocument();
  });

  it('lets the held kind go when the replayed catalog no longer serves it', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    emit({ kinds: [], active: true, cacheID: 'cache-1', phase: 'connecting' });
    emit({ kinds: [], active: true, cacheID: 'cache-1', phase: 'live' });
    expect(screen.queryByTestId('objects-table')).not.toBeInTheDocument();
    expect(screen.getByText(/this cluster does not serve deployments/i)).toBeInTheDocument();
  });

  // A namespace switch re-subscribes the catalog, which replays from empty.
  it('keeps a discovered kind’s breadcrumb through a namespace switch', async () => {
    const widget: ServerKind = {
      apiVersion: 'example.com/v1',
      kind: 'Widget',
      resource: 'widgets',
      scope: 'Namespaced',
      isCRD: true,
      count: 2,
      failingCount: 0,
      printerColumns: [],
    };
    await render('/dashboard?resource=example.com/widgets', [widget]);
    expect(crumb()).toHaveTextContent('Widget');
    expect(crumb()).toHaveAttribute('data-kind', 'Widget');

    emit({ kinds: [], active: true, cacheID: 'cache-1', phase: 'connecting' });
    expect(crumb()).toHaveTextContent('Widget');
    expect(crumb()).toHaveAttribute('data-kind', 'Widget');
    expect(propsOf('objects-table')).toMatchObject({ label: 'Widget' });
  });

  it('holds no kind across a swap to another cache', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    emit({ kinds: [], active: true, cacheID: 'cache-2', phase: 'connecting' });
    expect(screen.queryByTestId('objects-table')).not.toBeInTheDocument();
    expect(screen.getByText(/loading resources/i)).toBeInTheDocument();
  });

  it('names the view it is showing in the breadcrumb bar', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    expect(crumb()).toHaveTextContent('Deployments');
    expect(crumb()).toHaveAttribute('data-resource', 'deployments');
    expect(screen.queryByRole('heading', { level: 1 })).not.toBeInTheDocument();
  });

  it('holds the breadcrumb bar above the page, out of the page’s padding', async () => {
    await render('/dashboard?resource=deployments', [KIND]);
    const section = crumb().parentElement!;
    expect(section.firstElementChild).toBe(crumb());
    expect(section).not.toHaveClass('p-6');
    const body = crumb().nextElementSibling!;
    expect(body).toHaveClass('px-4', 'py-3', 'min-h-0', 'flex-1');
    expect(body.contains(screen.getByTestId('objects-table'))).toBe(true);
  });

  it('lands on the default view when the link carries no resource', async () => {
    const explicit = await render(`/dashboard?resource=${DEFAULT_DASHBOARD_RESOURCE}`);
    const expected = crumb().textContent ?? '';
    explicit.unmount();

    // A bare `/dashboard` resolves to the default without the link rewriting itself.
    await render('/dashboard');
    expect(crumb()).toHaveTextContent(expected);
  });

  it('reads an empty resource param as absent, not as a view named nothing', async () => {
    const explicit = await render(`/dashboard?resource=${DEFAULT_DASHBOARD_RESOURCE}`);
    const expected = crumb().textContent ?? '';
    explicit.unmount();

    await render('/dashboard?resource=');
    expect(crumb()).toHaveTextContent(expected);
  });

  it('names a kind’s page by its label alone, and no count', async () => {
    useClusterCachedDataObjectsMock.mockReturnValue({
      objects: [pod('a', 'x'), pod('b', 'y')],
      active: true,
      phase: 'live',
    });
    await render('/dashboard?resource=deployments', [KIND]);
    expect(crumb()).toHaveTextContent(/^Deployments$/);
  });

  it('shows a namespaced kind’s objects in the namespace alone', async () => {
    useClusterCachedDataObjectsMock.mockReturnValue({
      objects: [pod('a', 'checkout'), pod('b', 'default'), pod('c', 'checkout')],
      active: true,
      phase: 'live',
    });
    await render('/dashboard?resource=deployments&namespace=checkout', [KIND]);
    const table = propsOf('objects-table');
    expect(table.objects.map((o: { uid: string }) => o.uid)).toEqual(['a', 'c']);
    expect(table.namespace).toBe('checkout');
  });

  it('shows every object of a cluster-scoped kind under a namespace, and says so', async () => {
    const pv = { ...KIND, apiVersion: 'v1', kind: 'PersistentVolume', resource: 'persistentvolumes', scope: 'Cluster' };
    useClusterCachedDataObjectsMock.mockReturnValue({
      objects: [pod('a', ''), pod('b', '')],
      active: true,
      phase: 'live',
    });
    await render('/dashboard?resource=persistentvolumes&namespace=checkout', [pv]);
    expect(propsOf('objects-table').objects).toHaveLength(2);
    expect(propsOf('objects-table').namespace).toBeUndefined();
    expect(screen.getByText(/Cluster-scoped, so the/)).toHaveTextContent(
      "Cluster-scoped, so the checkout filter isn't applied.",
    );
  });

  // The page ignores the scope for a cluster-scoped kind, so the chat is told none.
  it('names no namespace to the chat for a cluster-scoped kind', async () => {
    const pv = { ...KIND, apiVersion: 'v1', kind: 'PersistentVolume', resource: 'persistentvolumes', scope: 'Cluster' };
    await render('/dashboard?resource=persistentvolumes&namespace=checkout', [pv]);
    expect(shownPage.current).toEqual([expect.objectContaining({ resource: 'persistentvolumes' }), undefined]);
  });

  it('names the namespace to the chat for a namespaced kind', async () => {
    await render('/dashboard?resource=deployments&namespace=checkout', [KIND]);
    expect(shownPage.current[1]).toBe('checkout');
  });

  it('shows Events scoped to the namespace', async () => {
    useClusterCachedDataEventsMock.mockReturnValue({
      events: [event('a', 'checkout'), event('b', 'default')],
      active: true,
      phase: 'live',
    });
    await render('/dashboard?resource=events&namespace=checkout');
    expect(crumb()).toHaveTextContent('Events');
    const table = propsOf('events-table');
    expect(table.events.map((e: { uid: string }) => e.uid)).toEqual(['a']);
    expect(table.namespace).toBe('checkout');
  });

  it('shows Events with every event without a namespace', async () => {
    useClusterCachedDataEventsMock.mockReturnValue({
      events: [event('a', 'x'), event('b', 'y')],
      active: true,
      phase: 'live',
    });
    await render('/dashboard?resource=events');
    expect(propsOf('events-table').events).toHaveLength(2);
  });

  // The tabs and the table's footer carry the counts.
  it.each([
    ['live', true],
    ['connecting', true],
    ['live', false],
  ])('draws no note over Events (%s, active %s)', async (phase, active) => {
    useClusterCachedDataEventsMock.mockReturnValue({ events: [], active, phase });
    await render('/dashboard?resource=events&namespace=checkout');
    expect(screen.queryByText(/event/i, { selector: 'p' })).not.toBeInTheDocument();
  });

  it('opens and closes an event without changing the URL or the history', async () => {
    useClusterCachedDataEventsMock.mockReturnValue({ events: [event('a', 'x')], active: true, phase: 'live' });
    const { router } = await render('/dashboard?resource=events');
    const href = router.state.location.href;
    const entries = router.history.length;
    expect(propsOf('events-table').openUid).toBeUndefined();

    fireEvent.click(screen.getByRole('button', { name: 'open a' }));
    expect(propsOf('events-table').openUid).toBe('a');
    fireEvent.click(screen.getByRole('button', { name: 'close' }));
    expect(propsOf('events-table').openUid).toBeUndefined();

    expect(router.state.location.href).toBe(href);
    expect(router.history.length).toBe(entries);
  });

  it('closes the open event when the namespace scope changes', async () => {
    useClusterCachedDataEventsMock.mockReturnValue({ events: [event('a', 'x')], active: true, phase: 'live' });
    const { router } = await render('/dashboard?resource=events');
    fireEvent.click(screen.getByRole('button', { name: 'open a' }));
    await act(() => router.navigate({ to: '/dashboard', search: { resource: 'events', namespace: 'x' } }));
    expect(propsOf('events-table').openUid).toBeUndefined();
  });

  it('keeps the closed event closed on going back to its namespace', async () => {
    useClusterCachedDataEventsMock.mockReturnValue({ events: [event('a', 'x')], active: true, phase: 'live' });
    const { router } = await render('/dashboard?resource=events&namespace=x');
    fireEvent.click(screen.getByRole('button', { name: 'open a' }));
    await act(() => router.navigate({ to: '/dashboard', search: { resource: 'events', namespace: 'y' } }));
    await act(() => router.navigate({ to: '/dashboard', search: { resource: 'events', namespace: 'x' } }));
    expect(propsOf('events-table').openUid).toBeUndefined();
  });

  it('passes the first snapshot’s wait through', async () => {
    useClusterCachedDataEventsMock.mockReturnValue({ events: [], active: true, phase: 'connecting' });
    await render('/dashboard?resource=events');
    expect(propsOf('events-table').phase).toBe('connecting');
  });

  it('closes the open event when the cluster’s cache changes', async () => {
    useClusterCachedDataEventsMock.mockReturnValue({ events: [event('a', 'x')], active: true, phase: 'live' });
    await render('/dashboard?resource=events');
    fireEvent.click(screen.getByRole('button', { name: 'open a' }));
    emit({ kinds: [], active: true, cacheID: 'cache-1', phase: 'live' });
    expect(propsOf('events-table').openUid).toBe('a');
    emit({ kinds: [], active: true, cacheID: 'cache-2', phase: 'live' });
    expect(propsOf('events-table').openUid).toBeUndefined();
  });

  it('closes the open event when the page unmounts', async () => {
    useClusterCachedDataEventsMock.mockReturnValue({ events: [event('a', 'x')], active: true, phase: 'live' });
    const { router } = await render('/dashboard?resource=events');
    fireEvent.click(screen.getByRole('button', { name: 'open a' }));
    await act(() => router.navigate({ to: '/dashboard', search: { resource: 'pods' } }));
    await act(() => router.navigate({ to: '/dashboard', search: { resource: 'events' } }));
    expect(propsOf('events-table').openUid).toBeUndefined();
  });

  describe('the YAML dialog', () => {
    const dialog = () => screen.queryByTestId('yaml-dialog');

    it('opens on a View YAML, and closes', async () => {
      await render('/dashboard?resource=deployments', [KIND]);
      expect(dialog()).not.toBeInTheDocument();
      fireEvent.click(screen.getByRole('button', { name: 'yaml' }));
      expect(dialog()).toHaveAttribute('data-object', 'shop/web');
      fireEvent.click(screen.getByRole('button', { name: 'close yaml' }));
      expect(dialog()).not.toBeInTheDocument();
    });

    it('closes when the namespace scope changes', async () => {
      const { router } = await render('/dashboard?resource=deployments', [KIND]);
      fireEvent.click(screen.getByRole('button', { name: 'yaml' }));
      await act(() => router.navigate({ to: '/dashboard', search: { resource: 'deployments', namespace: 'shop' } }));
      expect(dialog()).not.toBeInTheDocument();
    });

    it('closes on a new kind', async () => {
      const pods = { ...KIND, apiVersion: 'v1', kind: 'Pod', resource: 'pods' };
      const { router } = await render('/dashboard?resource=deployments', [KIND, pods]);
      fireEvent.click(screen.getByRole('button', { name: 'yaml' }));
      await act(() => router.navigate({ to: '/dashboard', search: { resource: 'pods' } }));
      expect(dialog()).not.toBeInTheDocument();
    });

    it('closes when the cluster’s cache changes', async () => {
      await render('/dashboard?resource=deployments', [KIND]);
      fireEvent.click(screen.getByRole('button', { name: 'yaml' }));
      emit({ kinds: [KIND], active: true, cacheID: 'cache-2', phase: 'live' });
      expect(dialog()).not.toBeInTheDocument();
    });
  });

  describe('the open object', () => {
    const openUid = () => propsOf('objects-table').openUid;
    const rows = (...objects: unknown[]) =>
      useClusterCachedDataObjectsMock.mockReturnValue({ objects, active: true, phase: 'live' });

    it('opens and closes without changing the URL or the history, and names it in the breadcrumb', async () => {
      rows(pod('a', 'shop'));
      const { router } = await render('/dashboard?resource=deployments', [KIND]);
      const href = router.state.location.href;
      const entries = router.history.length;
      expect(openUid()).toBeUndefined();
      expect(crumb()).not.toHaveAttribute('data-object');

      fireEvent.click(screen.getByRole('button', { name: 'open object a' }));
      expect(openUid()).toBe('a');
      expect(crumb()).toHaveAttribute('data-object', 'shop/a');
      fireEvent.click(screen.getByRole('button', { name: 'close object' }));
      expect(openUid()).toBeUndefined();
      expect(crumb()).not.toHaveAttribute('data-object');

      expect(router.state.location.href).toBe(href);
      expect(router.history.length).toBe(entries);
    });

    it('opens nothing for a uid the rows lack', async () => {
      rows(pod('b', 'shop'));
      await render('/dashboard?resource=deployments', [KIND]);
      fireEvent.click(screen.getByRole('button', { name: 'open object a' }));
      expect(openUid()).toBeUndefined();
    });

    it('closes when the namespace scope changes', async () => {
      rows(pod('a', 'shop'));
      const { router } = await render('/dashboard?resource=deployments', [KIND]);
      fireEvent.click(screen.getByRole('button', { name: 'open object a' }));
      await act(() => router.navigate({ to: '/dashboard', search: { resource: 'deployments', namespace: 'shop' } }));
      expect(openUid()).toBeUndefined();
    });

    it('closes on a new kind, and stays closed on coming back', async () => {
      const pods = { ...KIND, apiVersion: 'v1', kind: 'Pod', resource: 'pods' };
      rows(pod('a', 'shop'));
      const { router } = await render('/dashboard?resource=deployments', [KIND, pods]);
      fireEvent.click(screen.getByRole('button', { name: 'open object a' }));
      await act(() => router.navigate({ to: '/dashboard', search: { resource: 'pods' } }));
      expect(openUid()).toBeUndefined();
      await act(() => router.navigate({ to: '/dashboard', search: { resource: 'deployments' } }));
      expect(openUid()).toBeUndefined();
    });

    it('closes when the cluster’s cache changes', async () => {
      rows(pod('a', 'shop'));
      await render('/dashboard?resource=deployments', [KIND]);
      fireEvent.click(screen.getByRole('button', { name: 'open object a' }));
      emit({ kinds: [KIND], active: true, cacheID: 'cache-1', phase: 'live' });
      expect(openUid()).toBe('a');
      emit({ kinds: [KIND], active: true, cacheID: 'cache-2', phase: 'live' });
      expect(openUid()).toBeUndefined();
    });

    it('names a cluster-scoped object without a namespace', async () => {
      const nodes = { ...KIND, apiVersion: 'v1', kind: 'Node', resource: 'nodes', scope: 'Cluster' as const };
      rows(pod('a', ''));
      await render('/dashboard?resource=nodes', [nodes]);
      fireEvent.click(screen.getByRole('button', { name: 'open object a' }));
      expect(crumb()).toHaveAttribute('data-object', '/a');
    });
  });
});
