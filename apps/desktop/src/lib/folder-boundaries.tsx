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

/** Each list is null when Local-Server could not read the sandbox's folders in time: unknown, not empty. */
export type FolderBoundaries = FolderBoundariesStateWatchSubscription['folderBoundariesStateWatch'];

// A state watch: the last frame is the whole state. Not held through a reconnect: a
// grant waits for the wide warning as it is, since a restarted Local-Server may
// resolve the wide folders differently.
const lastBoundaries = stateWatchReducer(
  (data: FolderBoundariesStateWatchSubscription) => data.folderBoundariesStateWatch,
  { hold: false },
);

/** The folder boundaries; undefined until Local-Server has answered, and from a drop until its replay lands. */
export function useFolderBoundariesStateWatch(): FolderBoundaries | undefined {
  // Unshared: the grant form mounts beside the Settings list already open,
  // and would otherwise wait for the next change.
  const { data, phase } = useFoldedSubscription({ query: FolderBoundariesStateWatchDocument }, lastBoundaries, {
    unshared: true,
  });
  // A drop keeps the connection's generation until the next open, so `hold: false` alone
  // still shows the dropped connection's boundaries meanwhile.
  return phase === 'live' ? data : undefined;
}
