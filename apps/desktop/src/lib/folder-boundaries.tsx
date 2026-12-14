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

// What no folder grant opens, and the folders a read grant of which draws the
// wide warning. The one reader of folderBoundariesStateWatch. The lists change only
// when the login shell's PATH is read or saved, or a read that ran out of time
// ends, never on a grant.
import { graphql } from '@/gql';
import type { FolderBoundariesStateWatchSubscription } from '@/gql/graphql';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';

const FolderBoundariesStateWatchDocument = graphql(`
  subscription FolderBoundariesStateWatch {
    folderBoundariesStateWatch {
      never
      closed
      wide
    }
  }
`);

/** Each list is null when the Local Server could not read the sandbox's folders in time: unknown, not empty. */
export type FolderBoundaries = FolderBoundariesStateWatchSubscription['folderBoundariesStateWatch'];

// A state watch: the last frame is the whole state.
const lastBoundaries = stateWatchReducer(
  (data: FolderBoundariesStateWatchSubscription) => data.folderBoundariesStateWatch,
);

/** The folder boundaries; undefined until the Local Server has answered. */
export function useFolderBoundariesStateWatch(): FolderBoundaries | undefined {
  // Unshared: the grant form mounts beside the Settings list already open,
  // and would otherwise wait for the next change.
  return useFoldedSubscription({ query: FolderBoundariesStateWatchDocument }, lastBoundaries, { unshared: true }).data;
}
