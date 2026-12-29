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

// The allow rules a chat's actions used, per platform, and their revoke. A rule is
// live for every run (rules are read at each decision), so a revoke reaches the next
// action of every turn running now. A refused revoke reaches FailedWriteNotice.
import { useCallback, useRef } from 'react';

import { graphql } from '@/gql';
import type { ChatPermissionsStateWatchSubscription } from '@/gql/graphql';
import { useChatRuleRemove } from '@/lib/chat-grants';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import { useAlwaysRuleRemove } from '@/lib/permission-settings';

const ChatPermissionsStateWatchDocument = graphql(`
  subscription ChatPermissionsStateWatch($chatID: ChatID!) {
    chatPermissionsStateWatch(chatID: $chatID) {
      target
      applicable
      unused
      used {
        rule {
          id
          effect
          accessLevel
          principal
          target
          scope
          service
          operation
          resource
        }
        place
        uses
        label
      }
    }
  }
`);

export type ChatPermissionTarget = ChatPermissionsStateWatchSubscription['chatPermissionsStateWatch'][number];

export type ChatPermissionRuleUse = ChatPermissionTarget['used'][number];

export type ChatPermissions = {
  /** One entry per platform, in Local-Server's order; undefined until it answers. */
  targets: ChatPermissionTarget[] | undefined;
  phase: SubscriptionPhase;
  /**
   * Removes the rule from where it lives: the chat's own, or every chat's. An always
   * rule goes only while it is still the rule passed, as the user was shown it.
   */
  revoke: (use: ChatPermissionRuleUse) => Promise<void>;
};

/** The rules `chatID`'s actions used. A chat not yet started watches nothing. */
export function useChatPermissions(chatID: string | undefined): ChatPermissions {
  const { data, phase } = useFoldedSubscription(
    { query: ChatPermissionsStateWatchDocument, variables: { chatID: chatID ?? '' }, pause: chatID === undefined },
    stateWatchReducer((next: ChatPermissionsStateWatchSubscription) => next.chatPermissionsStateWatch),
    // The panel remounts on each chat it opens; a shared stream would hand it no snapshot.
    { unshared: true },
  );
  const removeChatRule = useChatRuleRemove();
  const removeAlwaysRule = useAlwaysRuleRemove();

  // The rules whose revoke is in flight: a row stays until the watch drops it, and a
  // second press on it would remove a rule already gone.
  const revoking = useRef(new Set<string>());

  const revoke = useCallback(
    async ({ rule, place }: ChatPermissionRuleUse) => {
      const { id } = rule;
      if (revoking.current.has(id)) return;
      revoking.current.add(id);
      try {
        // A chat lists a rule of its own only once it exists.
        if (place === 'Chat') await removeChatRule(chatID!, id);
        else await removeAlwaysRule(rule);
      } finally {
        revoking.current.delete(id);
      }
    },
    [chatID, removeAlwaysRule, removeChatRule],
  );

  return { targets: data, phase, revoke };
}
