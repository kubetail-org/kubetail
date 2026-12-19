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
// control while its write is in flight, keeps what Local-Server refused, and follows
// each write it took until the watch shows it.
import { createContext, useContext, useMemo, useRef, useState } from 'react';
import { useMutation } from 'urql';

import { ClusterDefaultSetMutation, ClusterEnabledSetMutation } from '@/lib/cluster-mutations';
import { type Cluster, useClusters } from '@/lib/clusters';

// A write to one cluster: the value it sets.
export type ClusterWrite = { id: string; kind: 'enabled' | 'default'; value: boolean };

// A write Local-Server refused.
export type ClusterWriteRefusal = Omit<ClusterWrite, 'id'>;

type Locks = {
  // The clusters whose enabled write is in flight.
  enabling: ReadonlySet<string>;
  defaultPending: boolean;
};

export type ClusterWrites = {
  // Each does nothing while its control is held.
  setEnabled: (id: string, enabled: boolean) => void;
  setDefault: (id: string, isDefault: boolean) => void;
  // Whether the cluster's enable control is held.
  isEnabling: (id: string) => boolean;
  // Whether every default control is held: a default write is in flight.
  defaultPending: boolean;
  // The cluster's last refused write, until the next write to it or the watch shows
  // its value.
  refusal: (id: string) => ClusterWriteRefusal | undefined;
  // No write is in flight, and the watch shows each one Local-Server took. A watch that
  // is not live counts as showing them: the window picks no cluster from it.
  settled: boolean;
};

const ClusterWritesCtx = createContext<ClusterWrites | null>(null);

// Whether the record shows the write. A record gone shows every write to it.
function shows(clusters: Cluster[], write: ClusterWrite): boolean {
  const record = clusters.find((c) => c.id === write.id);
  if (!record) return true;
  return (write.kind === 'enabled' ? record.spec.enabled : record.spec.isDefault) === write.value;
}

// A write taken replaces any earlier one to its cluster, and a default write every
// earlier default write: Local-Server moves the flag off the old default, so the watch
// may never show the earlier value.
const supersedes = (next: ClusterWrite) => (w: ClusterWrite) =>
  w.id === next.id || (next.kind === 'default' && w.kind === 'default');

export function ClusterWritesProvider({ children }: { children: React.ReactNode }) {
  const [, sendEnabled] = useMutation(ClusterEnabledSetMutation);
  const [, sendDefault] = useMutation(ClusterDefaultSetMutation);
  const { clusters, phase } = useClusters();
  const [locks, setLocks] = useState<Locks>({ enabling: new Set(), defaultPending: false });
  const [refused, setRefused] = useState<ReadonlyMap<string, ClusterWrite>>(new Map());
  // The writes Local-Server took that the watch does not show yet.
  const [unshown, setUnshown] = useState<readonly ClusterWrite[]>([]);
  // What a press checks: a second click can land before the first one's render.
  const held = useRef(locks);
  // Each cluster's latest write: only it may draw a refusal or be followed.
  const latest = useRef(new Map<string, number>());
  const sequence = useRef(0);

  // Forget each write once a live watch shows it.
  if (phase === 'live' && clusters && unshown.some((w) => shows(clusters, w))) {
    setUnshown(unshown.filter((w) => !shows(clusters, w)));
  }

  const value = useMemo((): ClusterWrites => {
    const lock = (change: (prev: Locks) => Locks) => {
      held.current = change(held.current);
      setLocks(held.current);
    };

    const send = (write: ClusterWrite, request: () => Promise<{ error?: unknown }>, release: () => void) => {
      sequence.current += 1;
      const n = sequence.current;
      latest.current.set(write.id, n);
      setRefused((prev) => new Map([...prev].filter(([id]) => id !== write.id)));
      void request().then(({ error }) => {
        release();
        if (latest.current.get(write.id) !== n) return;
        if (error) setRefused((prev) => new Map(prev).set(write.id, write));
        else setUnshown((prev) => [...prev.filter((w) => !supersedes(write)(w)), write]);
      });
    };

    const setEnabled = (id: string, enabled: boolean) => {
      if (held.current.enabling.has(id)) return;
      lock((prev) => ({ ...prev, enabling: new Set(prev.enabling).add(id) }));
      send(
        { id, kind: 'enabled', value: enabled },
        () => sendEnabled({ id, enabled }),
        () =>
          lock((prev) => {
            const enabling = new Set(prev.enabling);
            enabling.delete(id);
            return { ...prev, enabling };
          }),
      );
    };

    const setDefault = (id: string, isDefault: boolean) => {
      if (held.current.defaultPending) return;
      lock((prev) => ({ ...prev, defaultPending: true }));
      send(
        { id, kind: 'default', value: isDefault },
        () => sendDefault({ id, isDefault }),
        () => lock((prev) => ({ ...prev, defaultPending: false })),
      );
    };

    const refusal = (id: string) => {
      const write = refused.get(id);
      if (!write || (clusters && shows(clusters, write))) return undefined;
      return { kind: write.kind, value: write.value };
    };

    return {
      setEnabled,
      setDefault,
      isEnabling: (id) => locks.enabling.has(id),
      defaultPending: locks.defaultPending,
      refusal,
      settled: locks.enabling.size === 0 && !locks.defaultPending && (phase !== 'live' || unshown.length === 0),
    };
  }, [locks, refused, unshown, clusters, phase, sendEnabled, sendDefault]);
  return <ClusterWritesCtx.Provider value={value}>{children}</ClusterWritesCtx.Provider>;
}

export function useClusterWrites(): ClusterWrites {
  const writes = useContext(ClusterWritesCtx);
  if (!writes) throw new Error('useClusterWrites must be used within a ClusterWritesProvider');
  return writes;
}
