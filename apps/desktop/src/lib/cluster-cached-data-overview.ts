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

// The active cache's overview under the namespace scope, counted by the sidecar: one state
// watch in place of a watch per kind. The Overview page is its only consumer, so the
// subscription is shared; a second consumer that can mount late moves it into a provider.
import { graphql } from '@/gql';
import type { ClusterCachedDataOverviewStateWatchSubscription } from '@/gql/graphql';
import { useActiveCluster } from '@/lib/active-cluster';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import { useNamespaceScope } from '@/lib/namespace-scope';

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
          label
          tone
        }
        since
      }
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

// `active` is false while the cluster has no active cache, and once the sidecar says the
// pair names none. `overview` is undefined until a value for the subscribed pair lands.
export function useClusterCachedDataOverviewStateWatch(): {
  active: boolean;
  overview: ClusterCachedDataOverview | undefined;
} {
  const { clusterID, cacheID, active } = useActiveCluster();
  const { namespace = '' } = useNamespaceScope();
  const { data } = useFoldedSubscription<ClusterCachedDataOverviewStateWatchSubscription, ClusterCachedDataOverview>(
    {
      query: ClusterCachedDataOverviewStateWatchDocument,
      variables: { id: clusterID ?? '', cacheID: cacheID ?? '', namespace },
      pause: !active,
    },
    stateWatchReducer((d) => d.clusterCachedDataOverviewStateWatch),
  );
  // Drop a value left by the subscription a cache swap or a namespace switch replaced.
  const current = active && data && data.cacheID === cacheID && data.namespace === namespace ? data : undefined;
  if (current?.exists === false) return { active: false, overview: undefined };
  return { active, overview: current };
}
