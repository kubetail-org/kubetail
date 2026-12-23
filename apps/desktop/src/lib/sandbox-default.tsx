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
import { useState } from 'react';
import { useMutation } from 'urql';

import { graphql } from '@/gql';
import type { SandboxDefaultStateWatchSubscription } from '@/gql/graphql';
import { usePendingSwitch, useSwitchingAny } from '@/lib/chat-switch';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import type { SandboxSettings, SandboxSettingsPatch } from '@/lib/sandbox-settings';

const SandboxDefaultStateWatchDocument = graphql(`
  subscription SandboxDefaultStateWatch($clusterID: ClusterID) {
    sandboxDefaultStateWatch(clusterID: $clusterID) {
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
const SandboxDefaultSetMutation = graphql(`
  mutation SandboxDefaultSet($clusterID: ClusterID, $patch: SandboxSettingsPatch!) {
    sandboxDefaultSet(clusterID: $clusterID, patch: $patch) {
      enabled {
        value
      }
    }
  }
`);

const SandboxDefaultClearMutation = graphql(`
  mutation SandboxDefaultClear($clusterID: ClusterID!, $expected: SandboxDefaultExpected!) {
    sandboxDefaultClear(clusterID: $clusterID, expected: $expected) {
      enabled {
        value
      }
    }
  }
`);

export type SandboxDefault = SandboxDefaultStateWatchSubscription['sandboxDefaultStateWatch'];

/** The sandbox a new chat starts with under a scope's defaults: each capability's value, null where the build has none. */
export function startingSandbox({ enabled, capabilities }: SandboxDefault): SandboxSettings {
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

export type SandboxDefaultRead = {
  /** Undefined until the watch answers, through a reconnect's replay, and while there is no cluster. */
  sandboxDefault: SandboxDefault | undefined;
  /** Whether the watch failed with no default in hand. */
  readFailed: boolean;
  retry: () => void;
};

/** The default for `clusterID`'s new chats, or every cluster's with null. */
export function useSandboxDefault(clusterID: string | null | undefined): SandboxDefaultRead {
  // Unshared: the composer and Settings each mount late into the other's stream.
  const { data, phase, reopen } = useFoldedSubscription<SandboxDefaultStateWatchSubscription, SandboxDefault>(
    {
      query: SandboxDefaultStateWatchDocument,
      variables: { clusterID: clusterID ?? null },
      pause: clusterID === undefined,
    },
    // Not held through a reconnect: a new chat's Send waits for the default as it is,
    // since Local-Server refuses a create that names one changed during the outage.
    stateWatchReducer((next) => next.sandboxDefaultStateWatch, { hold: false }),
    { unshared: true },
  );
  return { sandboxDefault: data, readFailed: phase === 'failed', retry: reopen };
}

export type SandboxDefaultSwitching = {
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
export function useSandboxDefaultSwitch(clusterID: string | null): SandboxDefaultSwitching {
  const [, set] = useMutation(SandboxDefaultSetMutation);
  const [, clear] = useMutation(SandboxDefaultClearMutation);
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
export function useSandboxDefaultChanging(clusterID: string | undefined): boolean {
  return useSwitchingAny(clusterID ? [switchKey(null), switchKey(clusterID)] : [switchKey(null)]);
}
