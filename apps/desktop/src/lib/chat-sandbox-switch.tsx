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

// A chat's sandbox switch: the mutation of its record, held in flight by
// `useChatSwitch`. Its value is a patch, so a press of one field while the other's
// set is out joins it. Local-Server reads the record as each command is authorized,
// a running turn's included.
import { useMutation } from 'urql';

import { graphql } from '@/gql';
import { useChatSwitch } from '@/lib/chat-switch';
import { patchSandbox } from '@/lib/sandbox-settings';
import type { SandboxSettings, SandboxSettingsPatch } from '@/lib/sandbox-settings';

const ChatSandboxSetMutation = graphql(`
  mutation ChatSandboxSet($id: ChatID!, $patch: SandboxSettingsPatch!) {
    chatSandboxSet(id: $id, patch: $patch) {
      id
      sandbox {
        enabled
        capabilities {
          fullNetwork
          aws
          github
          gcp
          azure
        }
      }
      revision
    }
  }
`);

export type ChatSandboxSwitching = {
  /** Whether a set of the chat's sandbox is in flight, or committed and not yet watched. */
  switching: boolean;
  /** The chat's sandbox with the presses still out over it; undefined until the watch delivers the chat. */
  sandbox: SandboxSettings | undefined;
  setSandbox: (patch: SandboxSettingsPatch) => void;
};

/** The chat's sandbox switch, given the chat's revision and sandbox as the pane's list watch shows them. */
export function useChatSandboxSwitch(
  chatID: string,
  chat: { revision: number; sandbox: SandboxSettings } | undefined,
): ChatSandboxSwitching {
  const [, set] = useMutation(ChatSandboxSetMutation);
  const { switching, pending, switchTo } = useChatSwitch<SandboxSettingsPatch>(
    `sandbox:${chatID}`,
    chat?.revision,
    async (patch) => (await set({ id: chatID, patch })).data?.chatSandboxSet.revision,
    patchSandbox,
  );
  return { switching, sandbox: chat && patchSandbox(chat.sandbox, pending ?? {}), setSandbox: switchTo };
}
