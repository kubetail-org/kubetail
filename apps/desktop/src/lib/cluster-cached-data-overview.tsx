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

// The active cache's overview: the Dashboard Overview's counts and first few rows, which the
// sidecar reads in SQL so the page downloads none of the objects behind them.
import { graphql } from '@/gql';
import type { ClusterCachedDataOverviewStateWatchSubscription } from '@/gql/graphql';
import { useActiveCluster } from '@/lib/active-cluster';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';

const ClusterCachedDataOverviewStateWatchDocument = graphql(`
  subscription ClusterCachedDataOverviewStateWatch($id: ClusterID!, $cacheID: ObjectID!, $namespace: String!) {
    clusterCachedDataOverviewStateWatch(id: $id, cacheID: $cacheID, namespace: $namespace) {
      exists
      cacheID
      namespace
      asOf
      nodes {
        total
        ready
      }
      pods {
        total
        running
        failing
        pending
      }
      problemPods {
        uid
        name
        namespace
        ownerKind
        ownerName
        status {
          verdict
          reason
          label
          detail
          firstSeenAt
          clusterAt
        }
        staticPodUID
      }
      namespaceCount
      workloadCount
      namespaces {
        name
        workloads
        pods
      }
      warningCount
      warnings {
        uid
        reason
        involvedKind
        involvedNamespace
        involvedName
        lastSeen
      }
    }
  }
`);

export type ClusterCachedDataOverview =
  ClusterCachedDataOverviewStateWatchSubscription['clusterCachedDataOverviewStateWatch'];

// The active cache's overview in `namespace`, '' for every namespace: undefined until its first
// value, and while the cluster has no active cache. The Overview page is its only consumer, so
// the subscription is shared; a second consumer that can mount late would move it into a
// provider.
export function useClusterCachedDataOverviewStateWatch(namespace: string): ClusterCachedDataOverview | undefined {
  const { clusterID, cacheID, active } = useActiveCluster();
  const { data } = useFoldedSubscription<ClusterCachedDataOverviewStateWatchSubscription, ClusterCachedDataOverview>(
    {
      query: ClusterCachedDataOverviewStateWatchDocument,
      variables: { id: clusterID ?? '', cacheID: cacheID ?? '', namespace },
      pause: !active,
    },
    stateWatchReducer((d) => d.clusterCachedDataOverviewStateWatch),
  );
  // A value read for another pair is a straggler from the subscription before a switch.
  if (!active || !data || data.cacheID !== cacheID || data.namespace !== namespace) return undefined;
  return data;
}
