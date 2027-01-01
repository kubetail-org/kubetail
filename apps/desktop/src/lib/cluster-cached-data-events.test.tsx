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

import { renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ClusterCachedDataEvent, InvolvedObject } from './cluster-cached-data-events';

// Same seams as dashboard-nav.test.tsx: mock useFoldedSubscription (an accumulator
// stand-in that captures the reducer), the clusters provider, and the active cluster.
const { useFoldedSubscriptionMock } = vi.hoisted(() => ({ useFoldedSubscriptionMock: vi.fn() }));
const { useClustersMock } = vi.hoisted(() => ({ useClustersMock: vi.fn() }));
const { statusState } = vi.hoisted(() => ({
  statusState: { snapshot: { connected: true, generation: 0 } },
}));

vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: useClustersMock,
}));
// The window is on the one record the clusters mock lists, once it lists one.
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => {
    const cluster = (useClustersMock() as { clusters?: { id: string; activeCache: { id: string } | null }[] })
      .clusters?.[0];
    const cacheID = cluster?.activeCache?.id;
    return { cluster, clusterID: cluster?.id, cacheID, active: !!(cluster && cacheID) };
  },
}));

const { phaseOf } = await import('@/lib/graphql/use-folded-subscription');
const {
  countText,
  involvedObjectFor,
  isEventAbout,
  isSameObject,
  lastSeenMs,
  lastSeenSortValue,
  staticPodUIDOf,
  useClusterCachedDataEvents,
} = await import('./cluster-cached-data-events');

// Event fixtures. `at` drives lastSeen (ISO), used to assert newest-first ordering.
function evt(
  uid: string,
  over: Partial<{ type: string; reason: string; count: number; at: string }> = {},
): ClusterCachedDataEvent {
  const at = over.at ?? '2026-07-20T10:00:00Z';
  return {
    uid,
    name: `my-pod.${uid}`,
    type: over.type ?? 'Warning',
    reason: over.reason ?? 'BackOff',
    message: 'Back-off restarting',
    count: over.count ?? 1,
    firstSeen: at,
    lastSeen: at,
    involvedUID: '',
    involvedAPIGroup: '',
    involvedKind: 'Pod',
    involvedNamespace: 'default',
    involvedName: 'my-pod',
    reportingController: '',
    reportingInstance: '',
  };
}

function clusterFixture(hasCache: boolean, cacheId = 'c1', serverUid = 'uid-1') {
  return {
    id: '1',
    spec: { source: { kubeconfig: { context: 'prod' } } },
    activeCache: hasCache ? { id: cacheId, spec: { serverUid }, status: { conditions: [] } } : null,
  };
}

const uids = (events: { uid: string }[]) => events.map((e) => e.uid);

// urql accumulator stand-in — folds a delta through the reducer captured on the last
// render, exactly as urql's live handler would. Each frame carries its own cache
// provenance (defaulting to the subscribed cache, overridable to model a straggler).
let acc: unknown;
let lastArgs: { variables?: { cacheID?: string }; pause?: boolean } | undefined;
let lastReducer: ((prev: unknown, frames: unknown[]) => unknown) | undefined;

function pushFrame(type: string, event: unknown, cacheID = lastArgs?.variables?.cacheID) {
  acc = lastReducer!(acc, [
    { clusterCachedDataEventCollectionWatch: { type, id: (event as { uid: string } | null)?.uid, cacheID, event } },
  ]);
}

// The Bookmark closing the snapshot: what flips the watch from connecting to live.
function pushBookmark(cacheID = lastArgs?.variables?.cacheID) {
  acc = lastReducer!(acc, [{ clusterCachedDataEventCollectionWatch: { type: 'Bookmark', cacheID, event: null } }]);
}

function pushReset() {
  acc = undefined;
  statusState.snapshot = { connected: true, generation: statusState.snapshot.generation + 1 };
}

