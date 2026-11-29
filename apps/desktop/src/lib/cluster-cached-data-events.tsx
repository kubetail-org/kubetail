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

// The active cluster's cached Kubernetes Events (the synced `events.k8s.io`/core Event
// rows, not kubetail's own control-plane `Event` timeline) as a live list.
// `clusterCachedDataEventCollectionWatch` is a per-cache collection watch (a re-firing
// event bumps count/lastSeen → `Modified`). Reduced via `useCacheCollectionWatch`, keyed
// by `uid` with cacheID provenance so two caches' events never mix.
import { useMemo } from 'react';

import { graphql } from '@/gql';
import type { ClusterCachedDataEventCollectionWatchSubscription } from '@/gql/graphql';
import { useActiveCluster } from '@/lib/active-cluster';
import { useCacheCollectionWatch, joinProvenance } from '@/lib/graphql/use-cache-collection-watch';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import { NODES_GVR, PODS_GVR, gvrKey } from '@/lib/gvr';
import type { GVR } from '@/lib/gvr';

const ClusterCachedDataEventCollectionWatchDocument = graphql(`
  subscription ClusterCachedDataEventCollectionWatch($id: ClusterID!, $cacheID: ObjectID!) {
    clusterCachedDataEventCollectionWatch(id: $id, cacheID: $cacheID) {
      type
      cacheID
      event {
        uid
        name
        type
        reason
        message
        count
        firstSeen
        lastSeen
        involvedUID
        involvedKind
        involvedNamespace
        involvedName
        reportingController
        reportingInstance
      }
    }
  }
`);

// One cached event (the `event` payload of a change), as the table renders it.
export type ClusterCachedDataEvent = NonNullable<
  ClusterCachedDataEventCollectionWatchSubscription['clusterCachedDataEventCollectionWatch']['event']
>;

// The identity an event names its object by. `uid` is empty where it is unknown.
export type InvolvedObject = {
  uid: string;
  kind: string;
  namespace: string;
  name: string;
  // A core Node: the kubelet names it with the node's name as the uid.
  isCoreNode?: boolean;
  // A mirror Pod's static Pod: the kubelet names that uid in its events, not the mirror Pod's.
  staticPodUID?: string;
};

// The kubelet's reference to its own Node carries the node's name as the uid.
function isKubeletNodeReference(e: ClusterCachedDataEvent): boolean {
  return e.involvedKind === 'Node' && e.involvedNamespace === '' && e.involvedUID === e.involvedName;
}

// Whether an event is about the object. Kind, namespace and name always match, since an
// object never changes them. A uid then narrows the match, so an earlier object of the same
// name keeps its events and a kind of another API group with the same name takes none.
// `involvedObject.uid` is optional, so an event naming none matches on the name alone.
export function isEventAbout(e: ClusterCachedDataEvent, object: InvolvedObject): boolean {
  if (e.involvedKind !== object.kind || e.involvedNamespace !== object.namespace || e.involvedName !== object.name) {
    return false;
  }
  if (isKubeletNodeReference(e)) return !!object.isCoreNode;
  if (!e.involvedUID) return true;
  return e.involvedUID === object.uid || e.involvedUID === object.staticPodUID;
}

// The object an event is about, as the event alone names it.
export function involvedObjectOf(e: ClusterCachedDataEvent): InvolvedObject {
  const { involvedUID: uid, involvedKind: kind, involvedNamespace: namespace, involvedName: name } = e;
  if (isKubeletNodeReference(e)) return { uid: '', kind, namespace, name, isCoreNode: true };
  return { uid, kind, namespace, name };
}

// A cached object, as its events name it.
export function involvedObjectFor(object: GVR & Omit<InvolvedObject, 'isCoreNode'>): InvolvedObject {
  const { uid, kind, namespace, name, staticPodUID } = object;
  return { uid, kind, namespace, name, staticPodUID, isCoreNode: gvrKey(object) === gvrKey(NODES_GVR) };
}

// The uid of the static Pod a mirror Pod stands for, from its `kubernetes.io/config.mirror`
// annotation. Read off a core Pod alone: any object can carry the annotation.
export function staticPodUIDOf(gvr: GVR, rawJSON: unknown): string | undefined {
  if (gvrKey(gvr) !== gvrKey(PODS_GVR)) return undefined;
  const annotations = (rawJSON as { metadata?: { annotations?: Record<string, unknown> } } | null)?.metadata
    ?.annotations;
  const uid = annotations?.['kubernetes.io/config.mirror'];
  return typeof uid === 'string' && uid ? uid : undefined;
}

// An event's repetitions: `×3`, or `1` for one seen once.
export function countText(count: number): string {
  return count > 1 ? `×${count}` : '1';
}

// When an event was last seen, in milliseconds: NaN when absent or unparsable.
export function lastSeenMs(e: ClusterCachedDataEvent): number {
  return e.lastSeen ? Date.parse(e.lastSeen) : Number.NaN;
}

// Newest first, an event never seen last.
export function lastSeenSortValue(e: ClusterCachedDataEvent): number | undefined {
  const ms = lastSeenMs(e);
  return Number.isNaN(ms) ? undefined : -ms;
}

// The active context's cached events, newest first (by lastSeen), live. Paused
// (empty) without an active cache. Provenance is just the cacheID — the variables
// carry no kind. `unshared` is for a watch that can mount into a running one, which would
// never see its snapshot.
export function useClusterCachedDataEvents({ unshared = false }: { unshared?: boolean } = {}): {
  events: ClusterCachedDataEvent[];
  active: boolean;
  phase: SubscriptionPhase;
} {
  const { clusterID, cacheID, active } = useActiveCluster();

  const { items, phase } = useCacheCollectionWatch<
    ClusterCachedDataEventCollectionWatchSubscription,
    ClusterCachedDataEvent
  >(
    {
      query: ClusterCachedDataEventCollectionWatchDocument,
      variables: { id: clusterID ?? '', cacheID: cacheID ?? '' },
      pause: !active,
    },
    {
      select: (d) => {
        const f = d.clusterCachedDataEventCollectionWatch;
        return { type: f.type, item: f.event, provenance: joinProvenance(f.cacheID) };
      },
      keyOf: (e) => e.uid,
      currentProvenance: joinProvenance(cacheID ?? ''),
      unshared,
    },
  );

  // Newest first by lastSeen; decorate–sort–undecorate so Date.parse runs once per row.
  // A lexicographic string sort is unsafe (RFC3339 mixes fractional and whole-second
  // forms). Null lastSeen sorts oldest.
  const events = useMemo(
    () =>
      items
        .map((e) => ({ e, ms: e.lastSeen ? Date.parse(e.lastSeen) : 0 }))
        .toSorted((a, b) => b.ms - a.ms)
        .map((x) => x.e),
    [items],
  );

  return { events, active, phase };
}
