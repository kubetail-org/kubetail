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

import { describe, expect, it } from 'vitest';

import type { Model } from './models';
import type { ModelProviderCredentialState } from './provider-credentials';
import { isConnector, providersFrom, sourcesOf, statusOf } from './provider-list';

function credential(c: Partial<ModelProviderCredentialState> = {}): ModelProviderCredentialState {
  return {
    id: 'openai',
    label: 'OpenAI',
    keyVariable: 'OPENAI_API_KEY',
    host: null,
    source: 'None',
    hasEnvironmentKey: false,
    hasSavedKey: false,
    failure: null,
    enabled: true,
    ...c,
  };
}

function model(id: string, label: string): Model {
  return {
    provider: { id, label },
    id: `${id}-model`,
    label: 'A model',
    efforts: [],
    defaultEffort: '',
    isDefault: false,
  };
}

describe('isConnector', () => {
  it('is true of a connector’s sign-in alone', () => {
    expect(isConnector('google-connector')).toBe(true);
    expect(isConnector('api-key')).toBe(false);
  });
});

describe('sourcesOf', () => {
  it.each([
    ['a host', credential({ id: 'ollama', keyVariable: null, host: 'http://h' }), ['host']],
    ['a key', credential(), ['environment', 'api-key']],
    ['a key and a connector', credential({ id: 'openrouter' }), ['environment', 'api-key', 'openrouter-connector']],
    ['a connector alone', credential({ id: 'google', keyVariable: null }), ['google-connector']],
    ['nothing', credential({ id: 'other', keyVariable: null }), []],
  ])('offers %s', (_, c, sources) => {
    expect(sourcesOf(c)).toEqual(sources);
  });
});

describe('statusOf', () => {
  it.each([
    [credential({ source: 'Restoring', enabled: false }), 'checking'],
    [credential({ source: 'SavedKey', enabled: false }), 'disabled'],
    [credential({ keyVariable: null, host: 'http://h' }), 'set-up'],
    [credential({ source: 'None' }), 'not-set-up'],
    [credential({ source: 'EnvironmentKey' }), 'set-up'],
  ] as const)('reads %o as %s', (c, status) => {
    expect(statusOf(c)).toBe(status);
  });
});

describe('providersFrom', () => {
  it('lists the reported providers, the placeholders and any other served provider, by name', () => {
    const providers = providersFrom(
      [model('bedrock', 'Amazon Bedrock'), model('fake', 'A fake')],
      [credential({ id: 'xai', label: 'xAI' }), credential()],
    );
    expect(providers.map((p) => [p.id, p.status])).toEqual([
      ['fake', 'set-up'],
      ['bedrock', 'set-up'],
      ['foundry', 'not-set-up'],
      ['openai', 'not-set-up'],
      ['xai', 'not-set-up'],
    ]);
    expect(providers[0].sources).toEqual([]);
    expect(providers.find((p) => p.id === 'openai')?.credential?.label).toBe('OpenAI');
  });
});