beforeEach(() => {
  vi.clearAllMocks();
  acc = undefined;
  lastArgs = undefined;
  lastReducer = undefined;
  statusState.snapshot = { connected: true, generation: 0 };
  useFoldedSubscriptionMock.mockImplementation((args: typeof lastArgs, reducer: typeof lastReducer) => {
    lastArgs = args;
    lastReducer = reducer;
    const { connected } = statusState.snapshot;
    return { data: acc, connected, phase: phaseOf(reducer!, acc, { connected }) };
  });
});

describe('useClusterCachedDataEvents', () => {
  it('accumulates the snapshot burst and returns events newest-first by lastSeen', () => {
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true)] });
    const { result, rerender } = renderHook(() => useClusterCachedDataEvents());
    expect(result.current.events).toEqual([]);

    pushFrame('Added', evt('a', { at: '2026-07-20T10:00:00Z' }));
    pushFrame('Added', evt('b', { at: '2026-07-20T10:05:00Z' }));
    pushFrame('Added', evt('c', { at: '2026-07-20T10:02:00Z' }));
    pushBookmark();
    rerender();
    // Newest lastSeen first: b (10:05), c (10:02), a (10:00).
    expect(uids(result.current.events)).toEqual(['b', 'c', 'a']);
  });

  it('updates an event in place on a Modified frame (re-fire bumps count)', () => {
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true)] });
    const { result, rerender } = renderHook(() => useClusterCachedDataEvents());
    pushFrame('Added', evt('a', { count: 1 }));
    pushBookmark();
    rerender();
    expect(result.current.events[0].count).toBe(1);

    pushFrame('Modified', evt('a', { count: 9 }));
    rerender();
    expect(result.current.events).toHaveLength(1);
    expect(result.current.events[0].count).toBe(9);
  });

  it('adds an event on Added and removes it on Deleted', () => {
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true)] });
    const { result, rerender } = renderHook(() => useClusterCachedDataEvents());
    pushFrame('Added', evt('a', { at: '2026-07-20T10:00:00Z' }));
    pushFrame('Added', evt('b', { at: '2026-07-20T10:01:00Z' }));
    pushBookmark();
    rerender();
    expect(uids(result.current.events)).toEqual(['b', 'a']);

    pushFrame('Deleted', evt('a'));
    rerender();
    expect(uids(result.current.events)).toEqual(['b']);
  });

  it('drops the old cache’s events on a cache swap until the new cache streams', () => {
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true, 'c1', 'uid-1')] });
    const { result, rerender } = renderHook(() => useClusterCachedDataEvents());
    expect(lastArgs?.variables?.cacheID).toBe('c1');
    pushFrame('Added', evt('a'));
    pushBookmark();
    rerender();
    expect(result.current.events).toHaveLength(1);

    // Swap to c2: urql retains c1's data until the new cache's first frame, so the
    // cache-aware guard rejects it → empty in the meantime.
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true, 'c2', 'uid-2')] });
    rerender();
    expect(lastArgs?.variables?.cacheID).toBe('c2');
    expect(result.current.events).toEqual([]);

    pushFrame('Added', evt('z'));
    pushBookmark();
    rerender();
    expect(uids(result.current.events)).toEqual(['z']);
  });

  it('preserves the active cache’s events when a late old-cache straggler arrives', () => {
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true, 'c1', 'uid-1')] });
    const { result, rerender } = renderHook(() => useClusterCachedDataEvents());
    pushFrame('Added', evt('a'));
    pushBookmark();
    rerender();

    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true, 'c2', 'uid-2')] });
    rerender();
    pushFrame('Added', evt('x'), 'c2');
    pushBookmark('c2');
    rerender();
    expect(uids(result.current.events)).toEqual(['x']);

    // A straggler from the superseded c1 subscription must NOT wipe or join c2's set.
    pushFrame('Added', evt('stale'), 'c1');
    rerender();
    expect(uids(result.current.events)).toEqual(['x']);

    // A legitimate c2 delta still patches the intact set.
    pushFrame('Added', evt('y', { at: '2026-07-20T11:00:00Z' }), 'c2');
    rerender();
    expect(uids(result.current.events)).toEqual(['y', 'x']);
  });

  it('resets on a transport reconnect so an event deleted during the outage is gone after replay', () => {
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true)] });
    const { result, rerender } = renderHook(() => useClusterCachedDataEvents());
    pushFrame('Added', evt('a'));
    pushFrame('Added', evt('b'));
    pushBookmark();
    rerender();
    expect(uids(result.current.events).toSorted()).toEqual(['a', 'b']);

    // Reconnect: 'a' was deleted during the outage, so the replay carries only 'b'
    // (no Deleted frame ever arrives for 'a').
    pushReset();
    pushFrame('Added', evt('b'));
    pushBookmark();
    rerender();
    expect(uids(result.current.events)).toEqual(['b']);
  });

  it('pauses and reports active=false when there is no active cluster or cache', () => {
    useClustersMock.mockReturnValue({ clusters: [] });
    const { result } = renderHook(() => useClusterCachedDataEvents());
    expect(result.current.active).toBe(false);
    expect(result.current.events).toEqual([]);
    expect(lastArgs?.pause).toBe(true);
  });

  // The Bookmark carries no item. Keying it would put a phantom row in every table.
  it('folds the Bookmark away instead of keying it as a row', () => {
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true)] });
    const { result, rerender } = renderHook(() => useClusterCachedDataEvents());

    pushFrame('Added', evt('a'));
    pushBookmark();
    rerender();
    expect(uids(result.current.events)).toEqual(['a']);
  });

  // A change with no item is not the snapshot boundary: the Bookmark is told by its
  // type. Folding it as one would report a still-loading table as live and empty.
  it('does not treat a change with no item as the Bookmark', () => {
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true)] });
    const { result, rerender } = renderHook(() => useClusterCachedDataEvents());

    pushFrame('Added', null);
    rerender();
    expect(result.current.phase).toBe('connecting');
    expect(result.current.events).toEqual([]);

    pushBookmark();
    rerender();
    expect(result.current.phase).toBe('live');
  });

  // An empty snapshot is a real answer, not a missing one — the whole point of the
  // Bookmark. Reported as live with no rows, so a table renders its empty state.
  it('reports live with no items on an empty snapshot', () => {
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true)] });
    const { result, rerender } = renderHook(() => useClusterCachedDataEvents());
    expect(result.current.phase).toBe('connecting');

    pushBookmark();
    rerender();
    expect(result.current.phase).toBe('live');
    expect(result.current.events).toEqual([]);
  });

  it('reports connecting → live across the first frame, and reconnecting on a drop', () => {
    useClustersMock.mockReturnValue({ clusters: [clusterFixture(true)] });
    statusState.snapshot = { connected: false, generation: 0 };
    const { result, rerender } = renderHook(() => useClusterCachedDataEvents());
    expect(result.current.active).toBe(true);
    expect(result.current.phase).toBe('connecting');

    statusState.snapshot = { connected: true, generation: 0 };
    pushFrame('Added', evt('a'));
    rerender();
    // A frame is not the whole snapshot: still connecting until the Bookmark.
    expect(result.current.phase).toBe('connecting');

    pushBookmark();
    rerender();
    expect(result.current.phase).toBe('live');

    statusState.snapshot = { connected: false, generation: 0 };
    rerender();
    expect(result.current.phase).toBe('reconnecting');
    expect(result.current.events).toHaveLength(1); // last-known held across the drop
  });
});

