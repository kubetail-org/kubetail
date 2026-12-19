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

import { Spinner } from '@kubetail/ui/elements/spinner';
import { createRoute } from '@tanstack/react-router';
import { useCallback, useMemo, useState } from 'react';
import type { ReactNode } from 'react';

import { useAskAboutObject } from '@/components/dashboard/ask-about-object';
import { DashboardBreadcrumbBar } from '@/components/dashboard/breadcrumb-bar';
import { EventsTable } from '@/components/dashboard/events-table';
import { ObjectYamlDialog } from '@/components/dashboard/object-yaml-dialog';
import { ObjectsTable } from '@/components/dashboard/objects-table';
import { OverviewPage } from '@/components/dashboard/overview';
import { PageHeader } from '@/components/dashboard/page-header';
import { VisibleText } from '@/components/primitives/visible-text';
import { useActiveCluster } from '@/lib/active-cluster';
import type { ClusterStanding } from '@/lib/active-cluster';
import { useClusterCachedDataEvents } from '@/lib/cluster-cached-data-events';
import { useClusterCachedDataKinds } from '@/lib/cluster-cached-data-kinds';
import { useClusterCachedDataObjects } from '@/lib/cluster-cached-data-objects';
import type { ClusterCachedDataObject } from '@/lib/cluster-cached-data-objects';
import { displayName } from '@/lib/clusters';
import {
  DEFAULT_DASHBOARD_RESOURCE,
  dashboardResourceLabel,
  resolveDashboardResource,
  serverKindForResource,
} from '@/lib/dashboard-resources';
import type { ServerKind } from '@/lib/dashboard-resources';
import { useShowDashboardObject, useShowDashboardPage } from '@/lib/dashboard-view';
import type { ShownObject, ShownPage } from '@/lib/dashboard-view';
import { snapshotState } from '@/lib/graphql/use-folded-subscription';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import { gvrKey } from '@/lib/gvr';
import { useLogWindows } from '@/lib/log-windows';
import { useNamespaceScope } from '@/lib/namespace-scope';
import { disabledActions } from '@/lib/object-actions';
import type { ObjectAction, ObjectRef } from '@/lib/object-actions';
import { useObjectIncidents } from '@/lib/object-incidents';
import { Route as appRoute } from '@/routes/_app';

// The focused kind lives in the `resource` search param, declared on `_app` so it
// survives the switch to chat and back (deep-linkable, each change a history entry —
// see docs/adr/2026-08-09-url-params-as-window-state.md).
export const Route = createRoute({
  getParentRoute: () => appRoute,
  path: '/dashboard',
  component: Dashboard,
});

// The kind a resource last resolved to, under the cache it came from.
type HeldKind = { cacheID: string | undefined; resource: string; kind: ServerKind };

// The object open in a kind page's detail, under the page and namespace scope it was opened
// in. Its namespace and name are for the breadcrumb, which lies outside the page.
type OpenObject = { scope: string; uid: string; namespace: string; name: string };

