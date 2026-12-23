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

// The cloud platforms' switches in Settings, read-only: whether sandboxed commands
// may reach each one as the user. Off caps every run, whatever its capability says.
import { graphql } from '@/gql';
import type { SandboxCloudAccessStateWatchSubscription } from '@/gql/graphql';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';

const SandboxCloudAccessStateWatchDocument = graphql(`
  subscription SandboxCloudAccessStateWatch {
    sandboxCloudAccessStateWatch {
      target
      enabled
    }
  }
`);

export type CloudAccess = SandboxCloudAccessStateWatchSubscription['sandboxCloudAccessStateWatch'][number];

export type SandboxCloudAccess = {
  /** Each platform the build has, on or off, in Local-Server's order; undefined while the watch is not live, or when it cannot read them. */
  platforms: CloudAccess[] | undefined;
  /** Whether Local-Server could not read the switches. */
  readFailed: boolean;
};

export function useSandboxCloudAccess(): SandboxCloudAccess {
  const { data, error, phase } = useFoldedSubscription(
    { query: SandboxCloudAccessStateWatchDocument },
    // Not held through a reconnect: a stale switch would offer a platform turned off meanwhile.
    stateWatchReducer((next) => next.sandboxCloudAccessStateWatch, { hold: false }),
    { unshared: true },
  );
  // A lost connection is not a failed read: the replay answers.
  const readFailed = (error?.graphQLErrors.length ?? 0) > 0;
  // The fold keeps its value from a drop to the reconnect's open, so the phase is asked too.
  return { platforms: phase === 'live' && !readFailed ? data : undefined, readFailed };
}
