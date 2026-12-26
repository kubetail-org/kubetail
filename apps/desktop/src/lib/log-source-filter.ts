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

// The log viewer's source filter: what a view's scope resolves to (`logsStreamCollectionWatch`),
// and the filters the user checks over it. A filter's values are cluster text, compared as
// they are and never parsed but for the `namespace/pod/container` Local-Server builds.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import { graphql } from '@/gql';
import type { LogsStreamCollectionWatchSubscription, LogsViewFilterField, LogsViewFilterInput } from '@/gql/graphql';
import { collectionWatchReducer } from '@/lib/graphql/collection-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import type { LogLine } from '@/lib/log-viewer';
import { scopeInput } from '@/lib/logs-view';
import type { LogsViewAction } from '@/lib/logs-view';

/** A filter as the viewer holds it: a field and the values it keeps, any of them. */
export type ViewFilter = LogsViewFilterInput;

/** One container the scope reads, and where its pod runs. */
export type ScopeStream = Pick<LogLine['stream'], 'namespace' | 'podName' | 'containerName'> & {
  /** The index of the first of the scope's sources that leads to it. */
  source: number;
  place: LogLine['place'];
};

const LogsStreamCollectionWatchDocument = graphql(`
  subscription LogsStreamCollectionWatch($id: ClusterID!, $scope: LogsScopeInput!) {
    logsStreamCollectionWatch(id: $id, scope: $scope) {
      type
      id
      stream {
        namespace
        podName
        containerName
        source
        place {
          nodeName
          region
          zone
          os
          arch
        }
      }
    }
  }
`);

// Field by field, since the wire's objects carry `__typename`s.
const reduceStreams = collectionWatchReducer(
  ({ logsStreamCollectionWatch: { type, id, stream } }: LogsStreamCollectionWatchSubscription) => ({
    type,
    id,
    item: stream && {
      namespace: stream.namespace,
      podName: stream.podName,
      containerName: stream.containerName,
      source: stream.source,
      place: {
        nodeName: stream.place.nodeName,
        region: stream.place.region,
        zone: stream.place.zone,
        os: stream.place.os,
        arch: stream.place.arch,
      },
    },
  }),
);

/**
 * The containers the action's sources read, unfiltered, as they come and go; null until the
 * first whole list. The scope goes without its filters and grep, which Local-Server drops, so
 * neither opens another watch.
 */
export function useLogsStreamCollectionWatch(clusterId: string, action: LogsViewAction): ScopeStream[] | null {
  const scope = { ...scopeInput(action), filters: [], grep: '' };
  const { data } = useFoldedSubscription(
    { query: LogsStreamCollectionWatchDocument, variables: { id: clusterId, scope } },
    reduceStreams,
    { unshared: true },
  );
  const items = data?.snapshotComplete ? data.items : null;
  return useMemo(() => (items ? [...items.values()] : null), [items]);
}

/** A container's id, as a stream filter's value and the watch's key name it. */
export const streamId = ({ namespace, podName, containerName }: Omit<ScopeStream, 'source' | 'place'>) =>
  `${namespace}/${podName}/${containerName}`;

/** A stream that left the list, read back from its id; Kubernetes names hold no `/`. */
export function streamOfId(id: string, source: number): ScopeStream {
  const [namespace = '', podName = '', containerName = ''] = id.split('/');
  return { namespace, podName, containerName, source, place: EMPTY_PLACE };
}

const EMPTY_PLACE: LogLine['place'] = { nodeName: '', region: '', zone: '', os: '', arch: '' };

/** The node facets, in the order the panel draws them, each with its label and its place field. */
export const FACETS = [
  { field: 'Node', label: 'Node', key: 'nodeName' },
  { field: 'Zone', label: 'Zone', key: 'zone' },
  { field: 'Region', label: 'Region', key: 'region' },
  { field: 'Os', label: 'OS', key: 'os' },
  { field: 'Arch', label: 'Arch', key: 'arch' },
] as const satisfies readonly { field: LogsViewFilterField; label: string; key: keyof LogLine['place'] }[];

export type FacetField = (typeof FACETS)[number]['field'];

// The order the user's filters are kept in, so two equal choices are equal lists.
const ORDER: LogsViewFilterField[] = ['Stream', ...FACETS.map(({ field }) => field)];

/**
 * `value` as the user's filters, as a log window's URL holds them, or undefined when it is
 * not a list of them. Local-Server checks each filter again when it reads.
 */
export function parseViewFilters(value: unknown): ViewFilter[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const isFilter = (f: unknown): f is ViewFilter =>
    typeof f === 'object' &&
    f !== null &&
    ORDER.includes((f as ViewFilter).field) &&
    Array.isArray((f as ViewFilter).values) &&
    (f as ViewFilter).values.every((v) => typeof v === 'string');
  if (!value.every(isFilter)) return undefined;
  return value.map(({ field, values }) => ({ field, values }));
}

function valueOf(stream: ScopeStream, field: LogsViewFilterField): string {
  if (field === 'Stream') return streamId(stream);
  // Every other field is a facet's.
  return stream.place[FACETS.find((f) => f.field === field)!.key];
}

