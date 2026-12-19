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

// The folders sandboxed commands may read, and read and write: the always
// grants, for every cluster or for one cluster's chats, and a chat's own. What
// no grant opens is folder-boundaries'; what every command reads is
// sandbox-reads'.
// The one reader of the folderGrantsStateWatch state watch and of the
// folderGrant, folderRevoke, chatFolderGrant and chatFolderRevoke mutations.
// The watch sends the whole list again on each change from any window, so
// nothing is asked again.
import { useCallback, useState } from 'react';
import { useMutation, type CombinedError } from 'urql';

import { graphql } from '@/gql';
import type { FolderAccess, FolderGrantsStateWatchSubscription } from '@/gql/graphql';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import { useMutationShowingOwnError } from '@/lib/graphql/use-mutation-showing-own-error';

const FolderGrantsStateWatchDocument = graphql(`
  subscription FolderGrantsStateWatch($chatID: ChatID, $clusterID: ClusterID) {
    folderGrantsStateWatch(chatID: $chatID, clusterID: $clusterID) {
      always {
        id
        path
        access
        refusal
      }
      cluster {
        id
        path
        access
        refusal
      }
      chat {
        id
        path
        access
        refusal
      }
    }
  }
`);

// Each answer is discarded: the watch carries the grants.
const FolderGrantMutation = graphql(`
  mutation FolderGrant($path: String!, $access: FolderAccess!, $clusterID: ClusterID) {
    folderGrant(path: $path, access: $access, clusterID: $clusterID) {
      id
    }
  }
`);

const FolderRevokeMutation = graphql(`
  mutation FolderRevoke($id: String!, $clusterID: ClusterID) {
    folderRevoke(id: $id, clusterID: $clusterID)
  }
`);

const ChatFolderGrantMutation = graphql(`
  mutation ChatFolderGrant($chatID: ChatID!, $path: String!, $access: FolderAccess!) {
    chatFolderGrant(chatID: $chatID, path: $path, access: $access) {
      id
    }
  }
`);

const ChatFolderRevokeMutation = graphql(`
  mutation ChatFolderRevoke($chatID: ChatID!, $id: String!) {
    chatFolderRevoke(chatID: $chatID, id: $id)
  }
`);

export type FolderGrants = FolderGrantsStateWatchSubscription['folderGrantsStateWatch'];
export type FolderGrant = FolderGrants['always'][number];

// A state watch: the last frame is the whole state.
const lastGrants = stateWatchReducer((data: FolderGrantsStateWatchSubscription) => data.folderGrantsStateWatch);

/**
 * Every cluster's grants, with `clusterID` the cluster's, and with `chatID` the chat's; undefined
 * until Local-Server has answered. `live` says they are current: a held row may name a grant since
 * removed, and a change of access by its path would grant it again.
 */
export function useFolderGrantsStateWatch(
  chatID?: string,
  clusterID?: string,
): { grants: FolderGrants | undefined; live: boolean } {
  // Unshared: a list mounting beside one already open would otherwise wait
  // for the next change.
  const { data, phase } = useFoldedSubscription(
    { query: FolderGrantsStateWatchDocument, variables: { chatID: chatID ?? null, clusterID: clusterID ?? null } },
    lastGrants,
    { unshared: true },
  );
  return { grants: data, live: phase === 'live' };
}

/** A refused grant: Local-Server's reason, and the folder to grant instead when it names one (a link's target, or the disk's spelling). */
export type GrantRefusal = { message: string; target: string | null };

function refusalOf(error: CombinedError): GrantRefusal {
  const first = error.graphQLErrors[0];
  const target = first?.extensions?.target;
  return { message: first?.message ?? error.message, target: typeof target === 'string' ? target : null };
}

