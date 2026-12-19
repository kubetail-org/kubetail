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

// One scope's custom instructions, the user's standing instructions to every chat
// there, and the user's save. The one reader of the query and the mutation.
// Every write that changes them, the save here and the clear in
// `memory-writes.ts`, carries `customInstructionsContext`, so the query is asked
// again; another window can change them, so it is also asked again on focus.
import { useCallback, useEffect } from 'react';
import { useQuery } from 'urql';

import { graphql } from '@/gql';
import { useMutationShowingOwnError } from '@/lib/graphql/use-mutation-showing-own-error';

const CustomInstructionsGetDocument = graphql(`
  query CustomInstructionsGet($clusterID: ClusterID) {
    customInstructionsGet(clusterID: $clusterID)
  }
`);

const CustomInstructionsSetMutation = graphql(`
  mutation CustomInstructionsSet($clusterID: ClusterID, $text: String!) {
    customInstructionsSet(clusterID: $clusterID, text: $text)
  }
`);

// Why a save was refused, by the code Local-Server sent.
const REFUSALS: Record<string, string> = {
  KUBETAIL_RECORD_NOT_FOUND: 'This cluster is gone.',
  KUBETAIL_MEMORY_SECRET: 'This looks like a credential. Custom instructions never keep one.',
  KUBETAIL_VALIDATION_ERROR: 'These instructions are too long. Shorten them.',
};

/**
 * Names a type for urql's cache to key the instructions on, since the String
 * the query answers carries none. The query and every write that changes them
 * carry it, so a write asks the query again.
 */
export const customInstructionsContext = { additionalTypenames: ['CustomInstructions'] };

export type CustomInstructions = {
  /** What the scope holds; undefined until Local-Server has answered for this scope. */
  text: string | undefined;
  /** The instructions could not be read. */
  loadFailed: boolean;
  /** Stores text, empty clearing them; resolves to why Local-Server refused, or null once stored. */
  save: (text: string) => Promise<string | null>;
};

/** The instructions of one cluster's chats, or with null every cluster's. */
export function useCustomInstructions(clusterID: string | null): CustomInstructions {
  const [{ data, error, operation }, reexecute] = useQuery({
    query: CustomInstructionsGetDocument,
    variables: { clusterID },
    context: customInstructionsContext,
    requestPolicy: 'cache-and-network',
  });
  const [, setMutation] = useMutationShowingOwnError(CustomInstructionsSetMutation);
  // urql keeps the last scope's answer while it asks for the next.
  const answered = (operation?.variables.clusterID ?? null) === clusterID;

  const askAgain = useCallback(() => reexecute({ requestPolicy: 'network-only' }), [reexecute]);
  useEffect(() => {
    window.addEventListener('focus', askAgain);
    return () => window.removeEventListener('focus', askAgain);
  }, [askAgain]);

  const save = useCallback(
    async (text: string) => {
      const result = await setMutation({ clusterID, text }, customInstructionsContext);
      if (!result.error) return null;
      const code = result.error.graphQLErrors[0]?.extensions?.code;
      return REFUSALS[String(code)] ?? 'The instructions could not be saved.';
    },
    [clusterID, setMutation],
  );

  return {
    text: answered ? data?.customInstructionsGet : undefined,
    loadFailed: answered && !!error,
    save,
  };
}
