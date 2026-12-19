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
// Local-Server reads in SQL so the page downloads none of the objects behind them.
import { useMemo } from 'react';

import { graphql } from '@/gql';
import type { ClusterCachedDataOverviewStateWatchSubscription } from '@/gql/graphql';
import { useActiveCluster } from '@/lib/active-cluster';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';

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
          label
          firstSeenAt
          clusterAt
        }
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

// The active cache's overview in `namespace`, '' for every namespace, and whether it is the
// current reading rather than the last one held through a replay: undefined until its first
// value, and while the cluster has no active cache. `phase` is the watch's, so a reader tells a
// slow first value from a refused one. The subscription is shared, which holds while its readers
// never mount together: the Overview page and /chat's glance are different routes. A reader that
// can mount beside another, late, would miss the snapshot and needs a provider.
export function useClusterCachedDataOverviewStateWatch(namespace: string): {
  overview: (ClusterCachedDataOverview & { live: boolean }) | undefined;
  phase: SubscriptionPhase;
} {
  const { clusterID, cacheID, active } = useActiveCluster();
  const { data, phase } = useFoldedSubscription<
    ClusterCachedDataOverviewStateWatchSubscription,
    ClusterCachedDataOverview
  >(
    {
      query: ClusterCachedDataOverviewStateWatchDocument,
      variables: { id: clusterID ?? '', cacheID: cacheID ?? '', namespace },
      pause: !active,
    },
    stateWatchReducer((d) => d.clusterCachedDataOverviewStateWatch),
  );
  const live = phase === 'live';
  // A value read for another pair is a straggler from the subscription before a switch.
  const current = active && data && data.cacheID === cacheID && data.namespace === namespace ? data : undefined;
  const overview = useMemo(() => current && { ...current, live }, [current, live]);
  return { overview, phase };
}
