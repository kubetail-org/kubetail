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
const ANOTHER = 'To ask on another model, copy the message and send it from the composer.';
const line = (refusal: Refusal, rewind?: boolean) =>
  render(<RefusalLine refusal={refusal} openChat rewind={rewind} />).container.textContent;

describe('RefusalLine', () => {
  // A Reload or Edit asks on its answer's model alone: another is the composer's.
  it.each<[string, Refusal, string, string]>([
    [
      'a full chat',
      { kind: 'context-full', model: opus },
      'This chat is longer than Opus 5 can read. Pick a model that reads more, or start a new chat.',
      `This chat is longer than Opus 5 can read. ${ANOTHER}`,
    ],
    [
      'a model that left',
      { kind: 'model-unavailable', model: opus },
      'Opus 5 is not available. Pick another model, then send again.',
      `Opus 5 is not available. ${ANOTHER}`,
    ],
    [
      'an effort the model dropped',
      { kind: 'effort-unavailable', model: opus, effort: 'max' },
      'Opus 5 does not offer the effort max.',
      `Opus 5 does not offer the effort max. ${ANOTHER}`,
    ],
    [
      'a model that now needs an effort',
      { kind: 'effort-unavailable', model: opus, effort: '' },
      'Opus 5 now needs an effort.',
      `Opus 5 now needs an effort. ${ANOTHER}`,
    ],
    [
      'a provider with no models',
      { kind: 'provider-has-no-models', model: opus },
      'Anthropic has no models available right now. Check it in Settings, or pick another model.',
      `Anthropic has no models available right now. Check it in Settings. ${ANOTHER}`,
    ],
  ])('says how to ask on another model after %s', (_, refusal, composer, rewind) => {
    expect(line(refusal)).toBe(composer);
    expect(line(refusal, true)).toBe(rewind);
  });

  it('names a model the catalog lacks by its id', () => {
    expect(line({ kind: 'model-unavailable', model: { providerID: 'fake', id: 'fake' } }, true)).toBe(
      `fake is not available. ${ANOTHER}`,
    );
  });
});
