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

// One cached object of the active cache, live: `clusterCachedDataObjectStateWatch`, which
// sends that object alone, so a change to another object of its kind costs nothing here.
import { graphql } from '@/gql';
import type { ClusterCachedDataObjectStateWatchSubscription } from '@/gql/graphql';
import { useActiveCluster } from '@/lib/active-cluster';
import { joinProvenance } from '@/lib/graphql/use-cache-collection-watch';
import { perFrame, useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import type { Delivery, SubscriptionPhase, SubscriptionReducer } from '@/lib/graphql/use-folded-subscription';
import type { ObjectRef } from '@/lib/object-actions';

const ClusterCachedDataObjectStateWatchDocument = graphql(`
  subscription ClusterCachedDataObjectStateWatch(
    $id: ClusterID!
    $cacheID: ObjectID!
    $apiVersion: String!
    $resource: String!
    $uid: String!
  ) {
    clusterCachedDataObjectStateWatch(
      id: $id
      cacheID: $cacheID
      apiVersion: $apiVersion
      resource: $resource
      uid: $uid
    ) {
      object {
        uid
        rawJSON
      }
      cacheID
      apiVersion
      resource
      uid
    }
  }
`);

type ObjectState = ClusterCachedDataObjectStateWatchSubscription['clusterCachedDataObjectStateWatch'];

// One cached object as its watch sends it.
export type ClusterCachedDataObjectBody = NonNullable<ObjectState['object']>;

// The object a value names, as a provenance key.
function provenanceOf({ cacheID, apiVersion, resource, uid }: Omit<ObjectState, 'object'>): string {
  return joinProvenance(cacheID, apiVersion, resource, uid);
}

// The object on show, undefined until the watch's first value, and the last body the fold was
// sent: what a deletion leaves behind. `replaying` is a reconnect that has not yet folded a
// value of its own, so what it holds is the last connection's.
type ObjectFold = {
  provenance: string;
  object: ClusterCachedDataObjectBody | null | undefined;
  last: ClusterCachedDataObjectBody | undefined;
  replaying: boolean;
};

// A reconnect keeps what it holds on show, as the last connection's, until its first value.
function restartObjectFold(fold: ObjectFold): ObjectFold {
  return { ...fold, replaying: true };
}

function objectFoldDelivery(fold: ObjectFold): Delivery {
  if (fold.object === undefined) return 'partial';
  return fold.replaying ? 'replaying' : 'whole';
}

// The state watch's fold, which also keeps the last body sent. A value for another object, a
// straggler from the subscription before a switch, is dropped before it is folded. A fold that
// starts from nothing, as a refused replay's does, keeps no body: an object it was never sent
// is not one it saw deleted.
function objectStateReducer(
  provenance: string,
): SubscriptionReducer<ClusterCachedDataObjectStateWatchSubscription, ObjectFold> {
  const reduce = perFrame<ClusterCachedDataObjectStateWatchSubscription, ObjectFold>((prev, data) => {
    const base =
      prev?.provenance === provenance ? prev : { provenance, object: undefined, last: undefined, replaying: false };
    const { object, ...scope } = data.clusterCachedDataObjectStateWatch;
    if (provenanceOf(scope) !== provenance) return base;
    return { provenance, object, last: object ?? base.last, replaying: false };
  });
  reduce.restart = restartObjectFold;
  reduce.delivery = objectFoldDelivery;
  return reduce;
}

// The object `ref` names in the active cache: `object` is undefined until the watch's first
// value, null while the cache holds none; `last` is the last body sent, kept once the object is
// gone. On a connection of its own: a dialog reopened on the same object would join a stream
// already past its first value. Paused without an active cache.
export function useClusterCachedDataObjectStateWatch(ref: ObjectRef): {
  object: ClusterCachedDataObjectBody | null | undefined;
  last: ClusterCachedDataObjectBody | undefined;
  active: boolean;
  phase: SubscriptionPhase;
} {
  const { clusterID, cacheID, active } = useActiveCluster();
  const provenance = joinProvenance(cacheID ?? '', ref.apiVersion, ref.resource, ref.uid);
  const { data, phase } = useFoldedSubscription(
    {
      query: ClusterCachedDataObjectStateWatchDocument,
      variables: {
        id: clusterID ?? '',
        cacheID: cacheID ?? '',
        apiVersion: ref.apiVersion,
        resource: ref.resource,
        uid: ref.uid,
      },
      pause: !active,
    },
    objectStateReducer(provenance),
    { unshared: true },
  );
  // A fold of the object before a switch, for the render in which the provenance moves.
  const fold = active && data?.provenance === provenance ? data : undefined;
  return { object: fold?.object, last: fold?.last, active, phase };
}