describe('event readings', () => {
  const seen = (lastSeen: string | null) => ({ lastSeen }) as Parameters<typeof lastSeenMs>[0];

  it('counts a repeated event with a ×, and one seen once as 1', () => {
    expect([countText(3), countText(1), countText(0)]).toEqual(['×3', '1', '1']);
  });

  it('reads when it was last seen, NaN when absent or unparsable', () => {
    expect(lastSeenMs(seen('2026-07-20T10:00:00Z'))).toBe(Date.parse('2026-07-20T10:00:00Z'));
    expect(lastSeenMs(seen(null))).toBeNaN();
    expect(lastSeenMs(seen('soon'))).toBeNaN();
  });

  it('sorts newest first, an event never seen with no value', () => {
    expect(lastSeenSortValue(seen('2026-07-20T10:00:00Z'))).toBe(-Date.parse('2026-07-20T10:00:00Z'));
    expect(lastSeenSortValue(seen(null))).toBeUndefined();
  });
});

describe('isEventAbout', () => {
  const POD = { uid: 'p1', apiGroup: '', kind: 'Pod', namespace: 'default', name: 'my-pod' };
  const about = (over: Partial<ReturnType<typeof evt>>, object: InvolvedObject = POD) =>
    isEventAbout({ ...evt('e1'), ...over }, object);

  it('matches an event naming the object’s uid', () => {
    expect(about({ involvedUID: 'p1' })).toBe(true);
  });

  it('refuses an event naming the object’s uid under another group, kind, namespace or name', () => {
    expect(about({ involvedUID: 'p1', involvedAPIGroup: 'example.io' })).toBe(false);
    expect(about({ involvedUID: 'p1', involvedKind: 'Service' })).toBe(false);
    expect(about({ involvedUID: 'p1', involvedNamespace: 'other' })).toBe(false);
    expect(about({ involvedUID: 'p1', involvedName: 'renamed' })).toBe(false);
  });

  it('refuses an event naming another uid, even when kind, namespace and name match', () => {
    expect(about({ involvedUID: 'p0' })).toBe(false);
  });

  it('matches an event naming no uid on group, kind, namespace and name', () => {
    expect(about({})).toBe(true);
    expect(about({ involvedAPIGroup: 'example.io' })).toBe(false);
    expect(about({ involvedKind: 'Service' })).toBe(false);
    expect(about({ involvedNamespace: 'other' })).toBe(false);
    expect(about({ involvedName: 'other' })).toBe(false);
  });

  it('matches an event naming no uid to its own group’s Job alone', () => {
    const job = { uid: '', apiGroup: '', kind: 'Job', namespace: 'default', name: 'migrate' };
    const event = { involvedAPIGroup: 'example.io', involvedKind: 'Job', involvedName: 'migrate' };
    expect(about(event, { ...job, uid: 'j1', apiGroup: 'example.io' })).toBe(true);
    expect(about(event, { ...job, uid: 'j2', apiGroup: 'batch' })).toBe(false);
  });

  it('matches an event naming no group to an object of its uid in any group, and of no uid in none', () => {
    const job = { uid: 'j1', apiGroup: 'batch', kind: 'Job', namespace: 'default', name: 'migrate' };
    const event = { involvedAPIGroup: null, involvedKind: 'Job', involvedName: 'migrate' };
    expect(about({ ...event, involvedUID: 'j1' }, job)).toBe(true);
    expect(about({ ...event, involvedUID: 'j0' }, job)).toBe(false);
    expect(about(event, job)).toBe(false);
  });

  it('matches an event naming a uid to no object of unknown uid, which may be any generation', () => {
    expect(about({ involvedUID: 'p1' }, { ...POD, uid: '' })).toBe(false);
    expect(about({}, { ...POD, uid: '' })).toBe(true);
  });

  it('matches a mirror Pod’s event naming its static Pod under its own name, and none naming a stale one', () => {
    const mirror = { ...POD, staticPodUID: 'hash-2' };
    expect(about({ involvedUID: 'hash-2' }, mirror)).toBe(true);
    expect(about({ involvedUID: 'hash-1' }, mirror)).toBe(false);
    expect(about({ involvedUID: 'p1' }, mirror)).toBe(true);
  });

  it('keeps apart two nodes’ mirror Pods of one static Pod uid', () => {
    const onNode1 = { ...POD, name: 'etcd-node-1', staticPodUID: 'hash' };
    const onNode2 = { ...POD, uid: 'p2', name: 'etcd-node-2', staticPodUID: 'hash' };
    const event = { involvedUID: 'hash', involvedName: 'etcd-node-1' };
    expect(about(event, onNode1)).toBe(true);
    expect(about(event, onNode2)).toBe(false);
  });

  describe('the kubelet’s reference to its Node, its name as the uid', () => {
    const NODE = { uid: 'n1', apiGroup: '', kind: 'Node', namespace: '', name: 'worker-1', isCoreNode: true };
    const kubelet = { involvedUID: 'worker-1', involvedKind: 'Node', involvedNamespace: '', involvedName: 'worker-1' };

    it('matches the core Node of the name, though the reference names no group', () => {
      expect(about({ ...kubelet, involvedAPIGroup: null }, NODE)).toBe(true);
      expect(about(kubelet, NODE)).toBe(true);
      expect(about(kubelet, { ...NODE, name: 'worker-2' })).toBe(false);
    });

    it('keeps a kubelet event when its last observation is unknown', () => {
      const node = { ...NODE, creationTimestamp: '2026-11-22T11:14:00Z' };
      expect(about({ ...kubelet, lastSeen: null }, node)).toBe(true);
      expect(about({ ...kubelet, lastSeen: 'invalid' }, node)).toBe(true);
    });

    it('matches no custom resource of kind Node and the same name', () => {
      expect(about(kubelet, { ...NODE, isCoreNode: false })).toBe(false);
    });

    it('reads a reference of the same shape naming another group as that group’s Node', () => {
      const custom = { ...kubelet, involvedAPIGroup: 'example.io' };
      const customNode = { ...NODE, uid: 'worker-1', apiGroup: 'example.io', isCoreNode: false };
      expect(about(custom, customNode)).toBe(true);
      expect(about(custom, NODE)).toBe(false);
    });

    it('leaves an event naming another Node uid apart', () => {
      expect(about({ ...kubelet, involvedUID: 'n0' }, NODE)).toBe(false);
    });
  });
});