export type FolderGrantMutations = {
  granting: boolean;
  /** The ids whose Remove is in flight. */
  revoking: ReadonlySet<string>;
  /** The last refused grant, until the next one starts. */
  grantError: GrantRefusal | null;
  /** The last refused Remove's message, until the next one starts or the hook's scope changes. */
  revokeError: string | null;
  /** Grants path: to the chat when `forChat`, else always, for the hook's cluster or every cluster. Resolves whether Local-Server took it. */
  grant: (path: string, access: FolderAccess, forChat: boolean) => Promise<boolean>;
  /** Revokes the grant id: the chat's when `forChat`, else an always one of the hook's cluster or every cluster. */
  revoke: (id: string, forChat: boolean) => Promise<void>;
};

// A chat's grant with no chat is refused here: sent to the always mutation, it
// would reach every chat.
const NO_CHAT = 'This grant needs a chat.';

/**
 * Grants and revokes folders for `chatID`, or always: for `clusterID`'s chats, or with none for every cluster's.
 * Opens no watch: the grants arrive on `useFolderGrantsStateWatch`.
 */
export function useFolderGrantMutations(chatID?: string, clusterID?: string): FolderGrantMutations {
  const chat = chatID ?? null;
  const cluster = clusterID ?? null;
  const [, grantMutation] = useMutation(FolderGrantMutation);
  const [, revokeMutation] = useMutationShowingOwnError(FolderRevokeMutation);
  const [, chatGrantMutation] = useMutationShowingOwnError(ChatFolderGrantMutation);
  const [, chatRevokeMutation] = useMutationShowingOwnError(ChatFolderRevokeMutation);
  const [granting, setGranting] = useState(false);
  const [revoking, setRevoking] = useState<ReadonlySet<string>>(new Set());
  const [grantError, setGrantError] = useState<GrantRefusal | null>(null);
  // Each scope's last refused Remove, so a removal that lands after a switch
  // neither shows nor clears another scope's.
  const [revokeRefusals, setRevokeRefusals] = useState<ReadonlyMap<string, string>>(new Map());
  const scope = JSON.stringify([chat, cluster]);
  const revokeError = revokeRefusals.get(scope) ?? null;
  const setRevokeRefusal = useCallback((place: string, message: string | null) => {
    setRevokeRefusals((prev) => {
      const next = new Map(prev);
      if (message === null) next.delete(place);
      else next.set(place, message);
      return next;
    });
  }, []);

  const grant = useCallback(
    async (path: string, access: FolderAccess, forChat: boolean) => {
      // null: a chat's grant with no chat.
      const grantee = forChat ? chat : undefined;
      if (grantee === null) {
        setGrantError({ message: NO_CHAT, target: null });
        return false;
      }
      setGranting(true);
      setGrantError(null);
      const { error } =
        grantee === undefined
          ? await grantMutation({ path, access, clusterID: cluster })
          : await chatGrantMutation({ chatID: grantee, path, access });
      setGranting(false);
      if (error) setGrantError(refusalOf(error));
      return !error;
    },
    [grantMutation, chatGrantMutation, chat, cluster],
  );

  const revoke = useCallback(
    async (id: string, forChat: boolean) => {
      // null: a chat's grant with no chat.
      const grantee = forChat ? chat : undefined;
      if (grantee === null) {
        setRevokeRefusal(scope, NO_CHAT);
        return;
      }
      // Removes of different grants overlap, so each settles its own id.
      setRevoking((prev) => new Set(prev).add(id));
      setRevokeRefusal(scope, null);
      const { error } =
        grantee === undefined
          ? await revokeMutation({ id, clusterID: cluster })
          : await chatRevokeMutation({ chatID: grantee, id });
      setRevoking((prev) => {
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
      // A success leaves the error alone: it may be an overlapping removal's.
      if (error) setRevokeRefusal(scope, refusalOf(error).message);
    },
    [revokeMutation, chatRevokeMutation, chat, cluster, scope, setRevokeRefusal],
  );

  return { granting, revoking, grantError, revokeError, grant, revoke };
}
