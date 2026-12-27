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

import { currentContextCluster, isSwitchable, useClusters } from '@/lib/clusters';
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
  // Whether the entry `user` names holds a client certificate.
  hasClientCertificate: boolean;
};

export type KubeClusterEntry = {
  server: string;
  insecureSkipTLSVerify: boolean;
  hasCertificateAuthority: boolean;
};

// Why a connection through this entry, as a user with or without a client certificate,
// checks no certificate, or null when it does. A server with no scheme (`localhost:8080`,
// `10.0.0.1:6443`) is dialled as client-go dials it: https when either half names a
// certificate or verifying is skipped, else plain http. `clustercard.tlsPosture` answers
// the model by the same rule; change the two together.
// Local-Server mirrors the file and draws no verdict, so this is the one place the
// question is answered — a second caller re-deriving it is how the http arm goes
// missing.
export function tlsUnverifiedReason(
  entry: KubeClusterEntry | null,
  hasClientCertificate: boolean,
): 'skip-verify' | 'plain-http' | null {
  // An entry with no server is never dialled.
  if (!entry?.server) return null;
  const { server, insecureSkipTLSVerify, hasCertificateAuthority } = entry;
  const https = server.includes('://')
    ? server.toLowerCase().startsWith('https://')
    : hasCertificateAuthority || hasClientCertificate || insecureSkipTLSVerify;
  if (!https) return 'plain-http';
  return insecureSkipTLSVerify ? 'skip-verify' : null;
}

export type KubeConfig = {
  // The kubeconfig's `current-context`, when it names a switchable context; else ''.
  currentContext: string;
  contexts: KubeContextInfo[];
};

type KubeConfigContextValue = {
  // null until the cluster snapshot is complete; a present value with no contexts
  // means a genuinely empty kubeconfig.
  kubeConfig: KubeConfig | null;
  // `useClusters()`'s phase.
  phase: SubscriptionPhase;
};

const KubeConfigCtx = createContext<KubeConfigContextValue | null>(null);

export function KubeConfigProvider({ children }: { children: React.ReactNode }) {
  const { clusters, phase } = useClusters();
  const value = useMemo<KubeConfigContextValue>(() => {
    if (clusters === null) return { kubeConfig: null, phase };
    const present = clusters.filter(isSwitchable);
    const currentContext = currentContextCluster(present)?.spec.source.kubeconfig?.context ?? '';
    const contexts = present.map((c) => ({
      clusterID: c.id,
      /* v8 ignore start -- a switchable record has both kubeconfig sources; this narrows their types */
      name: c.spec.source.kubeconfig?.context ?? '',
      cluster: c.status.source.kubeconfig?.cluster.name ?? '',
      user: c.status.source.kubeconfig?.user.name ?? '',
      clusterEntry: c.status.source.kubeconfig?.cluster.entry ?? null,
      hasClientCertificate: c.status.source.kubeconfig?.user.hasClientCertificate ?? false,
      /* v8 ignore stop */
    }));
    return { phase, kubeConfig: { currentContext, contexts } };
  }, [clusters, phase]);
  return <KubeConfigCtx.Provider value={value}>{children}</KubeConfigCtx.Provider>;
}

export function useKubeConfig(): KubeConfigContextValue {
  const ctx = useContext(KubeConfigCtx);
  if (!ctx) throw new Error('useKubeConfig must be used inside <KubeConfigProvider>');
  return ctx;
}
