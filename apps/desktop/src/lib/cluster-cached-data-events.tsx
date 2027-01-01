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
import { apiGroupOf } from '@/lib/dashboard-resources';
import { useCacheCollectionWatch, joinProvenance } from '@/lib/graphql/use-cache-collection-watch';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import { NODES_GVR, PODS_GVR, gvrKey } from '@/lib/gvr';
import type { GVR } from '@/lib/gvr';
import { timestampMs } from '@/lib/timestamp-format';

const ClusterCachedDataEventCollectionWatchDocument = graphql(`
  subscription ClusterCachedDataEventCollectionWatch($id: ClusterID!, $cacheID: ObjectID!) {
    clusterCachedDataEventCollectionWatch(id: $id, cacheID: $cacheID) {
      type
      id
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
        involvedAPIGroup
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
  // Empty for the core group.
  apiGroup: string;
  kind: string;
  namespace: string;
  name: string;
  // A core Node: the kubelet names it with the node's name as the uid.
  isCoreNode?: boolean;
  creationTimestamp?: string | null;
  // A mirror Pod's static Pod: the kubelet names that uid in its events, not the mirror Pod's.
  staticPodUID?: string;
};

// The kubelet's reference to its own Node carries the node's name as the uid, and the core
// group or none. The same shape under another group is that group's Node.
function isKubeletNodeReference(e: ClusterCachedDataEvent): boolean {
  return (
    !e.involvedAPIGroup &&
    e.involvedKind === 'Node' &&
    e.involvedNamespace === '' &&
    e.involvedName !== '' &&
    e.involvedUID === e.involvedName
  );
}

// Whether an event is about the object. Group, kind, namespace and name always match, since an
// object never changes them, and a kind's name is unique only within its group. A uid then
// narrows the match, so an earlier object of the same name keeps its events.
// `involvedObject.uid` and `apiVersion` are optional: an event naming no uid matches on the
// name and its group, and one naming no group matches only through its uid.
export function isEventAbout(e: ClusterCachedDataEvent, object: InvolvedObject): boolean {
  if (e.involvedKind !== object.kind || e.involvedNamespace !== object.namespace || e.involvedName !== object.name) {
    return false;
  }
  if (e.involvedAPIGroup !== null && e.involvedAPIGroup !== object.apiGroup) return false;
  // The kubelet's reference may name no group, so the object's own decides.
  if (isKubeletNodeReference(e)) {
    // The name survives a Node replacement. Exclude only events known to predate it.
    return !!object.isCoreNode && !(lastSeenMs(e) < timestampMs(object.creationTimestamp));
  }
  if (!e.involvedUID) return e.involvedAPIGroup !== null;
  return e.involvedUID === object.uid || e.involvedUID === object.staticPodUID;
}

// The object an event names, as the event alone states it. `uid` is empty and `apiGroup` null
// where it states none.
type NamedObject = { uid: string; apiGroup: string | null; kind: string; namespace: string; name: string };

// The kubelet's reference to its Node names the core Node by name, its uid unknown.
function namedObjectOf(e: ClusterCachedDataEvent): NamedObject {
  const { involvedKind: kind, involvedNamespace: namespace, involvedName: name } = e;
  if (isKubeletNodeReference(e)) return { uid: '', apiGroup: '', kind, namespace, name };
  return { uid: e.involvedUID, apiGroup: e.involvedAPIGroup, kind, namespace, name };
}

// Whether two events are about the same object, reading both alike so the answer is the same
// whichever is asked about. Two uids decide; where either is missing, the events match on a name
// and a group both state, whatever generation of the object each was about.
export function isSameObject(a: ClusterCachedDataEvent, b: ClusterCachedDataEvent): boolean {
  const x = namedObjectOf(a);
  const y = namedObjectOf(b);
  if (x.kind !== y.kind || x.namespace !== y.namespace || x.name !== y.name) return false;
  if (x.apiGroup !== null && y.apiGroup !== null && x.apiGroup !== y.apiGroup) return false;
  if (x.uid && y.uid) return x.uid === y.uid;
  return x.name !== '' && x.apiGroup !== null && x.apiGroup === y.apiGroup;
}

// A cached object, as its events name it.
export function involvedObjectFor(object: GVR & Omit<InvolvedObject, 'apiGroup' | 'isCoreNode'>): InvolvedObject {
  const { uid, kind, namespace, name, creationTimestamp, staticPodUID } = object;
  const apiGroup = apiGroupOf(object.apiVersion);
  return {
    uid,
    apiGroup,
    kind,
    namespace,
    name,
    creationTimestamp,
    staticPodUID,
    isCoreNode: gvrKey(object) === gvrKey(NODES_GVR),
  };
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
  return timestampMs(e.lastSeen);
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
        return { type: f.type, id: f.id, item: f.event, provenance: joinProvenance(f.cacheID) };
      },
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
