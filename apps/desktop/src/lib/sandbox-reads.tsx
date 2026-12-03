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

// What every sandboxed command reads, in the groups Settings draws. The one
// reader of sandboxReadsStateWatch. The sidecar reads it from the disk afresh,
// so a stalled mount fails this watch alone and never hides the grants.
import { graphql } from '@/gql';
import type { SandboxReadsStateWatchSubscription } from '@/gql/graphql';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';

const SandboxReadsStateWatchDocument = graphql(`
  subscription SandboxReadsStateWatch {
    sandboxReadsStateWatch {
      system
      toolchains {
        name
        folders
        read
      }
      shell
      startup
      startupSuggestions
    }
  }
`);

export type SandboxReads = SandboxReadsStateWatchSubscription['sandboxReadsStateWatch'];

// A state watch: the last frame is the whole state.
const lastReads = stateWatchReducer((data: SandboxReadsStateWatchSubscription) => data.sandboxReadsStateWatch);

/** What every command reads; undefined until the sidecar has answered, and while the watch reconnects. */
export function useSandboxReads(): SandboxReads | undefined {
  return useFoldedSubscription({ query: SandboxReadsStateWatchDocument }, lastReads).data;
}
