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
import { VisibleText } from '@/components/primitives/visible-text';
import type { Refusal } from '@/lib/chat-outbox';
import { modelOf, NO_MODELS_TEXT, providersOf, useModels } from '@/lib/models';
import type { ModelRef } from '@/lib/models';

// What a refused send says, drawn where it was sent: the composer, or the dialog of
// a Reload or Edit. A model or provider is named by its catalog label while the
// catalog has it, else by its id, through VisibleText: the catalog is a provider's.
// What was sent stays, so each line says what to change. A new chat's cluster is
// the window's, so it is this one.
type RefusalLineProps = {
  refusal: Refusal;
  openChat: boolean;
  /**
   * Drawn by a Reload or Edit, which always asks on the model its answer ran on:
   * another model is the composer's, and closing the dialog drops an edit.
   */
  rewind?: boolean;
};

const REWIND_ON_ANOTHER = 'To ask on another model, copy the message and send it from the composer.';

export function RefusalLine({ refusal, openChat, rewind = false }: RefusalLineProps) {
  const { models } = useModels();
  const modelName = (ref: ModelRef) => <VisibleText text={modelOf(models, ref)?.label ?? ref.id} />;
  const cluster = openChat ? "This chat's cluster" : 'This cluster';
  switch (refusal.kind) {
    case 'context-full':
      return (
        <>
          This chat is longer than {modelName(refusal.model)} can read.{' '}
          {rewind ? REWIND_ON_ANOTHER : 'Pick a model that reads more, or start a new chat.'}
        </>
      );
    case 'model-unavailable':
      return (
        <>
          {modelName(refusal.model)} is not available.{' '}
          {rewind ? REWIND_ON_ANOTHER : 'Pick another model, then send again.'}
        </>
      );
    // In the composer the line says what the server refused and no more: the
    // picker offers Reset effort or the effort menu when the catalog it holds has them.
    case 'effort-unavailable':
      return (
        <>
          {refusal.effort === '' ? (
            <>{modelName(refusal.model)} now needs an effort.</>
          ) : (
            <>
              {modelName(refusal.model)} does not offer the effort <VisibleText text={refusal.effort} />.
            </>
          )}
          {rewind && <> {REWIND_ON_ANOTHER}</>}
        </>
      );
    case 'provider-has-no-models': {
      const provider = providersOf(models).find((p) => p.id === refusal.model.providerID);
      return (
        <>
          <VisibleText text={provider?.label ?? refusal.model.providerID} /> has no models available right now. Check it
          in Settings{rewind ? `. ${REWIND_ON_ANOTHER}` : ', or pick another model.'}
        </>
      );
    }
    case 'sandbox-changed':
      return openChat
        ? "This chat's sandbox switch changed. Check it, then send again."
        : 'The sandbox default for new chats changed. Check it, then send again.';
    case 'network-changed':
      return "This chat's network switch changed. Check it, then send again.";
    case 'permission-mode-changed':
      return "This chat's permission mode changed. Check it, then send again.";
    case 'cluster-disabled':
      return `${cluster} is disabled. Enable it, then send again.`;
    case 'cluster-not-in-kubeconfig':
      return `${cluster} isn't in your kubeconfig.`;
    case 'no-model':
      return NO_MODELS_TEXT;
  }
}
