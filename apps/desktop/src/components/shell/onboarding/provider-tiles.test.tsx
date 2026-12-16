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

import { render, screen, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Catalog, Model } from '@/lib/models';
import type { ModelProviderCredentialState, ProviderCredentials } from '@/lib/provider-credentials';

const { catalog, keys } = vi.hoisted(() => ({
  catalog: { current: undefined as unknown as Catalog },
  keys: { current: undefined as unknown as ProviderCredentials },
}));
vi.mock('@/lib/models', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/models')>()),
  useModels: () => catalog.current,
}));
vi.mock('@/lib/provider-credentials', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/provider-credentials')>()),
  useProviderCredentials: () => keys.current,
}));

const { ProviderTiles } = await import('./provider-tiles');

function model(providerID: string): Model {
  return {
    provider: { id: providerID, label: providerID },
    id: `${providerID}-model`,
    label: 'A model',
    efforts: [],
    defaultEffort: '',
  };
}

function serve(providerIDs: string[], snapshotComplete = true) {
  catalog.current = { models: providerIDs.map(model), snapshotComplete };
}

function credentials(sources: Record<string, ModelProviderCredentialState['source']> = {}, snapshotComplete = true) {
  keys.current = {
    snapshotComplete,
    credentials: Object.entries(sources).map(([id, source]) => ({
      id,
      label: id,
      keyVariable: null,
      host: null,
      source,
      hasEnvironmentKey: false,
      hasSavedKey: false,
      failure: null,
      enabled: true,
    })),
    saveKey: vi.fn(),
    deleteKey: vi.fn(),
    setEnabled: vi.fn(),
  };
}

const tile = (name: string) => screen.getByText(name).closest('button')!;

beforeEach(() => {
  serve([]);
  credentials();
});

