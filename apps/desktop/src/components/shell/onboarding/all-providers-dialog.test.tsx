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

import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import type { Model } from '@/lib/models';
import type { ModelProviderCredentialState } from '@/lib/provider-credentials';
import { expectCodeText } from '@/test-utils';

const { AllProvidersDialog } = await import('./all-providers-dialog');

function credential(id: string, label: string, c: Partial<ModelProviderCredentialState> = {}) {
  return {
    id,
    label,
    keyVariable: `${id.toUpperCase()}_API_KEY`,
    host: null,
    source: 'None',
    hasEnvironmentKey: false,
    hasSavedKey: false,
    failure: null,
    enabled: true,
    ...c,
  } satisfies ModelProviderCredentialState;
}

const CREDENTIALS: ModelProviderCredentialState[] = [
  credential('anthropic', 'Anthropic'),
  credential('chatgpt', 'ChatGPT plan', { keyVariable: null }),
  credential('gemini', 'Gemini'),
  credential('google', 'Vertex AI', { keyVariable: null }),
  credential('mistral', 'Mistral'),
  credential('ollama', 'Ollama', { keyVariable: null, host: 'http://127.0.0.1:11434', enabled: false }),
  credential('openai', 'OpenAI'),
  credential('openrouter', 'OpenRouter'),
];

function model(providerID: string): Model {
  return {
    provider: { id: providerID, label: providerID },
    id: 'm',
    label: 'M',
    efforts: [],
    defaultEffort: '',
    isDefault: false,
  };
}

function show(credentials = CREDENTIALS, models: Model[] = [], checking = (_ids: string[]) => false) {
  const onOpenProvider = vi.fn();
  const onClose = vi.fn();
  const view = render(
    <AllProvidersDialog
      open
      onClose={onClose}
      models={models}
      credentials={credentials}
      checking={checking}
      onOpenProvider={onOpenProvider}
    />,
  );
  return { ...view, onOpenProvider, onClose };
}

const rows = () => within(screen.getByRole('list')).getAllByRole('button');

describe('AllProvidersDialog', () => {
  it('lists every provider by name, each saying how it connects', () => {
    show();
    const d = screen.getByRole('dialog', { name: 'All providers' });
    const search = within(d).getByRole('searchbox', { name: 'Search providers' });
    expect(search).toHaveAttribute('placeholder', 'Search providers');
    expectCodeText(search);
    expect(rows().map((r) => r.textContent)).toEqual([
      'Amazon BedrockAWS sign-in or access keyComing soon',
      'AnthropicAPI key',
      'ChatGPTSign in',
      'GoogleSign in or API key',
      'Microsoft FoundryAzure sign-in or API keyComing soon',
      'MistralAPI key',
      'OllamaRuns on your machine',
      'OpenAIAPI key',
      'OpenRouterSign in or API key',
    ]);
  });

  it('draws a provider it cannot connect to yet disabled, and the rest enabled', () => {
    show();
    const disabled = rows().filter((r) => r.hasAttribute('disabled'));
    expect(disabled.map((r) => r.textContent)).toEqual([
      'Amazon BedrockAWS sign-in or access keyComing soon',
      'Microsoft FoundryAzure sign-in or API keyComing soon',
    ]);
  });

  it('opens a row’s own dialog on a press', async () => {
    const { onOpenProvider } = show();
    await userEvent.setup().click(screen.getByRole('button', { name: /^Google/ }));
    expect(onOpenProvider).toHaveBeenCalledExactlyOnceWith('google');
  });

  it('filters the rows by name, whatever the case', async () => {
    const user = userEvent.setup();
    show();
    await user.type(screen.getByRole('searchbox'), 'OPEN');
    expect(rows().map((r) => r.textContent)).toEqual(['OpenAIAPI key', 'OpenRouterSign in or API key']);

    await user.clear(screen.getByRole('searchbox'));
    await user.type(screen.getByRole('searchbox'), 'nothing');
    expect(screen.queryByRole('list')).toBeNull();
    expect(screen.getByText('No provider matches.')).toBeInTheDocument();
  });

  it('clears the search on Escape, and closes on the next', async () => {
    const user = userEvent.setup();
    const { onClose } = show();
    await user.type(screen.getByRole('searchbox'), 'open');

    await user.keyboard('{Escape}');
    expect(screen.getByRole('searchbox')).toHaveValue('');
    expect(rows()).toHaveLength(9);
    expect(onClose).not.toHaveBeenCalled();

    await user.keyboard('{Escape}');
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('starts each opening with no search', async () => {
    const user = userEvent.setup();
    const { rerender } = show();
    await user.type(screen.getByRole('searchbox'), 'open');

    const dialog = (open: boolean) => (
      <AllProvidersDialog
        open={open}
        onClose={vi.fn()}
        models={[]}
        credentials={CREDENTIALS}
        checking={() => false}
        onOpenProvider={vi.fn()}
      />
    );
    rerender(dialog(false));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    rerender(dialog(true));
    expect(await screen.findByRole('searchbox')).toHaveValue('');
  });

  it('holds a provider whose credential is still restoring', () => {
    show([credential('mistral', 'Mistral')], [], (ids) => ids.includes('mistral'));
    const mistral = screen.getByRole('button', { name: /^Mistral/ });
    expect(mistral).toHaveTextContent('MistralChecking your keychain…');
    expect(mistral).toBeDisabled();
  });

  it('asks whether Google waits on the keychain for Vertex AI and the Gemini API together', () => {
    const checking = vi.fn((ids: string[]) => ids.includes('gemini'));
    show(CREDENTIALS, [], checking);
    const google = screen.getByRole('button', { name: /^Google/ });
    expect(google).toBeDisabled();
    expect(google).toHaveTextContent('Checking your keychain…');
    expect(checking).toHaveBeenCalledWith(['google', 'gemini']);
  });

  it('draws Google from the Gemini API alone where Local-Server reports no Vertex AI', async () => {
    const { onOpenProvider } = show([credential('gemini', 'Gemini')]);
    await userEvent.setup().type(screen.getByRole('searchbox'), 'goo');
    expect(rows().map((r) => r.textContent)).toEqual(['GoogleSign in or API key']);
    await userEvent.setup().click(rows()[0]);
    expect(onOpenProvider).toHaveBeenCalledExactlyOnceWith('google');
  });

  it('spells out a label from the state watch', () => {
    show([credential('groq', 'Gro​q')]);
    expect(screen.getByRole('list')).toHaveTextContent('Gro\\u{200B}q');
  });

  it('leaves out a provider the catalog alone serves, with nothing to set up', () => {
    show([], [model('fake')]);
    expect(rows().map((r) => r.textContent)).toEqual([
      'Amazon BedrockAWS sign-in or access keyComing soon',
      'Microsoft FoundryAzure sign-in or API keyComing soon',
    ]);
  });
});
