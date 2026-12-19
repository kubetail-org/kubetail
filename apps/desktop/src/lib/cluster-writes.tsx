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
// row's controls while a write to it is in flight, keeps what Local-Server refused, and
// keeps the flags each write it took set until a settled list shows them.
import { createContext, useContext, useMemo, useRef, useState } from 'react';
import { useMutation } from 'urql';

import { ClusterDefaultSetMutation, ClusterEnabledSetMutation } from '@/lib/cluster-mutations';
import { type Cluster, useClusters } from '@/lib/clusters';

// A write to one cluster: the value it sets.
export type ClusterWrite = { id: string; kind: 'enabled' | 'default'; value: boolean };

// A write Local-Server refused.
export type ClusterWriteRefusal = Omit<ClusterWrite, 'id'>;

type Flags = { enabled?: boolean; isDefault?: boolean };

type Locks = {
  // The clusters a write to is in flight.
  writing: ReadonlySet<string>;
  defaultPending: boolean;
};

export type ClusterWrites = {
  // Each does nothing while its control is held.
  setEnabled: (id: string, enabled: boolean) => void;
  setDefault: (id: string, isDefault: boolean) => void;
  // Whether a write to the cluster is in flight: its row's controls are held.
  isWriting: (id: string) => boolean;
  // Whether a default write is in flight: every default control is held.
  defaultPending: boolean;
  // The cluster's refused write, until the next write to it or a settled list shows
  // its value.
  refusal: (id: string) => ClusterWriteRefusal | undefined;
  // No write is in flight and a settled list shows every flag the writes taken set: the
  // window can pick its cluster from the default.
  settled: boolean;
};

const ClusterWritesCtx = createContext<ClusterWrites | null>(null);

// The flags Local-Server sets on taking the write: a disable clears the default, and a
// pick clears every other row's.
function expectedAfter(prev: ReadonlyMap<string, Flags>, write: ClusterWrite, rows: string[]) {
  const next = new Map(prev);
  const set = (id: string, flags: Flags) => next.set(id, { ...next.get(id), ...flags });
  if (write.kind === 'enabled') set(write.id, write.value ? { enabled: true } : { enabled: false, isDefault: false });
  else {
    if (write.value) for (const id of new Set([...rows, ...prev.keys()])) set(id, { isDefault: false });
    set(write.id, { isDefault: write.value });
  }
  return next;
}

// The flags the list does not show yet. A row gone shows every flag.
function unshown(expected: ReadonlyMap<string, Flags>, clusters: Cluster[]) {
  const next = new Map<string, Flags>();
  for (const [id, flags] of expected) {
    const spec = clusters.find((c) => c.id === id)?.spec;
    if (!spec) continue;
    const left: Flags = {};
    if (flags.enabled !== undefined && flags.enabled !== spec.enabled) left.enabled = flags.enabled;
    if (flags.isDefault !== undefined && flags.isDefault !== spec.isDefault) left.isDefault = flags.isDefault;
    if (Object.keys(left).length > 0) next.set(id, left);
  }
  return next;
}

const flagCount = (flags: ReadonlyMap<string, Flags>) =>
  [...flags.values()].reduce((n, f) => n + Object.keys(f).length, 0);

function shows(clusters: Cluster[], write: ClusterWrite) {
  const spec = clusters.find((c) => c.id === write.id)?.spec;
  return !spec || (write.kind === 'enabled' ? spec.enabled : spec.isDefault) === write.value;
}

export function ClusterWritesProvider({ children }: { children: React.ReactNode }) {
  const [, sendEnabled] = useMutation(ClusterEnabledSetMutation);
  const [, sendDefault] = useMutation(ClusterDefaultSetMutation);
  // `settled`: live, and every row on show is current. A held or unread row can show a
  // flag Local-Server has since changed.
  const { clusters, settled: listSettled } = useClusters();
  const [locks, setLocks] = useState<Locks>({ writing: new Set(), defaultPending: false });
  const [refused, setRefused] = useState<ReadonlyMap<string, ClusterWrite>>(new Map());
  const [expected, setExpected] = useState<ReadonlyMap<string, Flags>>(new Map());
  // What a press checks: a second click can land before the first one's render.
  const held = useRef(locks);

  // Forget each flag, and each refusal, once a settled list shows it.
  if (listSettled && clusters) {
    const left = unshown(expected, clusters);
    if (flagCount(left) !== flagCount(expected)) setExpected(left);
    if ([...refused.values()].some((w) => shows(clusters, w))) {
      setRefused(new Map([...refused].filter(([, w]) => !shows(clusters, w))));
    }
  }

  const value = useMemo((): ClusterWrites => {
    const lock = (change: (prev: Locks) => Locks) => {
      held.current = change(held.current);
      setLocks(held.current);
    };

    // One write to a row at a time, so Local-Server takes a row's writes in the order
    // they were made.
    const send = (write: ClusterWrite, request: () => Promise<{ error?: unknown }>) => {
      const { id, kind } = write;
      const rows = clusters?.map((c) => c.id) ?? [];
      lock((prev) => ({
        writing: new Set(prev.writing).add(id),
        defaultPending: prev.defaultPending || kind === 'default',
      }));
      setRefused((prev) => new Map([...prev].filter(([key]) => key !== id)));
      void request().then(({ error }) => {
        lock((prev) => {
          const writing = new Set(prev.writing);
          writing.delete(id);
          return { writing, defaultPending: prev.defaultPending && kind !== 'default' };
        });
        if (error) setRefused((prev) => new Map(prev).set(id, write));
        else setExpected((prev) => expectedAfter(prev, write, rows));
      });
    };

    const setEnabled = (id: string, enabled: boolean) => {
      if (held.current.writing.has(id)) return;
      send({ id, kind: 'enabled', value: enabled }, () => sendEnabled({ id, enabled }));
    };

    const setDefault = (id: string, isDefault: boolean) => {
      if (held.current.writing.has(id) || held.current.defaultPending) return;
      send({ id, kind: 'default', value: isDefault }, () => sendDefault({ id, isDefault }));
    };

    const refusal = (id: string) => {
      const write = refused.get(id);
      return write && { kind: write.kind, value: write.value };
    };

    return {
      setEnabled,
      setDefault,
      isWriting: (id) => locks.writing.has(id),
      defaultPending: locks.defaultPending,
      refusal,
      settled: locks.writing.size === 0 && expected.size === 0,
    };
  }, [locks, refused, expected, clusters, sendEnabled, sendDefault]);
  return <ClusterWritesCtx.Provider value={value}>{children}</ClusterWritesCtx.Provider>;
}

export function useClusterWrites(): ClusterWrites {
  const writes = useContext(ClusterWritesCtx);
  if (!writes) throw new Error('useClusterWrites must be used within a ClusterWritesProvider');
  return writes;
}