describe('isSameObject', () => {
  const same = (a: Partial<ClusterCachedDataEvent>, b: Partial<ClusterCachedDataEvent>) =>
    isSameObject({ ...evt('a'), ...a }, { ...evt('b'), ...b });
  const node = { involvedKind: 'Node', involvedNamespace: '', involvedName: 'worker-1' };

  it('matches two events naming one uid, and none naming two', () => {
    expect(same({ involvedUID: 'p1' }, { involvedUID: 'p1' })).toBe(true);
    expect(same({ involvedUID: 'p1' }, { involvedUID: 'p2' })).toBe(false);
  });

  it('matches an event naming no uid to any of the name and group, whatever generation', () => {
    expect(same({}, {})).toBe(true);
    expect(same({}, { involvedUID: 'p1' })).toBe(true);
    expect(same({ involvedUID: 'p1' }, {})).toBe(true);
    expect(same({}, { involvedAPIGroup: 'example.io' })).toBe(false);
  });

  it('matches events naming no group only through their uid', () => {
    expect(same({ involvedAPIGroup: null }, { involvedAPIGroup: null })).toBe(false);
    expect(same({ involvedAPIGroup: null }, {})).toBe(false);
    expect(same({ involvedAPIGroup: null, involvedUID: 'p1' }, { involvedUID: 'p1' })).toBe(true);
  });

  it('matches no events naming no object', () => {
    const none = { involvedKind: '', involvedNamespace: '', involvedName: '' };
    expect(same(none, none)).toBe(false);
  });

  it('keeps apart two nodes’ static Pods of one uid', () => {
    expect(
      same({ involvedUID: 'hash', involvedName: 'etcd-node-1' }, { involvedUID: 'hash', involvedName: 'etcd-node-1' }),
    ).toBe(true);
    expect(
      same({ involvedUID: 'hash', involvedName: 'etcd-node-1' }, { involvedUID: 'hash', involvedName: 'etcd-node-2' }),
    ).toBe(false);
  });

  it('matches the kubelet’s Starting and the node lifecycle controller’s RegisteredNode on one Node', () => {
    const starting = { ...node, involvedUID: 'worker-1', involvedAPIGroup: null };
    const registered = { ...node, involvedUID: '9f1c2e4a-node' };
    expect(same(starting, registered)).toBe(true);
    expect(same(registered, starting)).toBe(true);
    expect(same(starting, { ...registered, involvedAPIGroup: 'example.io' })).toBe(false);
  });

  it('matches the scheduler’s Scheduled and the taint eviction controller’s TaintManagerEviction on one Pod', () => {
    const scheduled = { involvedUID: 'p1' };
    const eviction = { involvedUID: '' };
    expect(same(scheduled, eviction)).toBe(true);
    expect(same(eviction, scheduled)).toBe(true);
  });

  it('gives each pair one answer whichever is asked about, and never matches two groups', () => {
    const events: ClusterCachedDataEvent[] = [];
    for (const involvedKind of ['Node', 'Pod']) {
      for (const involvedName of ['worker-1', '']) {
        for (const involvedAPIGroup of ['', 'example.io', null]) {
          for (const involvedUID of ['', involvedName, 'other']) {
            const fields = { involvedKind, involvedNamespace: '', involvedName, involvedAPIGroup, involvedUID };
            events.push({ ...evt(`e${events.length}`), ...fields });
          }
        }
      }
    }
    const asymmetric: string[] = [];
    const acrossGroups: string[] = [];
    for (const a of events) {
      for (const b of events) {
        const pair = `${a.uid} / ${b.uid}`;
        if (isSameObject(a, b) !== isSameObject(b, a)) asymmetric.push(pair);
        const { involvedAPIGroup: x } = a;
        const { involvedAPIGroup: y } = b;
        if (x !== null && y !== null && x !== y && isSameObject(a, b)) acrossGroups.push(pair);
      }
    }
    expect(events).toHaveLength(36);
    expect(asymmetric).toEqual([]);
    expect(acrossGroups).toEqual([]);
  });
});

