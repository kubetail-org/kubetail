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
   * A question asked again from a row, by a Reload or Edit's dialog or by Ask
   * again, on the model its answer ran on: another model is the composer's. Ask
   * again's line sits above a draft it did not send, so it says what failed and
   * names Ask again, not Send.
   */
  sentBy?: 'rewind' | 'ask-again';
  /** Whether the Ask again drawn now would send what was refused, so the line can name it. */
  askAgainOffered?: boolean;
};

const ON_ANOTHER = {
  rewind: 'To ask on another model, copy the message and send it from the composer.',
  'ask-again': 'To ask on another model, copy the question below and send it.',
};

export function RefusalLine(props: RefusalLineProps) {
  return props.sentBy === 'ask-again' ? (
    <>
      Ask again was not sent. <Line {...props} />
    </>
  ) : (
    <Line {...props} />
  );
}

function Line({ refusal, openChat, sentBy, askAgainOffered = false }: RefusalLineProps) {
  const { models } = useModels();
  const modelName = (ref: ModelRef) => <VisibleText text={modelOf(models, ref)?.label ?? ref.id} />;
  const onAnother = sentBy && ON_ANOTHER[sentBy];
  let again = ', then send again.';
  if (sentBy === 'ask-again') again = askAgainOffered ? ', then press Ask again.' : '.';
  const cluster = openChat ? "This chat's cluster" : 'This cluster';
  switch (refusal.kind) {
    case 'context-full':
      return (
        <>
          This chat is longer than {modelName(refusal.model)} can read.{' '}
          {onAnother || 'Pick a model that reads more, or start a new chat.'}
        </>
      );
    case 'model-unavailable':
      return (
        <>
          {modelName(refusal.model)} is not available. {onAnother || 'Pick another model, then send again.'}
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
          {onAnother && <> {onAnother}</>}
        </>
      );
    case 'provider-has-no-models': {
      const provider = providersOf(models).find((p) => p.id === refusal.model.providerID);
      return (
        <>
          <VisibleText text={provider?.label ?? refusal.model.providerID} /> has no models available right now. Check it
          in Settings{onAnother ? `. ${onAnother}` : ', or pick another model.'}
        </>
      );
    }
    case 'sandbox-changed':
      return openChat
        ? `This chat's sandbox switch changed. Check it${again}`
        : `The sandbox default for new chats changed. Check it${again}`;
    case 'network-changed':
      return `This chat's network switch changed. Check it${again}`;
    case 'permission-mode-changed':
      return `This chat's permission mode changed. Check it${again}`;
    case 'cluster-disabled':
      return `${cluster} is disabled. Enable it${again}`;
    case 'cluster-not-in-kubeconfig':
      return `${cluster} isn't in your kubeconfig.`;
    // The path is the user's pick and the reason Local-Server's words: both go
    // through VisibleText. The path is drawn as its chip draws it: its spaces
    // kept, its trailing ones and the newlines at its ends spelled, and a long
    // one wrapped anywhere, since two paths can differ only there.
    // From a row only a Reload attaches, and another names the same path: an Edit
    // sends none.
    case 'attachment-refused':
      return (
        <>
          <span className="break-all whitespace-pre-wrap">
            <VisibleText text={refusal.path} trailing="edges" />
          </span>{' '}
          cannot be attached: <VisibleText text={refusal.reason} />{' '}
          {sentBy === 'rewind'
            ? 'Edit the message instead: an edit sends without its attachments.'
            : `Remove it${again}`}
        </>
      );
    case 'no-model':
      return NO_MODELS_TEXT;
  }
}