// Each resource is a page under the breadcrumb bar, a note over a panel: `overview` →
// `OverviewPage`; `events` → `EventsPage`; a resolved discovered kind → `KindPage`; anything
// else → `MissingKindPage`. Label and kind resolve against the same live catalog the
// sidebar uses. A window that waits on its cluster in a way the user can resolve, or whose
// clusters could not be loaded, draws one note in place of every page.
function Dashboard() {
  const { resource } = Route.useSearch();
  const { cluster, standing } = useActiveCluster();
  const note = standingNote(standing, cluster && displayName(cluster));
  const waits = note !== undefined;
  const { kinds, active, cacheID, phase } = useClusterCachedDataKinds();
  const resolved = resolveDashboardResource(resource);
  // The catalog re-emits on count churn — memoize so a Modified frame doesn't rescan it
  // every render.
  const serverKind = useMemo(() => serverKindForResource(kinds, resolved), [kinds, resolved]);

  // A namespace switch re-subscribes the catalog, which lists from nothing. Holding the last
  // resolved kind through that first listing keeps `ObjectsTable` mounted, with its scroll and
  // sort. The catalog itself holds through a reconnect, and a failed one names no kind.
  const [held, setHeld] = useState<HeldKind>();
  if (serverKind && (held?.kind !== serverKind || held.cacheID !== cacheID || held.resource !== resolved)) {
    setHeld({ cacheID, resource: resolved, kind: serverKind });
  } else if (held && snapshotState(phase) === 'failed') {
    setHeld(undefined);
  }
  const holding =
    held && active && snapshotState(phase) === 'loading' && held.cacheID === cacheID && held.resource === resolved;
  const kind = serverKind ?? (holding ? held.kind : undefined);
  // From the kind the page shows, so the label and the breadcrumb hold with it.
  // Without one, `kinds` was just searched for the id, so neither searches it again.
  const label = dashboardResourceLabel(kind ? [kind] : [], resolved);

  // The open object is a selection inside the page, so it stays out of the URL and Back leaves
  // the page rather than stepping through the objects viewed. A new kind, cache or namespace
  // scope closes it.
  const { namespace } = useNamespaceScope();
  const pageKey = kind ? `${cacheID}/${gvrKey(kind)}` : undefined;
  const openScope = `${pageKey ?? ''}|${namespace ?? ''}`;
  const [open, setOpen] = useState<OpenObject>();
  if (open && open.scope !== openScope) setOpen(undefined);
  const onOpen = useCallback(
    (o: ClusterCachedDataObject | undefined) =>
      setOpen(o && { scope: openScope, uid: o.uid, namespace: o.namespace, name: o.name }),
    [openScope],
  );

  // The page the dashboard chat's send names. It is named through a reconnect, so a chip
  // the user removed stays removed, but rides only while the catalog is live and serves
  // its kind: the Local Server refuses a send naming a kind its cache lacks, and a
  // reconnecting catalog holds rows the cache may have dropped.
  const served = serverKind !== undefined && phase === 'live';
  const shownAPIVersion = kind?.apiVersion;
  const shownResource = kind?.resource;
  const shownPage = useMemo((): ShownPage | undefined => {
    if (waits) return undefined;
    if (resolved === DEFAULT_DASHBOARD_RESOURCE) return { page: 'OVERVIEW', label };
    if (resolved === 'events') return { page: 'EVENTS', label };
    return shownAPIVersion !== undefined && shownResource !== undefined
      ? { page: 'KIND', label, apiVersion: shownAPIVersion, resource: shownResource, served }
      : undefined;
  }, [waits, resolved, label, shownAPIVersion, shownResource, served]);
  // A cluster-scoped kind's page ignores the namespace scope, so the send names none.
  const clusterScoped = shownPage?.page === 'KIND' && kind?.scope !== 'Namespaced';
  useShowDashboardPage(shownPage, clusterScoped ? undefined : namespace);

  let page;
  if (waits) {
    page = <Note testID="dashboard-note">{note}</Note>;
  } else if (resolved === DEFAULT_DASHBOARD_RESOURCE) {
    page = <OverviewPage />;
  } else if (resolved === 'events') {
    // Keyed by cache, so a cluster switch closes the open event.
    page = <EventsPage key={cacheID} />;
  } else if (kind) {
    // Keyed by cache and kind, so a new one starts unsorted, at the top, with its own search.
    page = <KindPage key={pageKey} kind={kind} label={label} open={open} onOpen={onOpen} />;
  } else {
    page = <MissingKindPage label={label} active={active} phase={phase} />;
  }
  return (
    <section className="flex min-h-0 min-w-0 flex-1 flex-col">
      <DashboardBreadcrumbBar resource={resolved} label={label} kind={kind} object={waits ? undefined : open} />
      <div className="flex min-h-0 min-w-0 flex-1 flex-col px-4 py-3">{page}</div>
    </section>
  );
}

// The rows the namespace scope shows: all of them without one.
function inScope<T>(rows: T[], namespace: string | undefined, namespaceOf: (row: T) => string): T[] {
  return namespace === undefined ? rows : rows.filter((r) => namespaceOf(r) === namespace);
}

type KindPageProps = {
  kind: ServerKind;
  label: string;
  open: OpenObject | undefined;
  onOpen: (object: ClusterCachedDataObject | undefined) => void;
};

// A kind's page, over its objects watch. The watch is cluster-wide; the scope filters it
// here, a namespaced kind's alone.
function KindPage({ kind, label, open, onOpen }: KindPageProps) {
  const { namespace } = useNamespaceScope();
  // The open object rides a dashboard chat's send by the name it was opened under, so one
  // that has gone is still named.
  const shownObject = useMemo(
    (): ShownObject | undefined =>
      open && { apiVersion: kind.apiVersion, resource: kind.resource, kind: kind.kind, uid: open.uid, name: open.name },
    [kind.apiVersion, kind.resource, kind.kind, open],
  );
  useShowDashboardObject(shownObject);
  const { objects, phase, active } = useClusterCachedDataObjects({
    apiVersion: kind.apiVersion,
    resource: kind.resource,
  });
  const namespaced = kind.scope === 'Namespaced';
  const scope = namespaced ? namespace : undefined;
  const shown = useMemo(() => inScope(objects, scope, (o) => o.namespace), [objects, scope]);

  // The object whose YAML shows, for the header's and the rows' View YAML alike. The page is
  // keyed on its kind and cache, so either changing closes it; a new namespace scope closes it
  // here, as it closes the open object.
  const [yamlOf, setYamlOf] = useState<{ object: ObjectRef; namespace: string | undefined }>();
  if (yamlOf && yamlOf.namespace !== namespace) setYamlOf(undefined);

  // A log window opens only once the host's pair is known, so Logs waits for it.
  const { ready: logsReady, openObject } = useLogWindows();
  const { ask, canAsk } = useAskAboutObject();
  const disabled = useMemo(() => disabledActions({ logs: logsReady, ask: canAsk }), [logsReady, canAsk]);
  const onAction = useCallback(
    (action: ObjectAction, { uid, namespace: ns, name }: ClusterCachedDataObject) => {
      const object = {
        apiVersion: kind.apiVersion,
        resource: kind.resource,
        kind: kind.kind,
        uid,
        namespace: ns,
        name,
      };
      if (action === 'yaml') setYamlOf({ object, namespace });
      else if (action === 'logs') openObject(object);
      else ask(object);
    },
    [openObject, ask, kind, namespace],
  );
  // The press names the object by uid; the breadcrumb, outside the page, needs its name too.
  const onOpenUid = useCallback((uid: string | undefined) => onOpen(shown.find((o) => o.uid === uid)), [onOpen, shown]);
  const incidentsOf = useObjectIncidents();

  return (
    <>
      <PageHeader>
        {!namespaced && namespace !== undefined && (
          <>
            Cluster-scoped, so the <VisibleText text={namespace} /> filter isn&apos;t applied.
          </>
        )}
      </PageHeader>
      <ObjectsTable
        apiVersion={kind.apiVersion}
        resource={kind.resource}
        kind={kind.kind}
        label={label}
        namespaced={namespaced}
        printerColumns={kind.printerColumns}
        objects={shown}
        active={active}
        phase={phase}
        namespace={scope}
        onAction={onAction}
        disabledActions={disabled}
        openUid={open?.uid}
        onOpen={onOpenUid}
        incidentsOf={incidentsOf}
      />
      <ObjectYamlDialog object={yamlOf?.object} onClose={() => setYamlOf(undefined)} />
    </>
  );
}

