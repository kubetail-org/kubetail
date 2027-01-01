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

import { act, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ChatGPTConnection, Connector, Connectors } from '@/lib/connectors';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import type { Catalog, Model } from '@/lib/models';
import type { ModelProviderCredentialState, ProviderCredentials } from '@/lib/provider-credentials';

import type { ConnectDialogProps } from './connect-dialog';

const { catalog, keys, connectors, connectProps } = vi.hoisted(() => ({
  // Each provider dialog's props, in the order drawn.
  connectProps: [] as ConnectDialogProps[],
  catalog: { current: undefined as unknown as Catalog },
  keys: { current: undefined as unknown as ProviderCredentials },
  connectors: { current: undefined as unknown as Connectors },
}));
vi.mock('@/lib/connectors', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/connectors')>()),
  useConnectors: () => connectors.current,
}));
// The dialogs' own suites cover them: here, which one a press opens.
vi.mock('./connect-dialog', () => ({
  GOOGLE_PROVIDER_IDS: ['google', 'gemini'],
  ConnectDialog: (props: ConnectDialogProps) => {
    connectProps.push(props);
    const { providerID, open, onClose, onChatGPTSent } = props;
    return (
      open && (
        <div role="dialog" aria-label={`Connect ${providerID}`}>
          <button type="button" onClick={onChatGPTSent}>
            Send ChatGPT
          </button>
          <button type="button" onClick={onClose}>
            Close
          </button>
        </div>
      )
    );
  },
}));
vi.mock('./all-providers-dialog', () => ({
  AllProvidersDialog: ({
    open,
    checking,
    onOpenProvider,
  }: {
    open: boolean;
    checking: (ids: string[]) => boolean;
    onOpenProvider: (id: string) => void;
  }) =>
    open && (
      <div role="dialog" aria-label="All providers" data-google-checking={checking(['google', 'gemini'])}>
        <button type="button" onClick={() => onOpenProvider('mistral')}>
          Mistral
        </button>
      </div>
    ),
}));
vi.mock('@/lib/models', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/models')>()),
  useModels: () => catalog.current,
}));
vi.mock('@/lib/provider-credentials', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/provider-credentials')>()),
  useProviderCredentials: () => keys.current,
  useOpenModelProviderKeys: () => vi.fn(),
}));

const { ProviderTiles } = await import('./provider-tiles');

function model(providerID: string): Model {
  return {
    provider: { id: providerID, label: providerID },
    id: `${providerID}-model`,
    label: 'A model',
    efforts: [],
    defaultEffort: '',
    isDefault: false,
  };
}

function serve(providerIDs: string[], snapshotComplete = true) {
  catalog.current = {
    models: providerIDs.map(model),
    snapshotComplete,
    live: snapshotComplete,
    phase: snapshotComplete ? 'live' : 'connecting',
  };
}

