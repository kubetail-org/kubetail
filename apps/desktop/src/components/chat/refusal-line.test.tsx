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
import { render } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import type { Refusal } from '@/lib/chat-outbox';

vi.mock('@/lib/models', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/models')>()),
  useModels: () => ({
    models: [
      {
        provider: { id: 'anthropic', label: 'Anthropic' },
        id: 'claude-opus-5',
        label: 'Opus 5',
        efforts: ['low', 'high'],
        defaultEffort: 'high',
      },
    ],
    snapshotComplete: true,
    live: true,
  }),
}));

const { RefusalLine } = await import('./refusal-line');

const opus = { providerID: 'anthropic', id: 'claude-opus-5' };
const IN_DIALOG = 'To ask on another model, copy the message and send it from the composer.';
const IN_COMPOSER = 'To ask on another model, copy the question below and send it.';
const line = (refusal: Refusal, sentBy?: 'rewind' | 'ask-again', askAgainOffered?: boolean) =>
  render(<RefusalLine refusal={refusal} openChat sentBy={sentBy} askAgainOffered={askAgainOffered} />).container
    .textContent;

describe('RefusalLine', () => {
  // A row's question is asked again on its answer's model alone: another is the composer's.
  it.each<[string, Refusal, string, string]>([
    [
      'a full chat',
      { kind: 'context-full', model: opus },
      'This chat is longer than Opus 5 can read. Pick a model that reads more, or start a new chat.',
      'This chat is longer than Opus 5 can read. REMEDY',
    ],
    [
      'a model that left',
      { kind: 'model-unavailable', model: opus },
      'Opus 5 is not available. Pick another model, then send again.',
      'Opus 5 is not available. REMEDY',
    ],
    [
      'an effort the model dropped',
      { kind: 'effort-unavailable', model: opus, effort: 'max' },
      'Opus 5 does not offer the effort max.',
      'Opus 5 does not offer the effort max. REMEDY',
    ],
    [
      'a model that now needs an effort',
      { kind: 'effort-unavailable', model: opus, effort: '' },
      'Opus 5 now needs an effort.',
      'Opus 5 now needs an effort. REMEDY',
    ],
    [
      'a provider with no models',
      { kind: 'provider-has-no-models', model: opus },
      'Anthropic has no models available right now. Check it in Settings, or pick another model.',
      'Anthropic has no models available right now. Check it in Settings. REMEDY',
    ],
  ])('says how to ask on another model after %s', (_, refusal, draft, again) => {
    expect(line(refusal)).toBe(draft);
    expect(line(refusal, 'rewind')).toBe(again.replace('REMEDY', IN_DIALOG));
    expect(line(refusal, 'ask-again')).toBe(`Ask again was not sent. ${again.replace('REMEDY', IN_COMPOSER)}`);
  });

  // Above a draft, Ask again's line must not read as an instruction to send the draft,
  // nor name an Ask again that would send something else.
  it.each<[Refusal, string]>([
    [{ kind: 'sandbox-changed' }, "This chat's sandbox switch changed. Check it"],
    [{ kind: 'network-changed' }, "This chat's network switch changed. Check it"],
    [{ kind: 'permission-mode-changed' }, "This chat's permission mode changed. Check it"],
    [{ kind: 'cluster-disabled' }, "This chat's cluster is disabled. Enable it"],
  ])('sends %o back to its own button', (refusal, said) => {
    expect(line(refusal)).toBe(`${said}, then send again.`);
    expect(line(refusal, 'rewind')).toBe(`${said}, then send again.`);
    expect(line(refusal, 'ask-again', true)).toBe(`Ask again was not sent. ${said}, then press Ask again.`);
    expect(line(refusal, 'ask-again', false)).toBe(`Ask again was not sent. ${said}.`);
  });

  // The path is the user's pick and the reason Local-Server's: each is drawn as it
  // is, an invisible character spelled out, so a name cannot pass for another.
  it('names a refused attachment and says why, spelling an invisible character', () => {
    const refused = render(
      <RefusalLine
        refusal={{
          kind: 'attachment-refused',
          path: '/home/me/notes\u202etxt.yaml',
          reason: 'This file is never readable in the sandbox.',
        }}
        openChat
      />,
    ).container;
    expect(refused.textContent).toBe(
      '/home/me/notes\\u{202E}txt.yaml cannot be attached: This file is never readable in the sandbox. Remove it, then send again.',
    );
    expect(refused.querySelector('mark')?.textContent).toBe('\\u{202E}');
  });

  it("keeps a refused path's spaces and spells its trailing ones and the newlines at its ends", () => {
    const refused = render(
      <RefusalLine
        refusal={{ kind: 'attachment-refused', path: '\n/srv/a  b \n', reason: 'This folder does not exist.' }}
        openChat
      />,
    ).container;
    expect(refused.textContent).toMatch(/^\\u\{A\}\/srv\/a {2}b\\u\{20\}\\u\{A\} cannot be attached/);
    expect(refused.querySelector('mark')?.parentElement).toHaveClass('break-all', 'whitespace-pre-wrap');
  });

  // A Reload names its question's attachments again, so another one is refused
  // the same: only an Edit sends without them.
  it('points a refused Reload to Edit', () => {
    expect(
      line({ kind: 'attachment-refused', path: '/srv/app', reason: 'This folder does not exist.' }, 'rewind'),
    ).toBe(
      '/srv/app cannot be attached: This folder does not exist. Edit the message instead: an edit sends without its attachments.',
    );
  });

  it('names a model the catalog lacks by its id', () => {
    expect(line({ kind: 'model-unavailable', model: { providerID: 'fake', id: 'fake' } }, 'rewind')).toBe(
      `fake is not available. ${IN_DIALOG}`,
    );
  });
});