// The Events page, over the events watch as `KindPage` is over its objects. An event is
// in the namespace of the object it is about.
function EventsPage() {
  const { namespace } = useNamespaceScope();
  const { events, phase, active } = useClusterCachedDataEvents();
  const shown = useMemo(() => inScope(events, namespace, (e) => e.involvedNamespace), [events, namespace]);

  // The open event is a selection inside the page, as a kind page's open object is, so it stays
  // out of the URL and Back leaves the page rather than stepping through the events viewed. A
  // new namespace scope closes it.
  const [openUid, setOpenUid] = useState<string>();
  const [openScope, setOpenScope] = useState(namespace);
  if (openScope !== namespace) {
    setOpenScope(namespace);
    setOpenUid(undefined);
  }
  // The open event rides a dashboard chat's send. It is held from the row it was opened
  // from, so one that has gone is still named.
  const [openEvent, setOpenEvent] = useState<ShownObject>();
  const openRow = openUid === undefined ? undefined : shown.find((e) => e.uid === openUid);
  if (openRow && openEvent?.uid !== openRow.uid) {
    setOpenEvent({ apiVersion: 'v1', resource: 'events', kind: 'Event', uid: openRow.uid, name: openRow.name });
  }
  useShowDashboardObject(openEvent?.uid === openUid ? openEvent : undefined);

  return (
    <EventsTable
      events={shown}
      active={active}
      phase={phase}
      namespace={namespace}
      openUid={openUid}
      onOpen={setOpenUid}
    />
  );
}

type MissingKindPageProps = { label: string; active: boolean; phase: SubscriptionPhase };

// A resource the catalog does not name: "not synced" with no active cache, a spinner until
// the catalog is live, and after it not served by this cluster. A catalog held through a
// replay lacks the kinds added since.
function MissingKindPage({ label, active, phase }: MissingKindPageProps) {
  const name = label.toLowerCase();
  if (!active) return <Note>No synced cache for this cluster yet — {name} appear once syncing has started.</Note>;
  if (snapshotState(phase) === 'failed') return <Note>The resources could not be loaded.</Note>;
  if (phase !== 'live') {
    return (
      <div className="flex items-center gap-2 text-sm text-muted-foreground">
        <Spinner size="sm" />
        Loading resources…
      </div>
    );
  }
  return <Note>This cluster does not serve {name}, or your credentials cannot list them.</Note>;
}

function Note({ children, testID }: { children: ReactNode; testID?: string }) {
  return (
    <p data-testid={testID} className="text-sm text-muted-foreground">
      {children}
    </p>
  );
}

// What the dashboard says in place of its pages while the window waits on its cluster in a
// way a pick resolves, or once the clusters read failed; undefined where the pages draw, which
// say for themselves that they are connecting or have no cache. `name` is the held record's,
// and cluster data.
function standingNote(standing: ClusterStanding, name: string | undefined): ReactNode {
  const named = <VisibleText text={name ?? ''} />;
  let waiting: ReactNode;
  switch (standing) {
    case 'ready':
    case 'connecting':
    case 'no-clusters':
      return undefined;
    case 'failed':
      return 'The clusters could not be loaded.';
    case 'disabled':
      waiting = <>{named} is disabled.</>;
      break;
    case 'not-from-kubeconfig':
      waiting = <>{named} has no kubeconfig context.</>;
      break;
    case 'context-gone':
      waiting = <>{named}’s context is no longer in your kubeconfig.</>;
      break;
    case 'checking':
      waiting = <>Kubetail is still checking {named}.</>;
      break;
    case 'gone':
      waiting = 'This cluster no longer exists.';
      break;
    case 'none-selected':
      waiting = 'No cluster selected.';
      break;
  }
  return <>{waiting} Pick one from the cluster menu at the top of the window.</>;
}
