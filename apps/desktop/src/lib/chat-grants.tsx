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

// A chat's own rules: the ones an approval answered "Allow for this chat" wrote. Their
// removal, which the Context panel's Revoke sends, and the cache context that every
// operation writing one carries.
import { useCallback } from 'react';
import { useMutation } from 'urql';

import { graphql } from '@/gql';

const ChatPermissionRuleRemoveMutation = graphql(`
  mutation ChatPermissionRuleRemove($chatID: ChatID!, $id: String!) {
    chatPermissionRuleRemove(chatID: $chatID, id: $id) {
      id
    }
  }
`);

/**
 * The operation context that ties rules to urql's cache: a mutation that writes a rule
 * carries it, so a cached list of rules (Settings') is asked again. A list holding no rule
 * carries no PermissionRule for the cache to key on, so the type is named.
 */
export const chatGrantsContext = { additionalTypenames: ['PermissionRule'] };

/** Removes one of a chat's rules; a refusal reaches FailedWriteNotice. */
export function useChatRuleRemove(): (chatID: string, id: string) => Promise<unknown> {
  const [, remove] = useMutation(ChatPermissionRuleRemoveMutation);
  return useCallback((chatID, id) => remove({ chatID, id }, chatGrantsContext), [remove]);
}
