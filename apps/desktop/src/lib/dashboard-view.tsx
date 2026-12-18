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

// What the dashboard shows, held above the routes so the dashboard chat's composer can
// send it: the page, its namespace scope, its table's status tab and text filter, and
// the object open in its detail. The pages write it, each part while it is mounted; a
// send reads it at the press. Every string in it but the enums is cluster text, or the
// user's own.
import { createContext, useContext, useEffect, useMemo, useState } from 'react';
import type { ReactNode } from 'react';

import type {
  DashboardContextInput,
  DashboardObjectInput,
  DashboardStatusTab,
  DashboardViewInput,
} from '@/gql/graphql';

/**
 * The page the dashboard shows, by its breadcrumb's label. A `KIND` page names its kind,
 * and whether the live catalog serves it: one held through a replay is not, and the
 * Local Server refuses a send naming a kind its cache lacks.
 */
export type ShownPage =
  | { page: 'OVERVIEW' | 'EVENTS'; label: string }
  | { page: 'KIND'; label: string; apiVersion: string; resource: string; served: boolean };

/** The object open in a page's detail. `kind` is its kind's name, `Pod` or `Event`. */
export type ShownObject = { apiVersion: string; resource: string; kind: string; uid: string; name: string };

/** The status tab and text filter of the table a page shows. */
type ShownControls = { status: DashboardStatusTab | null; filter: string };

export type DashboardView = {
  page: ShownPage | undefined;
  /** The namespace scope, undefined for every namespace. */
  namespace: string | undefined;
  controls: ShownControls;
  object: ShownObject | undefined;
};

const NO_CONTROLS: ShownControls = { status: null, filter: '' };

const NOTHING: DashboardView = { page: undefined, namespace: undefined, controls: NO_CONTROLS, object: undefined };

type Setters = {
  setPage: (page: { page: ShownPage; namespace: string | undefined } | undefined) => void;
  setControls: (controls: ShownControls) => void;
  setObject: (object: ShownObject | undefined) => void;
};

// Outside the provider nothing is shown and nothing is written, as off the dashboard.
const ViewContext = createContext<DashboardView>(NOTHING);
const SettersContext = createContext<Setters>({ setPage: () => {}, setControls: () => {}, setObject: () => {} });

export function DashboardViewProvider({ children }: { children: ReactNode }) {
  const [page, setPage] = useState<{ page: ShownPage; namespace: string | undefined }>();
  const [controls, setControls] = useState(NO_CONTROLS);
  const [object, setObject] = useState<ShownObject>();
  const view = useMemo(
    () => ({ page: page?.page, namespace: page?.namespace, controls, object }),
    [page, controls, object],
  );
  // The setters never change, so a page that writes is not drawn again by what it wrote.
  const setters = useMemo(() => ({ setPage, setControls, setObject }), []);
  return (
    <SettersContext.Provider value={setters}>
      <ViewContext.Provider value={view}>{children}</ViewContext.Provider>
    </SettersContext.Provider>
  );
}

/** What the dashboard shows now. */
export const useDashboardView = () => useContext(ViewContext);

/**
 * Shows `page` under the namespace scope while the caller is mounted, or nothing
 * where no page can be named. The caller memoizes `page`, so it is written once per
 * change.
 */
export function useShowDashboardPage(page: ShownPage | undefined, namespace: string | undefined) {
  const { setPage } = useContext(SettersContext);
  useEffect(() => {
    setPage(page && { page, namespace });
    return () => setPage(undefined);
  }, [setPage, page, namespace]);
}

/**
 * Shows a table's status tab, null where it has none, and text filter while the table is
 * mounted. A table that draws no controls, as when it says it has no rows, shows none.
 */
export function useShowDashboardControls(status: DashboardStatusTab | null, filter: string) {
  const { setControls } = useContext(SettersContext);
  useEffect(() => {
    setControls({ status, filter });
    return () => setControls(NO_CONTROLS);
  }, [setControls, status, filter]);
}

/** Shows the open object while the caller is mounted. The caller memoizes `object`. */
export function useShowDashboardObject(object: ShownObject | undefined) {
  const { setObject } = useContext(SettersContext);
  useEffect(() => {
    setObject(object);
    return () => setObject(undefined);
  }, [setObject, object]);
}

// The Local Server's bounds, which refuse the whole send: a namespace that is a DNS-1123
// label, a filter of at most 256 bytes, a uid of hex digits and `-` of at most 64, and
// an apiVersion and a resource of at most 253 of the characters each spells.
const DNS_LABEL = /^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$/;
const UID = /^[0-9a-fA-F-]{1,64}$/;
const MAX_FILTER_BYTES = 256;
const API_VERSION = /^[-a-z0-9./]{1,253}$/;
const RESOURCE = /^[-a-z0-9.]{1,253}$/;

