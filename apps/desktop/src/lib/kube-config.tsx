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

// The kubeconfig's context list, derived from the cluster registry stream — must
// mount inside <ClustersProvider>. There is no dedicated kubeConfigWatch; a
// consumer needing the raw kubeconfig should grow the Cluster type instead.
import { createContext, useContext, useMemo } from 'react';

import { type Cluster, useClusters } from '@/lib/clusters';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';

// One switchable context: its record's id, its name, and the kubeconfig cluster/user it
// binds to (the omnibox surfaces the latter).
export type KubeContextInfo = {
  clusterID: string;
  name: string;
  cluster: string;
  user: string;
  // The cluster entry `cluster` names, as the file states it; null when the
  // kubeconfig defines no such entry.
  clusterEntry: KubeClusterEntry | null;
};

export type KubeClusterEntry = {
  server: string;
  insecureSkipTLSVerify: boolean;
};

// Why a connection through this entry checks no certificate, or null when it does.
// Local-Server mirrors the file and draws no verdict, so this is the one place the
// question is answered — a second caller re-deriving it is how the http arm goes
// missing.
export function tlsUnverifiedReason(entry: KubeClusterEntry | null): 'skip-verify' | 'plain-http' | null {
  if (!entry) return null;
  if (entry.server.toLowerCase().startsWith('http://')) return 'plain-http';
  return entry.insecureSkipTLSVerify ? 'skip-verify' : null;
}

export type KubeConfig = {
  // The kubeconfig's `current-context`, when it names a switchable context; else ''.
  currentContext: string;
  // The id of the record a window with no cluster of its own opens on; '' without one or
  // until the list is settled: a stale row of the default can say it is not the default.
  defaultClusterID: string;
  contexts: KubeContextInfo[];
  // The contexts a window can switch to now: `contexts` less any whose cluster is
  // unresolved. `contexts` keeps those, so Settings' lists ride out a transient read error.
  switchable: KubeContextInfo[];
};

type KubeConfigContextValue = {
  // null until the cluster snapshot is complete; a present value with no contexts
  // means a genuinely empty kubeconfig.
  kubeConfig: KubeConfig | null;
  // `useClusters()`'s phase.
  phase: SubscriptionPhase;
  // Whether `id` names a switchable record on a live list. A replay holds rows Local-Server
  // may since have disabled or deleted, so whatever acts on a cluster waits for this.
  canSwitchTo: (id: string | undefined) => boolean;
};

const NEVER = () => false;

// Why a record can or cannot be switched to; the order decides which reason a record with
// several reads as. Disabled records stay tracked but hidden, and one whose context left the
// kubeconfig has nothing to switch to.
export function switchStanding(c: Cluster): 'ready' | 'disabled' | 'not-from-kubeconfig' | 'context-gone' | 'checking' {
  if (!c.spec.enabled) return 'disabled';
  if (!c.spec.source.kubeconfig) return 'not-from-kubeconfig';
  const observed = c.status.source.kubeconfig;
  if (!observed) return 'checking';
  return observed.isPresent ? 'ready' : 'context-gone';
}

export function isSwitchable(c: Cluster): boolean {
  return switchStanding(c) === 'ready';
}

// What a window with no cluster of its own opens on, among switchable records: the
// user's default cluster, else the kubeconfig's current-context.
export function defaultCluster(switchable: Cluster[]): Cluster | undefined {
  return switchable.find((c) => c.spec.isDefault) ?? currentContextCluster(switchable);
}

function currentContextCluster(switchable: Cluster[]): Cluster | undefined {
  return switchable.find((c) => c.status.source.kubeconfig?.isDefault);
}

const KubeConfigCtx = createContext<KubeConfigContextValue | null>(null);

export function KubeConfigProvider({ children }: { children: React.ReactNode }) {
  const { clusters, phase, settled, unresolved } = useClusters();
  const value = useMemo<KubeConfigContextValue>(() => {
    if (clusters === null) return { kubeConfig: null, phase, canSwitchTo: NEVER };
    const present = clusters.filter(isSwitchable);
    const currentContext = currentContextCluster(present)?.spec.source.kubeconfig?.context ?? '';
    const contexts = present.map((c) => ({
      clusterID: c.id,
      /* v8 ignore start -- a switchable record has both kubeconfig sources; this narrows their types */
      name: c.spec.source.kubeconfig?.context ?? '',
      cluster: c.status.source.kubeconfig?.cluster.name ?? '',
      user: c.status.source.kubeconfig?.user.name ?? '',
      clusterEntry: c.status.source.kubeconfig?.cluster.entry ?? null,
      /* v8 ignore stop */
    }));
    const switchable = contexts.filter((c) => !unresolved(c.clusterID));
    return {
      phase,
      kubeConfig: {
        currentContext,
        defaultClusterID: (settled && defaultCluster(present)?.id) || '',
        contexts,
        switchable,
      },
      canSwitchTo: (id) => phase === 'live' && switchable.some((c) => c.clusterID === id),
    };
  }, [clusters, phase, settled, unresolved]);
  return <KubeConfigCtx.Provider value={value}>{children}</KubeConfigCtx.Provider>;
}

export function useKubeConfig(): KubeConfigContextValue {
  const ctx = useContext(KubeConfigCtx);
  if (!ctx) throw new Error('useKubeConfig must be used inside <KubeConfigProvider>');
  return ctx;
}
