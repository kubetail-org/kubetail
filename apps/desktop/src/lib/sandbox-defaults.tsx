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

// Where a new chat's sandbox starts, its switch and each capability: the one
// reader of its state watch and its mutations. A new chat's Send waits while a
// change is in flight, so the sandbox it sends with shows the default the change
// landed on.
import { createContext, useContext, useMemo, useState } from 'react';
import type { ReactNode } from 'react';
import { useMutation } from 'urql';

import { graphql } from '@/gql';
import type { SandboxDefaultsStateWatchSubscription } from '@/gql/graphql';
import { useActiveCluster } from '@/lib/active-cluster';
import { usePendingSwitch, useSwitchingAny } from '@/lib/chat-switch';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import type { SandboxSettings, SandboxSettingsPatch } from '@/lib/sandbox-settings';

const SandboxDefaultsStateWatchDocument = graphql(`
  subscription SandboxDefaultsStateWatch($clusterID: ClusterID) {
    sandboxDefaultsStateWatch(clusterID: $clusterID) {
      enabled {
        value
        source
      }
      capabilities {
        fullNetwork {
          value
          source
        }
        aws {
          value
          source
        }
        github {
          value
          source
        }
        gcp {
          value
          source
        }
        azure {
          value
          source
        }
      }
    }
  }
`);

// Each change's answer is the value the watch then delivers, so none is read here.
const SandboxDefaultsSetMutation = graphql(`
  mutation SandboxDefaultsSet($clusterID: ClusterID, $patch: SandboxSettingsPatch!) {
    sandboxDefaultsSet(clusterID: $clusterID, patch: $patch) {
      enabled {
        value
      }
    }
  }
`);

const SandboxDefaultsClearMutation = graphql(`
  mutation SandboxDefaultsClear($clusterID: ClusterID!, $expected: SandboxDefaultsExpected!) {
    sandboxDefaultsClear(clusterID: $clusterID, expected: $expected) {
      enabled {
        value
      }
    }
  }
`);

export type SandboxDefaults = SandboxDefaultsStateWatchSubscription['sandboxDefaultsStateWatch'];

/** The sandbox a new chat starts with under a scope's defaults: each capability's value, null where the build has none. */
export function startingSandbox({ enabled, capabilities }: SandboxDefaults): SandboxSettings {
  return {
    enabled: enabled.value,
    capabilities: {
      fullNetwork: capabilities.fullNetwork.value,
      aws: capabilities.aws?.value ?? null,
      github: capabilities.github?.value ?? null,
      gcp: capabilities.gcp?.value ?? null,
      azure: capabilities.azure?.value ?? null,
    },
  };
}

// The in-flight key of a scope's change: null for every cluster.
const switchKey = (clusterID: string | null) => `sandbox-default:${clusterID ?? ''}`;

export type SandboxDefaultsRead = {
  /** Undefined until the watch answers, and while there is no cluster; the last answer is held through a reconnect. */
  sandboxDefaults: SandboxDefaults | undefined;
  /** Whether `sandboxDefaults` is current: while it is not, a change made meanwhile is not in it. */
  live: boolean;
  /** Whether the watch is failing. */
  readFailed: boolean;
  retry: () => void;
};

/** The default for `clusterID`'s new chats, or every cluster's with null. */
export function useSandboxDefaults(clusterID: string | null | undefined): SandboxDefaultsRead {
  // Unshared: Settings mounts late into the stream `SandboxDefaultsProvider` holds.
  const { data, phase, error, reopen } = useFoldedSubscription<SandboxDefaultsStateWatchSubscription, SandboxDefaults>(
    {
      query: SandboxDefaultsStateWatchDocument,
      variables: { clusterID: clusterID ?? null },
      pause: clusterID === undefined,
    },
    stateWatchReducer((next) => next.sandboxDefaultsStateWatch),
    { unshared: true },
  );
  const live = phase === 'live';
  const readFailed = !live && error !== undefined;
  return useMemo(() => ({ sandboxDefaults: data, live, readFailed, retry: reopen }), [data, live, readFailed, reopen]);
}

const SandboxDefaultsContext = createContext<SandboxDefaultsRead | null>(null);

/** Holds the default of the window's cluster, so a new chat's composer has it at once. */
export function SandboxDefaultsProvider({ children }: { children: ReactNode }) {
  const { clusterID } = useActiveCluster();
  const value = useSandboxDefaults(clusterID);
  return <SandboxDefaultsContext.Provider value={value}>{children}</SandboxDefaultsContext.Provider>;
}

/** Where a new chat of the window's cluster starts its sandbox. */
export function useActiveClusterSandboxDefaults(): SandboxDefaultsRead {
  const ctx = useContext(SandboxDefaultsContext);
  if (!ctx) {
    throw new Error('useActiveClusterSandboxDefaults must be used inside <SandboxDefaultsProvider>');
  }
  return ctx;
}

export type SandboxDefaultsSwitching = {
  /** Whether a change of this scope's default is in flight. */
  switching: boolean;
  /** Writes each default `patch` names in the scope. */
  set: (patch: SandboxSettingsPatch) => void;
  /**
   * Takes a cluster back to every cluster's value of each default `expected`
   * names, with the value the caller saw. Local-Server refuses a clear that would
   * land elsewhere, since that value decided whether the clear confirmed.
   */
  clear: (expected: SandboxSettingsPatch) => void;
  /** Whether the last clear was refused because every cluster's default changed under it. */
  everyClusterChanged: boolean;
};

/** One scope's default: null for every cluster. */
export function useSandboxDefaultsSwitch(clusterID: string | null): SandboxDefaultsSwitching {
  const [, set] = useMutation(SandboxDefaultsSetMutation);
  const [, clear] = useMutation(SandboxDefaultsClearMutation);
  const { pending, run } = usePendingSwitch(switchKey(clusterID));
  const [everyClusterChanged, setEveryClusterChanged] = useState(false);
  return {
    switching: pending,
    set: (patch) => {
      setEveryClusterChanged(false);
      run(() => set({ clusterID, patch }));
    },
    // Every cluster's default has nothing to go back to.
    clear: (expected) => {
      if (!clusterID) return;
      setEveryClusterChanged(false);
      run(async () => {
        const result = await clear({ clusterID, expected });
        setEveryClusterChanged(result.error?.graphQLErrors[0]?.extensions?.code === 'KUBETAIL_CONFLICT');
      });
    },
    everyClusterChanged,
  };
}

/**
 * Whether a change that can move `clusterID`'s default is in flight, from
 * whichever window drew it: its own, or every cluster's.
 */
export function useSandboxDefaultsChanging(clusterID: string | undefined): boolean {
  return useSwitchingAny(clusterID ? [switchKey(null), switchKey(clusterID)] : [switchKey(null)]);
}
