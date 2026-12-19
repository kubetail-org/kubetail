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

// The window's writes of a cluster's enabled flag and of the default cluster, for every
// view that makes them. Views draw the values from clusterCollectionWatch; this holds a
// control while its write is in flight and keeps what Local-Server refused.
import { createContext, useContext, useMemo, useRef, useState } from 'react';
import { useMutation } from 'urql';

import { ClusterDefaultSetMutation, ClusterEnabledSetMutation } from '@/lib/cluster-mutations';
import { useClusters } from '@/lib/clusters';
import { useKubeConfig } from '@/lib/kube-config';

// A write Local-Server refused: what it would have set.
export type ClusterWriteRefusal = { kind: 'enabled' | 'default'; value: boolean };

type DefaultWrite = { id: string; isDefault: boolean };

type State = {
  // The clusters whose enabled write is in flight.
  enabling: ReadonlySet<string>;
  defaultPending: boolean;
  // Each cluster's last refused write, until the next write to it.
  refused: ReadonlyMap<string, ClusterWriteRefusal>;
  // The last default write Local-Server took.
  acceptedDefault: DefaultWrite | null;
};

export type ClusterWrites = {
  // Each does nothing while its control is held.
  setEnabled: (id: string, enabled: boolean) => void;
  setDefault: (id: string, isDefault: boolean) => void;
  // Whether the cluster's enable control is held.
  isEnabling: (id: string) => boolean;
  // Whether every default control is held: a default write is in flight.
  defaultPending: boolean;
  refusal: (id: string) => ClusterWriteRefusal | undefined;
  acceptedDefault: DefaultWrite | null;
};

const ClusterWritesCtx = createContext<ClusterWrites | null>(null);

const INITIAL: State = { enabling: new Set(), defaultPending: false, refused: new Map(), acceptedDefault: null };

export function ClusterWritesProvider({ children }: { children: React.ReactNode }) {
  const [, sendEnabled] = useMutation(ClusterEnabledSetMutation);
  const [, sendDefault] = useMutation(ClusterDefaultSetMutation);
  const [state, setState] = useState(INITIAL);
  // What a press checks: a second click can land before the first one's render.
  const current = useRef(state);

  const value = useMemo((): ClusterWrites => {
    const update = (change: (prev: State) => Partial<State>) => {
      current.current = { ...current.current, ...change(current.current) };
      setState(current.current);
    };
    const withRefusal = (prev: State, id: string, refusal: ClusterWriteRefusal | null) => {
      const refused = new Map(prev.refused);
      if (refusal) refused.set(id, refusal);
      else refused.delete(id);
      return refused;
    };

    const setEnabled = (id: string, enabled: boolean) => {
      if (current.current.enabling.has(id)) return;
      update((prev) => ({ enabling: new Set(prev.enabling).add(id), refused: withRefusal(prev, id, null) }));
      void sendEnabled({ id, enabled }).then(({ error }) =>
        update((prev) => {
          const enabling = new Set(prev.enabling);
          enabling.delete(id);
          return {
            enabling,
            refused: error ? withRefusal(prev, id, { kind: 'enabled', value: enabled }) : prev.refused,
          };
        }),
      );
    };

    const setDefault = (id: string, isDefault: boolean) => {
      if (current.current.defaultPending) return;
      update((prev) => ({ defaultPending: true, refused: withRefusal(prev, id, null) }));
      void sendDefault({ id, isDefault }).then(({ error }) =>
        update((prev) =>
          error
            ? { defaultPending: false, refused: withRefusal(prev, id, { kind: 'default', value: isDefault }) }
            : { defaultPending: false, acceptedDefault: { id, isDefault } },
        ),
      );
    };

    return {
      setEnabled,
      setDefault,
      isEnabling: (id) => state.enabling.has(id),
      defaultPending: state.defaultPending,
      refusal: (id) => state.refused.get(id),
      acceptedDefault: state.acceptedDefault,
    };
  }, [state, sendEnabled, sendDefault]);
  return <ClusterWritesCtx.Provider value={value}>{children}</ClusterWritesCtx.Provider>;
}

export function useClusterWrites(): ClusterWrites {
  const writes = useContext(ClusterWritesCtx);
  if (!writes) throw new Error('useClusterWrites must be used within a ClusterWritesProvider');
  return writes;
}

// Whether no default write is in flight and the watches show the last one Local-Server
// took: a pick as the kubeconfig's default, a removal on its record. A window that fixes
// its cluster from the default waits on it.
export function useDefaultWritesSettled(): boolean {
  const { defaultPending, acceptedDefault } = useClusterWrites();
  const { kubeConfig } = useKubeConfig();
  const { clusters } = useClusters();
  if (defaultPending) return false;
  if (!acceptedDefault) return true;
  const { id, isDefault } = acceptedDefault;
  // A removed default can stay the kubeconfig's, as its current-context.
  if (!isDefault) return clusters?.find((c) => c.id === id)?.spec.isDefault === false;
  return kubeConfig?.defaultClusterID === id;
}