/** Whether `filters` keep the stream: every filter, by any of its values. */
export function keeps(stream: ScopeStream, filters: readonly ViewFilter[]): boolean {
  return filters.every(({ field, values }) => values.includes(valueOf(stream, field)));
}

/** The values the user's filter on `field` keeps. */
export function chosen(filters: readonly ViewFilter[], field: LogsViewFilterField): string[] {
  return filters.find((f) => f.field === field)?.values ?? [];
}

/** `filters` with `values` of `field` checked or unchecked. A filter left with none goes. */
export function toggled(
  filters: readonly ViewFilter[],
  field: LogsViewFilterField,
  values: readonly string[],
  on: boolean,
): ViewFilter[] {
  const was = chosen(filters, field);
  const next = on ? [...was, ...values.filter((v) => !was.includes(v))] : was.filter((v) => !values.includes(v));
  const rest = filters.filter((f) => f.field !== field);
  const all = next.length > 0 ? [...rest, { field, values: next }] : rest;
  return all.toSorted((a, b) => ORDER.indexOf(a.field) - ORDER.indexOf(b.field));
}

const byName = (a: string, b: string) => (a < b ? -1 : Number(a > b));

/** A facet's values over `streams`, each with how many containers have it; an empty value is left out. */
export function facetValues(streams: readonly ScopeStream[], field: FacetField): { value: string; count: number }[] {
  const counts = new Map<string, number>();
  streams.forEach((stream) => {
    const value = valueOf(stream, field);
    if (value !== '') counts.set(value, (counts.get(value) ?? 0) + 1);
  });
  return [...counts].map(([value, count]) => ({ value, count })).toSorted((a, b) => byName(a.value, b.value));
}

export type PodGroup = { namespace: string; podName: string; streams: ScopeStream[] };
export type SourceGroup = { source: number; pods: PodGroup[] };

/** `streams` by source, in the scope's order, then by pod, each sorted by name. */
export function groupsOf(streams: readonly ScopeStream[]): SourceGroup[] {
  const sources = new Map<number, Map<string, PodGroup>>();
  streams.forEach((stream) => {
    const pods = sources.get(stream.source) ?? new Map<string, PodGroup>();
    sources.set(stream.source, pods);
    const key = `${stream.namespace}/${stream.podName}`;
    const pod = pods.get(key) ?? { namespace: stream.namespace, podName: stream.podName, streams: [] };
    pods.set(key, pod);
    pod.streams.push(stream);
  });
  return [...sources]
    .toSorted(([a], [b]) => a - b)
    .map(([source, pods]) => ({
      source,
      pods: [...pods.values()]
        .toSorted((a, b) => byName(a.namespace, b.namespace) || byName(a.podName, b.podName))
        .map((pod) => ({ ...pod, streams: pod.streams.toSorted((a, b) => byName(a.containerName, b.containerName)) })),
    }));
}

/** How many of `streams` the user's filters keep, out of all; null while they keep everything. */
export function summaryOf(
  streams: readonly ScopeStream[] | null,
  filters: readonly ViewFilter[],
): { shown: number; total: number } | null {
  if (streams === null || filters.length === 0) return null;
  return { shown: streams.filter((s) => keeps(s, filters)).length, total: streams.length };
}

/**
 * `streams`, and each checked container that left them, drawn as it was last listed, so it can
 * be unchecked.
 */
export function useListedStreams(streams: ScopeStream[] | null, filters: readonly ViewFilter[]): ScopeStream[] {
  const learn = (known: Map<string, ScopeStream>, from: ScopeStream[] | null) =>
    new Map([...known, ...(from ?? []).map((s): [string, ScopeStream] => [streamId(s), s])]);
  const [memory, setMemory] = useState(() => ({ of: streams, known: learn(new Map(), streams) }));
  let { known } = memory;
  if (memory.of !== streams) {
    known = learn(known, streams);
    setMemory({ of: streams, known });
  }
  const live = streams ?? [];
  const ids = new Set(live.map(streamId));
  const gone = chosen(filters, 'Stream')
    .filter((id) => !ids.has(id))
    .map((id) => known.get(id) ?? streamOfId(id, 0));
  return gone.length === 0 ? live : [...live, ...gone];
}

/** From this width the filter is a sidebar; below `NARROW_PX` it is a popover again. */
export const WIDE_PX = 900;
export const NARROW_PX = 860;

/**
 * Whether the element the returned ref takes is wide enough for the sidebar, with a band
 * between the two widths that keeps the last answer, so an edge dragged across the line does
 * not flicker. `onWiden` runs as it turns wide.
 */
export function useWideEnough(onWiden: () => void): [boolean, (el: HTMLElement | null) => (() => void) | undefined] {
  const [wide, setWide] = useState(false);
  const widen = useRef(onWiden);
  useEffect(() => {
    widen.current = onWiden;
  });
  const measure = useCallback((el: HTMLElement | null) => {
    if (!el) return undefined;
    let last = false;
    const read = () => {
      const { width } = el.getBoundingClientRect();
      const next = width >= WIDE_PX || (last && width >= NARROW_PX);
      if (next === last) return;
      last = next;
      setWide(next);
      if (next) widen.current();
    };
    read();
    const observer = new ResizeObserver(read);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  return [wide, measure];
}