const PODS = { apiVersion: 'v1', resource: 'pods' };
const NODES = { apiVersion: 'v1', resource: 'nodes' };
const mirrored = (hash: unknown) => ({ metadata: { annotations: { 'kubernetes.io/config.mirror': hash } } });

describe('involvedObjectFor', () => {
  const node = { ...NODES, uid: 'u1', kind: 'Node', namespace: '', name: 'w1' };

  it('reads the group off the apiVersion', () => {
    expect(involvedObjectFor(node).apiGroup).toBe('');
    expect(involvedObjectFor({ ...node, apiVersion: 'example.com/v1' }).apiGroup).toBe('example.com');
  });

  it('marks a core Node alone', () => {
    expect(involvedObjectFor(node).isCoreNode).toBe(true);
    expect(involvedObjectFor({ ...node, apiVersion: 'example.com/v1' }).isCoreNode).toBe(false);
  });
});

describe('staticPodUIDOf', () => {
  it('reads a core mirror Pod’s static Pod uid', () => {
    expect(staticPodUIDOf(PODS, mirrored('abc123'))).toBe('abc123');
  });

  it('reads none off another kind carrying the annotation, a custom Pod kind included', () => {
    expect(staticPodUIDOf({ apiVersion: 'apps/v1', resource: 'deployments' }, mirrored('abc123'))).toBeUndefined();
    expect(staticPodUIDOf({ apiVersion: 'example.com/v1', resource: 'pods' }, mirrored('abc123'))).toBeUndefined();
  });

  it('reads none off a Pod that mirrors none', () => {
    expect(staticPodUIDOf(PODS, { metadata: {} })).toBeUndefined();
    expect(staticPodUIDOf(PODS, mirrored(''))).toBeUndefined();
    expect(staticPodUIDOf(PODS, mirrored(7))).toBeUndefined();
    expect(staticPodUIDOf(PODS, null)).toBeUndefined();
  });
});