function credentials(
  sources: Record<string, ModelProviderCredentialState['source']> = {},
  snapshotComplete = true,
  live = snapshotComplete,
) {
  let phase: SubscriptionPhase = 'connecting';
  if (snapshotComplete) phase = live ? 'live' : 'reconnecting';
  keys.current = {
    snapshotComplete,
    live,
    phase,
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

// Serves the connectors' watches: each sign-in connector in its phase, by id.
function signIns(phases: Record<'chatgpt' | 'google' | 'openrouter', string>, live = true) {
  const entry = (phase: string) => ({ connection: { phase }, actions: {} });
  connectors.current = {
    snapshotComplete: true,
    live,
    phase: live ? 'live' : 'reconnecting',
    connectors: [
      { id: 'chatgpt', name: 'ChatGPT', detail: '', connected: false, chatgpt: entry(phases.chatgpt) },
      { id: 'google', name: 'Google', detail: '', connected: false, google: entry(phases.google) },
      {
        id: 'openrouter',
        name: 'OpenRouter',
        detail: '',
        connected: false,
        openrouter: entry(phases.openrouter),
      },
      { id: 'github', name: 'GitHub', detail: '', connected: false },
    ] as unknown as Connector[],
  };
}

const SIGNED_OUT = { chatgpt: 'SignedOut', google: 'SignedOut', openrouter: 'SignedOut' };

const tile = (name: string) => screen.getByText(name).closest('button')!;

beforeEach(() => {
  connectProps.length = 0;
  serve([]);
  credentials();
  signIns(SIGNED_OUT);
  localStorage.clear();
  sessionStorage.clear();
});

function chatgpt(phase: ChatGPTConnection['phase']): Connector {
  const connection: ChatGPTConnection = {
    phase,
    email: null,
    failure: null,
    registered: false,
    revocationUnconfirmed: false,
  };
  const actions = { connect: vi.fn(), cancel: vi.fn(), disconnect: vi.fn(), openUsage: vi.fn() };
  return { id: 'chatgpt', name: 'ChatGPT', detail: '', connected: false, chatgpt: { connection, actions } };
}

describe('ProviderTiles', () => {
  it('draws the six tiles, each saying how it connects', () => {
    render(<ProviderTiles />);
    const tiles = within(screen.getByTestId('provider-tiles')).getAllByRole('button');
    expect(tiles.map((t) => t.textContent)).toEqual([
      'ChatGPTSign in',
      'AnthropicAPI key',
      'GoogleSign in or API key',
      'OpenRouterSign in or API key',
      'OllamaOn device',
      'All providersOpenAI, Bedrock +8',
    ]);
    for (const t of tiles) {
      expect(t).toBeEnabled();
      expect(t).not.toHaveClass('border-primary');
    }
    // *All providers* is navigation, not a choice: it alone has no border.
    expect(tiles.filter((t) => t.classList.contains('border-border'))).toHaveLength(5);
    expect(tiles[5]).not.toHaveClass('border');
  });

  it('holds each tile until the watches that can change it answer, keeping its cell', () => {
    const drawn = () =>
      within(screen.getByTestId('provider-tiles'))
        .queryAllByRole('button')
        .map((t) => t.textContent);
    serve([], false);
    credentials({}, false);
    const { rerender } = render(<ProviderTiles />);
    const grid = screen.getByTestId('provider-tiles');
    expect(grid).toHaveClass('flex');
    // *All providers* reads no watch.
    expect(drawn()).toEqual(['All providersOpenAI, Bedrock +8']);
    expect(within(grid).getAllByTestId('provider-tile-pending')).toHaveLength(5);
    // A held tile keeps its size, so the row does not move.
    expect(within(grid).getAllByTestId('provider-tile-pending')[0]).toHaveClass('h-23', 'w-29');

    // Ollama takes no credential, so the catalog alone settles it.
    serve([]);
    rerender(<ProviderTiles />);
    expect(drawn()).toEqual(['OllamaOn device', 'All providersOpenAI, Bedrock +8']);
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

  it.each([
    ['ChatGPT', 'chatgpt'],
    ['Anthropic', 'anthropic'],
    ['Google', 'google'],
    ['OpenRouter', 'openrouter'],
    ['Ollama', 'ollama'],
  ])('opens the %s dialog on a press, and closes it', async (name, providerID) => {
    const user = userEvent.setup();
    render(<ProviderTiles />);

    await user.click(tile(name));
    const dialog = screen.getByRole('dialog', { name: `Connect ${providerID}` });
    await user.click(within(dialog).getByRole('button', { name: 'Close' }));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('opens every provider from All providers, and a row its own dialog', async () => {
    const user = userEvent.setup();
    render(<ProviderTiles />);

    await user.click(tile('All providers'));
    await user.click(within(screen.getByRole('dialog', { name: 'All providers' })).getByRole('button'));

    expect(screen.queryByRole('dialog', { name: 'All providers' })).toBeNull();
    expect(screen.getByRole('dialog', { name: 'Connect mistral' })).toBeInTheDocument();
  });

  it("holds All providers' Google row by the rule the Google tile follows", async () => {
    const user = userEvent.setup();
    credentials({ google: 'Restoring' });
    const { rerender } = render(<ProviderTiles />);
    expect(tile('Google')).toBeDisabled();
    await user.click(tile('All providers'));
    expect(screen.getByRole('dialog', { name: 'All providers' })).toHaveAttribute('data-google-checking', 'true');

    serve(['gemini']);
    rerender(<ProviderTiles />);
    expect(tile('Google')).toBeEnabled();
    expect(screen.getByRole('dialog', { name: 'All providers' })).toHaveAttribute('data-google-checking', 'false');
  });

  it('draws what each watch holds while it reconnects', async () => {
    const user = userEvent.setup();
    serve(['anthropic']);
    credentials({ anthropic: 'SavedKey', openrouter: 'None' });
    signIns({ ...SIGNED_OUT, google: 'Connected' });
    const { rerender } = render(<ProviderTiles />);
    await user.click(tile('Anthropic'));

    credentials({ anthropic: 'SavedKey', openrouter: 'None' }, true, false);
    signIns({ ...SIGNED_OUT, google: 'Connected' }, false);
    rerender(<ProviderTiles />);
    expect(tile('Anthropic')).toHaveTextContent('Connected');
    const dialog = connectProps.at(-1)!;
    expect(dialog.served.has('anthropic')).toBe(true);
    expect(dialog.keys.credentials.map((c) => c.id)).toEqual(['anthropic', 'openrouter']);
    expect(dialog.connectors.find((c) => c.google)?.google?.connection.phase).toBe('Connected');
    // Actions wait on the live watches.
    expect(dialog.keys.live).toBe(false);
    expect(dialog.connectorsLive).toBe(false);
  });

  it("leaves a newer dialog open when an earlier opening's save answers late", async () => {
    const user = userEvent.setup();
    render(<ProviderTiles />);
    await user.click(tile('Anthropic'));
    const lateClose = connectProps.at(-1)!.onClose;
    await user.click(screen.getByRole('button', { name: 'Close' }));

    await user.click(tile('Google'));
    act(() => lateClose());
    expect(screen.getByRole('dialog', { name: 'Connect google' })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Close' }));
    await user.click(tile('All providers'));
    act(() => lateClose());
    expect(screen.getByRole('dialog', { name: 'All providers' })).toBeInTheDocument();
  });

  it('confirms the ChatGPT plan once a sign-in sent here connects', async () => {
    const user = userEvent.setup();
    connectors.current = { snapshotComplete: true, live: true, phase: 'live', connectors: [chatgpt('SignedOut')] };
    const { rerender } = render(<ProviderTiles />);
    await user.click(tile('ChatGPT'));
    await user.click(screen.getByRole('button', { name: 'Send ChatGPT' }));

    connectors.current = { snapshotComplete: true, live: true, phase: 'live', connectors: [chatgpt('Connected')] };
    rerender(<ProviderTiles />);

    expect(await screen.findByRole('dialog', { name: "You're using your ChatGPT plan" })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Got it' }));
    expect(localStorage.getItem('kubetail:chatgpt-plan-confirmed')).not.toBeNull();
  });
});
