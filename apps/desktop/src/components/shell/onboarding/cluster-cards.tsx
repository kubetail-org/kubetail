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

// The onboarding's clusters step: a card per cluster the kubeconfig holds, with a
// switch that adds it or leaves it out. Each change writes through, and the card
// redraws from clusterCollectionWatch. The card itself takes no click: only its
// switch does.
import { Switch } from '@kubetail/ui/elements/switch';
import { CircleAlert } from 'lucide-react';
import { useId } from 'react';
import { useMutation } from 'urql';

import { VisibleText } from '@/components/primitives/visible-text';
import { ClusterEnabledSetMutation } from '@/lib/cluster-mutations';
import { type Cluster, displayName } from '@/lib/clusters';
import { type SubscriptionPhase, snapshotState } from '@/lib/graphql/use-folded-subscription';
import { visibleTitle } from '@/lib/visible-text';

const NOTE_CLASS = 'flex items-center gap-2 text-[13px] text-muted-foreground';

export function ClusterCards({ clusters, phase }: { clusters: Cluster[] | null; phase: SubscriptionPhase }) {
  if (clusters === null) {
    // Blank while loading: a half-listed fleet must not read as the whole.
    if (snapshotState(phase) !== 'failed') return null;
    return (
      <p data-testid="cluster-cards" role="alert" className={NOTE_CLASS}>
        <CircleAlert aria-hidden className="size-4 text-destructive" />
        Couldn’t read the clusters in your kubeconfig
      </p>
    );
  }
  if (clusters.length === 0) {
    return (
      <p data-testid="cluster-cards" className={NOTE_CLASS}>
        No clusters found in your kubeconfig
      </p>
    );
  }
  return (
    <ul data-testid="cluster-cards" className="flex max-w-225 flex-wrap justify-center gap-2">
      {clusters.map((c) => (
        <ClusterCard key={c.id} cluster={c} />
      ))}
    </ul>
  );
}

function ClusterCard({ cluster }: { cluster: Cluster }) {
  const { id, spec } = cluster;
  const name = displayName(cluster);
  /* v8 ignore next -- a card is drawn only for a cluster its kubeconfig lists */
  const kubeconfigName = cluster.status.source.kubeconfig?.cluster.name ?? '';
  const nameId = useId();
  const [, setEnabled] = useMutation(ClusterEnabledSetMutation);
  return (
    <li className="flex h-12.5 w-49 items-center gap-3 rounded-lg border border-border bg-card px-3 py-2.5">
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span
          id={nameId}
          title={visibleTitle(name)}
          className="truncate text-xs leading-[normal] font-medium text-foreground"
        >
          <VisibleText text={name} />
        </span>
        <span
          title={visibleTitle(kubeconfigName)}
          className="truncate text-[10px] leading-[normal] text-muted-foreground"
        >
          <VisibleText text={kubeconfigName} />
        </span>
      </div>
      <Switch
        aria-labelledby={nameId}
        checked={spec.enabled}
        onCheckedChange={(enabled) => void setEnabled({ id, enabled })}
      />
    </li>
  );
}
