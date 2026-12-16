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

// The onboarding screen's clusters pill: how many clusters the kubeconfig holds,
// and *Review*, which lists them to enable, disable or make the default. Each
// change writes through, and the row redraws from clusterCollectionWatch.
import { Badge } from '@kubetail/ui/elements/badge';
import { Button } from '@kubetail/ui/elements/button';
import { Checkbox } from '@kubetail/ui/elements/checkbox';
import { CircleAlert, CircleCheck, Info } from 'lucide-react';
import { useId, useState } from 'react';
import { useMutation } from 'urql';

import { Dialog } from '@/components/primitives/dialog';
import { VisibleText } from '@/components/primitives/visible-text';
import { countLabel } from '@/lib/cluster-health';
import { ClusterDefaultSetMutation, ClusterEnabledSetMutation } from '@/lib/cluster-mutations';
import { type Cluster, displayName, useClusters } from '@/lib/clusters';
import { useLastSettled } from '@/lib/graphql/use-last-settled';
import { defaultCluster, isSwitchable } from '@/lib/kube-config';
import { visibleTitle } from '@/lib/visible-text';

const PILL_CLASS = 'flex items-center gap-2 rounded-full border border-input py-1 pr-1.5 pl-3';

export function ClustersReview() {
  const { clusters: watched, phase } = useClusters();
  // Held through a reconnect, so an open review outlasts the redial.
  const clusters = useLastSettled(watched, watched !== null);
  const [open, setOpen] = useState(false);
  const present = clusters?.filter((c) => c.status.source.kubeconfig?.isPresent) ?? [];
  const found = present.length > 0;
  // What a new window opens on: the user's pick, else the kubeconfig's current-context.
  const defaultId = defaultCluster(present.filter(isSwitchable))?.id;
  // The dialog unmounts once its list empties; close it, or a returning cluster
  // would reopen it unasked.
  if (open && !found) setOpen(false);

  if (clusters === null) {
    // Blank while loading: a half-listed fleet must not read as the whole.
    if (phase !== 'failed') return null;
    return (
      <div data-testid="clusters-pill" role="alert" className={PILL_CLASS}>
        <CircleAlert aria-hidden className="size-4 text-destructive" />
        <span className="pr-1.5 text-xs text-muted-foreground">Couldn’t read the clusters in your kubeconfig</span>
      </div>
    );
  }

  const Icon = found ? CircleCheck : Info;
  return (
    <>
      <div data-testid="clusters-pill" className={PILL_CLASS}>
        <Icon aria-hidden className="size-4 text-foreground" />
        <span className="text-xs text-muted-foreground">
          {found ? countLabel(present.length, 'cluster') : 'No clusters'} found in your kubeconfig
        </span>
        {found && (
          <Button variant="ghost" size="sm" onClick={() => setOpen(true)}>
            Review
          </Button>
        )}
      </div>
      {found && (
        <Dialog
          open={open}
          onOpenChange={setOpen}
          title="Clusters"
          description="Found in your kubeconfig. Kubetail adds the selected clusters, and the default one opens first."
          className="sm:max-w-[460px]"
        >
          <div className="flex flex-col gap-4">
            <ul className="divide-y divide-input rounded-lg border border-input">
              {present.map((c) => (
                <ClusterRow key={c.id} cluster={c} isDefault={c.id === defaultId} />
              ))}
            </ul>
            <div className="flex justify-end gap-2 pt-1">
              <Button size="sm" onClick={() => setOpen(false)}>
                Done
              </Button>
            </div>
          </div>
        </Dialog>
      )}
    </>
  );
}

function ClusterRow({ cluster, isDefault }: { cluster: Cluster; isDefault: boolean }) {
  const { id, spec } = cluster;
  const name = displayName(cluster);
  /* v8 ignore next -- a row is drawn only for a cluster its kubeconfig lists */
  const kubeconfigName = cluster.status.source.kubeconfig?.cluster.name ?? '';
  const nameId = useId();
  const setDefaultId = useId();
  const [, setEnabled] = useMutation(ClusterEnabledSetMutation);
  const [, setDefault] = useMutation(ClusterDefaultSetMutation);
  return (
    <li className="flex items-center gap-3 py-2 pr-2 pl-3">
      <Checkbox
        aria-labelledby={nameId}
        checked={spec.enabled}
        onCheckedChange={(enabled) => void setEnabled({ id, enabled })}
      />
      <div className="flex min-w-0 flex-1 flex-col">
        <span
          id={nameId}
          title={visibleTitle(name)}
          className="truncate text-[13px] font-medium text-popover-foreground"
        >
          <VisibleText text={name} />
        </span>
        <span title={visibleTitle(kubeconfigName)} className="truncate text-[11px] text-muted-foreground">
          <VisibleText text={kubeconfigName} />
        </span>
      </div>
      {/* Fixed width, so the badge and the button line up down the list. A disabled
          cluster can't be the default, so its slot is empty. */}
      <div data-slot="default" className="flex w-27 shrink-0 justify-center">
        {spec.enabled &&
          (isDefault ? (
            <Badge variant="secondary" className="h-auto px-1.5 py-px text-[11px] text-muted-foreground">
              Default
            </Badge>
          ) : (
            <Button
              id={setDefaultId}
              variant="ghost"
              size="sm"
              aria-labelledby={`${setDefaultId} ${nameId}`}
              onClick={() => void setDefault({ id, isDefault: true })}
            >
              Set as default
            </Button>
          ))}
      </div>
    </li>
  );
}
