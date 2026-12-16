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

// A chat's own permission mode: its mutation, held in flight by `useChatSwitch`.
// The Local Server decides the chat's actions under the stricter of this and the
// cluster's account's mode, so a set can only tighten what the account allows.
import { useMutation } from 'urql';

import { graphql } from '@/gql';
import type { PermissionMode } from '@/gql/graphql';
import { useChatSwitch } from '@/lib/chat-switch';

const ChatPermissionModeSetMutation = graphql(`
  mutation ChatPermissionModeSet($chatID: ChatID!, $mode: PermissionMode) {
    chatPermissionModeSet(chatID: $chatID, mode: $mode) {
      id
      permissionMode
    }
  }
`);

export type PermissionModeSwitching = {
  /** Whether a set of the chat's mode is in flight, or committed and not yet watched. */
  switching: boolean;
  setPermissionMode: (mode: PermissionMode) => void;
};

/**
 * The chat's permission mode, given the one the pane's list watch shows: null
 * while the chat follows its cluster.
 */
export function usePermissionModeSwitch(
  chatID: string,
  watched: PermissionMode | null | undefined,
): PermissionModeSwitching {
  const [, set] = useMutation(ChatPermissionModeSetMutation);
  const { switching, switchTo } = useChatSwitch<PermissionMode>(
    `permission-mode:${chatID}`,
    watched,
    async (mode) => (await set({ chatID, mode })).data?.chatPermissionModeSet.permissionMode ?? undefined,
  );
  return { switching, setPermissionMode: switchTo };
}
