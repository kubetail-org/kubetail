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

// A chat's model: its mutation, held in flight by `useChatSwitch`. A send names
// the model its composer draws, so Send waits for a pick to reach the watch, and
// a notice turn runs on the chat's model, so picking one sends the chat's history
// to its provider without a send.
import { useMutation } from 'urql';

import { graphql } from '@/gql';
import { useChatSwitch } from '@/lib/chat-switch';
import type { ModelPick } from '@/lib/models';

const ChatModelSetMutation = graphql(`
  mutation ChatModelSet($chatID: ChatID!, $providerID: String!, $modelID: String!, $effort: String!) {
    chatModelSet(chatID: $chatID, providerID: $providerID, modelID: $modelID, effort: $effort) {
      id
      model {
        providerID
        modelID
        effort
      }
      revision
    }
  }
`);

export type ChatModelSwitching = {
  /** Whether a set of the chat's model is in flight, or committed and not yet watched. */
  switching: boolean;
  /** The newest pick while a set is out, else the chat's model; undefined until the watch delivers the chat. */
  model: ModelPick | undefined;
  setModel: (pick: ModelPick) => void;
};

/** `Chat.model` as the list watch has it. */
type ChatModel = { providerID: string; modelID: string; effort: string };

const pickOf = (model: ChatModel): ModelPick => ({
  model: { providerID: model.providerID, id: model.modelID },
  effort: model.effort,
});

/** The chat's model switch, given the chat's revision and model as the pane's list watch shows them. */
export function useChatModelSwitch(
  chatID: string,
  chat: { revision: number; model: ChatModel } | undefined,
): ChatModelSwitching {
  const [, set] = useMutation(ChatModelSetMutation);
  const { switching, pending, switchTo } = useChatSwitch<ModelPick>(
    `model:${chatID}`,
    chat?.revision,
    async (pick) =>
      (
        await set({
          chatID,
          providerID: pick.model.providerID,
          modelID: pick.model.id,
          effort: pick.effort,
        })
      ).data?.chatModelSet.revision,
  );
  // A failed set ends the wait, and the committed model is drawn again.
  const model = pending ?? (chat && pickOf(chat.model));
  return { switching, model, setModel: switchTo };
}