const isKindRef = (apiVersion: string, resource: string) => API_VERSION.test(apiVersion) && RESOURCE.test(resource);

const encoder = new TextEncoder();

// The longest start of `text` that is at most `max` bytes, cut between characters.
function cutBytes(text: string, max: number): string {
  if (encoder.encode(text).length <= max) return text;
  let bytes = 0;
  let cut = '';
  for (const char of text) {
    bytes += encoder.encode(char).length;
    if (bytes > max) break;
    cut += char;
  }
  return cut;
}

/**
 * The view part of a send, or null where none can ride: off the dashboard, on a page
 * whose kind the catalog does not serve or the Local Server would not take, or under a
 * namespace scope no namespace can be, which the Local Server would refuse with the
 * question. The filter is cut to its bound.
 */
export function viewInputOf({ page, namespace, controls }: DashboardView): DashboardViewInput | null {
  if (!page || (namespace !== undefined && !DNS_LABEL.test(namespace))) return null;
  const kind = page.page === 'KIND';
  if (kind && !(page.served && isKindRef(page.apiVersion, page.resource))) return null;
  return {
    page: page.page,
    apiVersion: kind ? page.apiVersion : null,
    resource: kind ? page.resource : null,
    namespace: namespace ?? null,
    status: kind ? controls.status : null,
    filter: cutBytes(controls.filter, MAX_FILTER_BYTES),
  };
}

/**
 * The object part of a send: its identity alone, which the Local Server reads the rest by.
 * Null where it cannot ride, as on a `KIND` page whose kind, the object's, is not served.
 */
export function objectInputOf({ page, object }: DashboardView): DashboardObjectInput | null {
  if (!object || !UID.test(object.uid) || !isKindRef(object.apiVersion, object.resource)) return null;
  if (page?.page === 'KIND' && !page.served) return null;
  return { apiVersion: object.apiVersion, resource: object.resource, uid: object.uid };
}

/** The view's chip: the page under its namespace scope. */
export type ViewChip = { label: string };

/** The open object's chip. */
export type ObjectChip = { kind: string; name: string };

/** What a dashboard send carries, with the chips that named it, which a held send draws. */
export type DashboardSend = { input: DashboardContextInput; view: ViewChip | null; object: ObjectChip | null };

/** Every chip × removed in a chat, each by the key of what it named. */
export type RemovedChips = { views: readonly string[]; objects: readonly string[] };

export const NONE_REMOVED: RemovedChips = { views: [], objects: [] };

const withKey = (keys: readonly string[], key: string | null) =>
  key === null || keys.includes(key) ? keys : [...keys, key];

// What the view's chip names, whether or not it can ride: the page, its scope, and its
// table's tab and whole filter, as the user sees them, so neither a replay nor the cut
// the send makes to the filter brings a removed chip back or keeps a changed one out.
function viewKeyOf({ page, namespace, controls }: DashboardView): string | null {
  if (!page) return null;
  const kind = page.page === 'KIND' ? [page.apiVersion, page.resource] : [];
  return JSON.stringify([page.page, ...kind, namespace ?? null, controls.status, controls.filter]);
}

const objectKeyOf = ({ object }: DashboardView) =>
  object ? `${object.apiVersion}/${object.resource}/${object.uid}` : null;

/**
 * The dashboard's context chips and what they send. `removed` is the chat's, held with
 * its draft, and `setRemoved` writes it. A removed chip is hidden whenever the dashboard
 * shows what it named, however many chips the chat has removed since, and drawn while
 * it shows anything else: the view's on another page, scope, tab or filter, the
 * object's on another uid. `context` is what rides a
 * send, null with neither part.
 */
export function useDashboardContext(removed: RemovedChips, setRemoved: (removed: RemovedChips) => void) {
  const shown = useDashboardView();
  const view = viewInputOf(shown);
  const object = objectInputOf(shown);
  const viewKey = viewKeyOf(shown);
  const objectKey = objectKeyOf(shown);
  const viewRides = view !== null && viewKey !== null && !removed.views.includes(viewKey);
  const objectRides = object !== null && objectKey !== null && !removed.objects.includes(objectKey);

  const { page, namespace, object: open } = shown;
  const viewChip: ViewChip | null =
    viewRides && page ? { label: `${page.label} · ${namespace ?? 'All namespaces'}` } : null;
  const objectChip: ObjectChip | null = objectRides && open ? { kind: open.kind, name: open.name } : null;
  const context: DashboardSend | null =
    viewRides || objectRides
      ? {
          input: { view: viewRides ? view : null, object: objectRides ? object : null },
          view: viewChip,
          object: objectChip,
        }
      : null;
  return {
    view: viewChip,
    object: objectChip,
    removeView: () => setRemoved({ ...removed, views: withKey(removed.views, viewKey) }),
    removeObject: () => setRemoved({ ...removed, objects: withKey(removed.objects, objectKey) }),
    context,
  };
}