describe('ProviderTiles', () => {
  it('draws the six tiles, each saying how it connects', () => {
    render(<ProviderTiles />);
    const tiles = within(screen.getByTestId('provider-tiles')).getAllByRole('button');
    expect(tiles.map((t) => t.textContent)).toEqual([
      'ChatGPTSign in',
      'AnthropicAPI key',
      'GoogleSign in or API key',
      'OpenRouterSign in or API key',
      'OllamaRuns on your machine',
      'All providersOpenAI, Bedrock and 8 more',
    ]);
    for (const t of tiles) {
      expect(t).toBeEnabled();
      expect(t).toHaveClass('border-input');
      expect(t).not.toHaveClass('border-primary');
    }
  });

  it('holds each tile until the watches that can change it answer, keeping its cell', () => {
    const drawn = () =>
      within(screen.getByTestId('provider-tiles'))
        .queryAllByRole('button')
        .map((t) => t.textContent);
    serve([], false);
    const { rerender } = render(<ProviderTiles />);
    const grid = screen.getByTestId('provider-tiles');
    expect(grid).toHaveClass('h-40.5', 'grid-rows-2');
    // *All providers* reads no watch.
    expect(drawn()).toEqual(['All providersOpenAI, Bedrock and 8 more']);
    expect(within(grid).getAllByTestId('provider-tile-pending')).toHaveLength(5);

    // Ollama takes no credential, so the catalog alone settles it.
    serve([]);
    credentials({}, false);
    rerender(<ProviderTiles />);
    expect(drawn()).toEqual(['OllamaRuns on your machine', 'All providersOpenAI, Bedrock and 8 more']);
    expect(grid.children[0]).toHaveAttribute('data-testid', 'provider-tile-pending');

    credentials();
    rerender(<ProviderTiles />);
    expect(drawn()).toHaveLength(6);
  });

  it.each([
    ['ChatGPT', 'chatgpt'],
    ['Anthropic', 'anthropic'],
    ['Google', 'google'],
    ['Google', 'gemini'],
    ['OpenRouter', 'openrouter'],
    ['Ollama', 'ollama'],
  ])('marks %s connected while the catalog serves %s', (name, providerID) => {
    serve([providerID]);
    render(<ProviderTiles />);
    expect(tile(name)).toHaveClass('border-[1.5px]', 'border-primary');
    expect(tile(name)).toHaveTextContent(`${name}Connected`);
    expect(tile(name)).toBeEnabled();
    expect(tile('All providers')).not.toHaveClass('border-primary');
  });

  it.each([
    ['Anthropic', 'anthropic'],
    ['Google', 'gemini'],
  ])('says %s’s API key was found when %s is served by an environment key', (name, providerID) => {
    credentials({ [providerID]: 'EnvironmentKey' });
    serve([providerID]);
    render(<ProviderTiles />);
    expect(tile(name)).toHaveClass('border-[1.5px]', 'border-primary');
    expect(tile(name)).toHaveTextContent(`${name}API key found`);
  });

  it('says Connected when a sign-in or saved key connects the tile too', () => {
    credentials({ gemini: 'EnvironmentKey', anthropic: 'SavedKey' });
    serve(['google', 'gemini', 'anthropic']);
    render(<ProviderTiles />);
    expect(tile('Google')).toHaveTextContent('GoogleConnected');
    expect(tile('Anthropic')).toHaveTextContent('AnthropicConnected');
  });

  it('marks nothing connected for a provider no tile names', () => {
    serve(['mistral']);
    render(<ProviderTiles />);
    expect(screen.queryByText('Connected')).not.toBeInTheDocument();
  });

  it('holds a tile whose credential is still restoring', () => {
    credentials({ gemini: 'Restoring', openrouter: 'Restoring', chatgpt: 'None' });
    // OpenRouter's models are listed before its credential is read: it cannot sign yet.
    serve(['openrouter']);
    render(<ProviderTiles />);
    // Google's key is not read yet: it may be set, so the tile cannot open.
    expect(tile('Google')).toHaveTextContent('GoogleChecking your keychain…');
    expect(tile('Google')).toBeDisabled();
    expect(tile('OpenRouter')).toHaveTextContent('OpenRouterChecking your keychain…');
    expect(tile('OpenRouter')).not.toHaveClass('border-primary');
    expect(tile('ChatGPT')).toHaveTextContent('ChatGPTSign in');
  });

  it('counts a served provider that signs while another of the tile is restoring', () => {
    credentials({ gemini: 'EnvironmentKey', google: 'Restoring' });
    serve(['gemini']);
    render(<ProviderTiles />);
    expect(tile('Google')).toHaveTextContent('GoogleAPI key found');
  });

  it('settles a served sign-in-only provider without the credentials', () => {
    credentials({}, false);
    serve(['chatgpt', 'google', 'gemini', 'anthropic']);
    render(<ProviderTiles />);
    expect(tile('ChatGPT')).toHaveTextContent('ChatGPTConnected');
    // The Vertex AI sign-in connects Google, whatever Gemini's key is.
    expect(tile('Google')).toHaveTextContent('GoogleConnected');
    // Anthropic's key may come from the environment: its tile waits.
    expect(screen.queryByText('Anthropic')).not.toBeInTheDocument();
  });

  it('holds a Google tile served by Gemini alone until the credentials answer', () => {
    credentials({}, false);
    serve(['gemini']);
    render(<ProviderTiles />);
    expect(screen.queryByText('Google')).not.toBeInTheDocument();
  });

  it.each([
    ['ChatGPT', 'chatgpt'],
    ['Google', 'google'],
    ['OpenRouter', 'openrouter'],
  ] as const)('holds %s while its sign-in is still restoring', (name, id) => {
    credentials({ [id]: 'Restoring' });
    render(<ProviderTiles />);
    expect(tile(name)).toHaveTextContent(`${name}Checking your keychain…`);
    expect(tile(name)).toBeDisabled();
    // The other sign-ins are read, and signed out.
    for (const other of ['ChatGPT', 'Google', 'OpenRouter'].filter((n) => n !== name)) {
      expect(tile(other)).toBeEnabled();
    }
  });

  it('draws a restored sign-in’s tile connected once the catalog serves it', () => {
    credentials({ chatgpt: 'Restoring' });
    serve(['chatgpt']);
    render(<ProviderTiles />);
    expect(tile('ChatGPT')).toHaveTextContent('ChatGPTConnected');
    expect(tile('ChatGPT')).toBeEnabled();
  });
});
