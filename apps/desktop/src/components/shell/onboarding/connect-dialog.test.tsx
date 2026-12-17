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

import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ChatGPTConnection, Connector, GoogleConnection, OpenRouterConnection } from '@/lib/connectors';
import type { ModelProviderCredentialState, ProviderCredentials, SaveKeyResult } from '@/lib/provider-credentials';

import type { ConnectDialogProps } from './connect-dialog';

const { ConnectDialog } = await import('./connect-dialog');

const KEY = 'sk-typed-0123456789abcdef';

const chatGPTActions = { connect: vi.fn(), cancel: vi.fn(), disconnect: vi.fn(), openUsage: vi.fn() };
const googleActions = { connect: vi.fn(), cancel: vi.fn(), disconnect: vi.fn() };
const openRouterActions = { connect: vi.fn(), cancel: vi.fn(), disconnect: vi.fn(), openKeys: vi.fn() };

function chatgpt(c: Partial<ChatGPTConnection> = {}): Connector {
  const connection: ChatGPTConnection = {
    phase: 'SignedOut',
    email: null,
    failure: null,
    registered: false,
    revocationUnconfirmed: false,
    ...c,
  };
  return {
    id: 'chatgpt',
    name: 'ChatGPT',
    detail: '',
    connected: false,
    chatgpt: { connection, actions: chatGPTActions },
  };
}

function google(c: Partial<GoogleConnection> = {}): Connector {
  const connection: GoogleConnection = {
    phase: 'SignedOut',
    email: null,
    project: null,
    failure: null,
    revocationUnconfirmed: false,
    ...c,
  };
  return { id: 'google', name: 'Google', detail: '', connected: false, google: { connection, actions: googleActions } };
}

function openRouter(c: Partial<OpenRouterConnection> = {}): Connector {
  const connection: OpenRouterConnection = { phase: 'SignedOut', failure: null, ...c };
  return {
    id: 'openrouter',
    name: 'OpenRouter',
    detail: '',
    connected: false,
    openrouter: { connection, actions: openRouterActions },
  };
}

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

const OLLAMA_HOST = 'http://127.0.0.1:11434';

function keys(saveKey = vi.fn((_id: string, _key: string) => Promise.resolve<SaveKeyResult>('saved'))) {
  return {
    snapshotComplete: true,
    credentials: [
      credential('anthropic', 'Anthropic'),
      credential('gemini', 'Gemini'),
      credential('openrouter', 'OpenRouter'),
      credential('mistral', 'Mis​tral'),
      credential('ollama', 'Ollama', { keyVariable: null, host: OLLAMA_HOST, enabled: false }),
    ],
    saveKey,
    deleteKey: vi.fn(),
    setEnabled: vi.fn(() => Promise.resolve(true)),
  } satisfies ProviderCredentials;
}

function props(p: Partial<ConnectDialogProps> = {}): ConnectDialogProps {
  return {
    providerID: 'chatgpt',
    open: true,
    onClose: vi.fn(),
    connectors: [chatgpt(), google(), openRouter()],
    keys: keys(),
    connectorsSnapshotComplete: true,
    served: new Set(),
    onChatGPTSent: vi.fn(),
    onOpenKeys: vi.fn(() => Promise.resolve(true)),
    ...p,
  };
}

const dialog = (name: string) => screen.getByRole('dialog', { name });

beforeEach(() => vi.clearAllMocks());

describe('ConnectDialog', () => {
  describe('a sign-in', () => {
    it('signs in to ChatGPT in the browser, arming the plan confirmation', async () => {
      const p = props();
      render(<ConnectDialog {...p} />);

      const d = dialog('Connect ChatGPT');
      expect(d).toHaveAccessibleDescription(
        'Sign in with your ChatGPT account in your browser. Kubetail uses the models your plan includes.',
      );
      expect(d).toHaveTextContent('Opens your browser. Come back here when you are done.');
      expect(within(d).queryByRole('tab')).toBeNull();
      await userEvent.setup().click(within(d).getByRole('button', { name: 'Sign in with ChatGPT' }));

      expect(p.onChatGPTSent).toHaveBeenCalledOnce();
      expect(chatGPTActions.connect).toHaveBeenCalledExactlyOnceWith(false);
    });

    it.each([
      ['google', 'Connect Google', 'Sign in with Google', googleActions],
      ['openrouter', 'Connect OpenRouter', 'Sign in with OpenRouter', openRouterActions],
    ] as const)('signs in to %s from its Sign in tab', async (providerID, name, button, actions) => {
      const p = props({ providerID });
      render(<ConnectDialog {...p} />);

      const d = dialog(name);
      expect(within(d).getByRole('tab', { name: 'Sign in' })).toHaveAttribute('aria-selected', 'true');
      await userEvent.setup().click(within(d).getByRole('button', { name: button }));

      expect(actions.connect).toHaveBeenCalledOnce();
      expect(p.onChatGPTSent).not.toHaveBeenCalled();
    });

    it('asks Google for no fresh account', async () => {
      render(<ConnectDialog {...props({ providerID: 'google' })} />);
      await userEvent.setup().click(screen.getByRole('button', { name: 'Sign in with Google' }));
      expect(googleActions.connect).toHaveBeenCalledExactlyOnceWith(false);
    });

    it('waits for the browser, and Cancel ends the sign-in and closes', async () => {
      const p = props({ connectors: [chatgpt({ phase: 'SigningIn' })] });
      render(<ConnectDialog {...p} />);

      const waiting = screen.getByRole('button', { name: 'Waiting for your browser…' });
      expect(waiting).toBeDisabled();
      await userEvent.setup().click(screen.getByRole('button', { name: 'Cancel' }));

      expect(chatGPTActions.cancel).toHaveBeenCalledOnce();
      expect(p.onClose).toHaveBeenCalledOnce();
    });

    it.each([
      ['connectors', { connectorsSnapshotComplete: false }],
      ['credentials', { keys: { ...keys(), snapshotComplete: false } }],
    ] as const)('holds every sign-in action, and sends no cancel, while the %s watch reconnects', async (_, held) => {
      const user = userEvent.setup();
      const p = props({ connectors: [chatgpt({ phase: 'SigningIn' })], ...held });
      const { rerender } = render(<ConnectDialog {...p} />);
      await user.click(screen.getByRole('button', { name: 'Cancel' }));
      expect(chatGPTActions.cancel).not.toHaveBeenCalled();
      expect(p.onClose).toHaveBeenCalledOnce();

      rerender(<ConnectDialog {...p} connectors={[chatgpt({ phase: 'Failed', failure: 'AccountMismatch' })]} />);
      expect(screen.getByRole('button', { name: 'Try again' })).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Use a different account' })).toBeDisabled();
    });

    it('closes once a sign-in sent from here connects, though the watch skipped SigningIn', async () => {
      const p = props();
      const { rerender } = render(<ConnectDialog {...p} />);
      await userEvent.setup().click(screen.getByRole('button', { name: 'Sign in with ChatGPT' }));
      expect(chatGPTActions.connect).toHaveBeenCalledExactlyOnceWith(false);
      expect(p.onChatGPTSent).toHaveBeenCalledOnce();

      rerender(<ConnectDialog {...p} connectors={[chatgpt({ phase: 'Connected', email: 'ada@example.com' })]} />);
      expect(p.onClose).toHaveBeenCalledOnce();
    });

    it('forgets a sign-in sent from here once it fails, staying for a later connection', async () => {
      const p = props();
      const { rerender } = render(<ConnectDialog {...p} />);
      await userEvent.setup().click(screen.getByRole('button', { name: 'Sign in with ChatGPT' }));

      rerender(<ConnectDialog {...p} connectors={[chatgpt({ phase: 'Failed', failure: 'Declined' })]} />);
      rerender(<ConnectDialog {...p} connectors={[chatgpt({ phase: 'Connected', email: 'ada@example.com' })]} />);
      expect(p.onClose).not.toHaveBeenCalled();
    });

    it('decides on a connection only once the credentials watch is live', () => {
      const k = keys();
      k.credentials.push(credential('google', 'Vertex AI', { keyVariable: null }));
      const p = props({ providerID: 'google', keys: k, connectors: [google({ phase: 'SigningIn' })] });
      const { rerender } = render(<ConnectDialog {...p} />);

      const connected = [google({ phase: 'Connected', email: 'ada@example.com', project: 'acme' })];
      rerender(<ConnectDialog {...p} connectors={connected} keys={{ ...k, snapshotComplete: false }} />);
      expect(p.onClose).not.toHaveBeenCalled();

      // The live snapshot says Vertex AI was turned off meanwhile: the dialog stays.
      const off = keys();
      off.credentials.push(credential('google', 'Vertex AI', { keyVariable: null, enabled: false }));
      rerender(<ConnectDialog {...p} connectors={connected} keys={off} />);
      expect(p.onClose).not.toHaveBeenCalled();
    });

    it('offers no retry when OpenRouter could not remove its key, pointing to Settings', () => {
      render(
        <ConnectDialog
          {...props({
            providerID: 'openrouter',
            connectors: [openRouter({ phase: 'Failed', failure: 'NotDeleted' })],
          })}
        />,
      );
      expect(screen.getByRole('button', { name: 'Try again' })).toBeDisabled();
      expect(screen.getByRole('alert')).toHaveTextContent('Disconnect OpenRouter in Settings, then connect again.');
    });

    it('closes on Cancel, sending nothing, when no sign-in is under way', async () => {
      const p = props();
      render(<ConnectDialog {...p} />);
      await userEvent.setup().click(screen.getByRole('button', { name: 'Cancel' }));

      expect(chatGPTActions.cancel).not.toHaveBeenCalled();
      expect(p.onClose).toHaveBeenCalledOnce();
    });

    it.each([
      ['chatgpt', [chatgpt({ phase: 'Failed', failure: 'Declined' })], 'You declined on ChatGPT’s page.'],
      [
        'google',
        [google({ phase: 'Failed', failure: 'ScopeNotGranted' })],
        'The sign-in did not allow access to Google Cloud.',
      ],
      ['openrouter', [openRouter({ phase: 'Failed', failure: 'TimedOut' })], 'The sign-in timed out.'],
    ] as const)('says why the %s sign-in failed, and offers it again', (providerID, connectors, line) => {
      render(<ConnectDialog {...props({ providerID, connectors: [...connectors] })} />);

      expect(screen.getByRole('alert')).toHaveTextContent(line);
      expect(screen.getByRole('button', { name: 'Try again' })).toBeEnabled();
    });

    it('holds the sign-in until the watch answers, and while the keychain is read', () => {
      const { rerender } = render(<ConnectDialog {...props({ connectors: [] })} />);
      expect(screen.getByRole('button', { name: 'Sign in with ChatGPT' })).toBeDisabled();

      rerender(<ConnectDialog {...props({ connectors: [chatgpt({ phase: 'Restoring' })] })} />);
      expect(screen.getByRole('button', { name: 'Sign in with ChatGPT' })).toBeDisabled();
    });

    it('closes itself once the sign-in connects', () => {
      const p = props({ connectors: [chatgpt({ phase: 'SigningIn' })] });
      const { rerender } = render(<ConnectDialog {...p} />);
      expect(p.onClose).not.toHaveBeenCalled();

      rerender(<ConnectDialog {...p} connectors={[chatgpt({ phase: 'Connected', email: 'ada@example.com' })]} />);
      expect(p.onClose).toHaveBeenCalled();
    });

    it('stays open when a restart replays a connection it was opened onto', () => {
      const p = props({ connectors: [chatgpt({ phase: 'Connected', email: 'ada@example.com' })] });
      const { rerender } = render(<ConnectDialog {...p} />);

      rerender(<ConnectDialog {...p} connectors={[chatgpt({ phase: 'Restoring' })]} />);
      rerender(<ConnectDialog {...p} connectors={[chatgpt({ phase: 'Connected', email: 'ada@example.com' })]} />);
      expect(p.onClose).not.toHaveBeenCalled();
    });

    it('says who is connected when opened onto a connection, spelling the account out', async () => {
      const p = props({ connectors: [chatgpt({ phase: 'Connected', email: 'ada@‮example.com' })] });
      render(<ConnectDialog {...p} />);

      const d = dialog('Connect ChatGPT');
      expect(d).toHaveTextContent('Connected as ada@');
      expect(within(d).getByTitle('An invisible character')).toBeInTheDocument();
      expect(within(d).queryByRole('button', { name: /Sign in/ })).toBeNull();
      expect(p.onClose).not.toHaveBeenCalled();
      await userEvent.setup().click(within(d).getByRole('button', { name: 'Done' }));
      expect(p.onClose).toHaveBeenCalledOnce();
    });

    it('stays open to say why when the Google sign-in connects with no project', () => {
      const p = props({ providerID: 'google', connectors: [google({ phase: 'SigningIn' })] });
      const { rerender } = render(<ConnectDialog {...p} />);

      rerender(<ConnectDialog {...p} connectors={[google({ phase: 'Connected', email: 'ada@example.com' })]} />);
      expect(p.onClose).not.toHaveBeenCalled();
      expect(dialog('Connect Google')).toHaveTextContent('No Google Cloud project. Set GOOGLE_CLOUD_PROJECT');

      // A project found: it serves, and the dialog closes as any connection's does.
      rerender(<ConnectDialog {...p} connectors={[google({ phase: 'SigningIn' })]} />);
      rerender(
        <ConnectDialog
          {...p}
          connectors={[google({ phase: 'Connected', email: 'ada@example.com', project: 'acme' })]}
        />,
      );
      expect(p.onClose).toHaveBeenCalledOnce();
    });

    it.each([
      ['chatgpt', 'Connect ChatGPT', [chatgpt({ phase: 'Failed', failure: 'AccountMismatch' })], chatGPTActions],
      ['google', 'Connect Google', [google({ phase: 'Failed', failure: 'AccountMismatch' })], googleActions],
    ] as const)(
      'offers another account after %s signed in to one this computer did not',
      async (providerID, name, connectors, actions) => {
        const p = props({ providerID, connectors: [...connectors] });
        render(<ConnectDialog {...p} />);

        await userEvent.setup().click(within(dialog(name)).getByRole('button', { name: 'Use a different account' }));
        expect(actions.connect).toHaveBeenCalledExactlyOnceWith(true);
      },
    );

    it('offers no other account for a different failure, nor to OpenRouter', () => {
      const { rerender } = render(
        <ConnectDialog {...props({ connectors: [chatgpt({ phase: 'Failed', failure: 'Declined' })] })} />,
      );
      expect(screen.queryByRole('button', { name: 'Use a different account' })).toBeNull();

      rerender(
        <ConnectDialog
          {...props({
            providerID: 'openrouter',
            connectors: [openRouter({ phase: 'Failed', failure: 'AccountMismatch' })],
          })}
        />,
      );
      expect(screen.queryByRole('button', { name: 'Use a different account' })).toBeNull();
    });

    it('says where to set a project when Google connected with none', () => {
      render(
        <ConnectDialog
          {...props({ providerID: 'google', connectors: [google({ phase: 'Connected', email: 'ada@example.com' })] })}
        />,
      );
      expect(dialog('Connect Google')).toHaveTextContent('No Google Cloud project. Set GOOGLE_CLOUD_PROJECT');
    });

    it('keeps the API key tab when Google connected with no project', async () => {
      const user = userEvent.setup();
      const p = props({ providerID: 'google', connectors: [google({ phase: 'Connected', email: 'ada@example.com' })] });
      render(<ConnectDialog {...p} />);

      const d = dialog('Connect Google');
      expect(d).toHaveTextContent('No Google Cloud project');
      await user.click(within(d).getByRole('tab', { name: 'API key' }));
      expect(screen.getByLabelText('API key', { selector: 'input' })).toBeEnabled();
      expect(p.onClose).not.toHaveBeenCalled();
    });

    it('keeps a key draft, holding Save back, while the credentials watch reconnects', async () => {
      const user = userEvent.setup();
      const p = props({ providerID: 'google' });
      const { rerender } = render(<ConnectDialog {...p} />);
      await user.click(within(dialog('Connect Google')).getByRole('tab', { name: 'API key' }));
      await user.type(screen.getByLabelText('API key', { selector: 'input' }), KEY);

      rerender(<ConnectDialog {...p} keys={{ ...p.keys, snapshotComplete: false }} />);
      expect(screen.getByText('Checking your keychain…')).toBeInTheDocument();
      expect(screen.getByLabelText('API key', { selector: 'input' })).toHaveValue(KEY);
      expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();

      rerender(<ConnectDialog {...p} />);
      expect(screen.queryByText('Checking your keychain…')).toBeNull();
      expect(screen.getByLabelText('API key', { selector: 'input' })).toHaveValue(KEY);
      expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled();
    });

    it('names no account nor asks for a project when the Gemini key alone serves', () => {
      const p = props({
        providerID: 'google',
        connectors: [google({ phase: 'Connected', email: 'ada@example.com' })],
        served: new Set(['gemini']),
      });
      render(<ConnectDialog {...p} />);

      const d = dialog('Connect Google');
      expect(d).toHaveTextContent('Connected');
      expect(d).not.toHaveTextContent('ada@example.com');
      expect(d).not.toHaveTextContent('No Google Cloud project');
    });

    it('says the keychain is being read on the API key tab while its key restores', async () => {
      const k = keys();
      const i = k.credentials.findIndex((c) => c.id === 'gemini');
      k.credentials[i] = { ...k.credentials[i], source: 'Restoring' };
      render(<ConnectDialog {...props({ providerID: 'google', keys: k })} />);

      await userEvent.setup().click(within(dialog('Connect Google')).getByRole('tab', { name: 'API key' }));
      expect(screen.getByText('Checking your keychain…')).toBeInTheDocument();
      expect(screen.getByLabelText('API key', { selector: 'input' })).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
    });

    it('is connected while the catalog serves the key its API key tab saves', () => {
      render(<ConnectDialog {...props({ providerID: 'google', served: new Set(['gemini']) })} />);
      const d = dialog('Connect Google');
      expect(d).toHaveTextContent('Connected');
      expect(d).not.toHaveTextContent('No Google Cloud project');
      expect(within(d).queryByRole('tab')).toBeNull();
    });
  });

  describe('a key', () => {
    it.each([
      ['google', 'Connect Google', 'gemini'],
      ['openrouter', 'Connect OpenRouter', 'openrouter'],
    ])("saves %s's key from its API key tab", async (providerID, name, keyProviderID) => {
      const user = userEvent.setup();
      const p = props({ providerID });
      render(<ConnectDialog {...p} />);

      await user.click(within(dialog(name)).getByRole('tab', { name: 'API key' }));
      const key = screen.getByLabelText('API key', { selector: 'input' });
      expect(key).toHaveAttribute('type', 'password');
      // The Gemini and OpenRouter keys have no placeholder or help, so no line under the box.
      expect(screen.queryByText('Saved in your keychain')).toBeNull();
      await user.type(key, KEY);
      await user.click(screen.getByRole('button', { name: 'Save' }));

      expect(p.keys.saveKey).toHaveBeenCalledExactlyOnceWith(keyProviderID, KEY);
      expect(p.onClose).toHaveBeenCalledOnce();
    });

    it('saves an Anthropic key through the form, which shows its placeholder and keeps no key', async () => {
      const user = userEvent.setup();
      const p = props({ providerID: 'anthropic' });
      render(<ConnectDialog {...p} />);

      const d = dialog('Connect Anthropic');
      expect(d).toHaveAccessibleDescription('Paste an API key from your Anthropic account.');
      expect(within(d).queryByRole('radio')).toBeNull();
      const key = within(d).getByLabelText('API key', { selector: 'input' });
      expect(key).toHaveAttribute('placeholder', 'sk-ant-…');
      expect(d).toHaveTextContent('Saved in your keychain');
      await user.type(key, KEY);
      await user.click(within(d).getByRole('button', { name: 'Save' }));

      expect(p.keys.saveKey).toHaveBeenCalledExactlyOnceWith('anthropic', KEY);
      expect(p.onClose).toHaveBeenCalledOnce();
      expect(key).toHaveValue('');
      expect(document.body).not.toHaveTextContent(KEY);
    });

    it('keeps an Anthropic draft, holding Save back, while its key restores', async () => {
      const user = userEvent.setup();
      const p = props({ providerID: 'anthropic' });
      const { rerender } = render(<ConnectDialog {...p} />);
      await user.type(screen.getByLabelText('API key', { selector: 'input' }), KEY);

      const restoring = keys();
      restoring.credentials[0] = { ...restoring.credentials[0], source: 'Restoring' };
      rerender(<ConnectDialog {...p} keys={restoring} />);
      expect(screen.getByText('Checking your keychain…')).toBeInTheDocument();
      expect(screen.getByLabelText('API key', { selector: 'input' })).toHaveValue(KEY);
      expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
    });

    it('opens the Anthropic Console through Local-Server, naming only the provider', async () => {
      const user = userEvent.setup();
      const p = props({ providerID: 'anthropic' });
      render(<ConnectDialog {...p} />);

      await user.click(
        within(dialog('Connect Anthropic')).getByRole('button', { name: 'Get a key from the Anthropic Console' }),
      );

      expect(p.onOpenKeys).toHaveBeenCalledExactlyOnceWith('anthropic');
      expect(p.onClose).not.toHaveBeenCalled();
      expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    });

    it('says when the Anthropic Console did not open, keeping the key typed so far', async () => {
      const user = userEvent.setup();
      const p = props({ providerID: 'anthropic', onOpenKeys: vi.fn(() => Promise.resolve(false)) });
      render(<ConnectDialog {...p} />);
      await user.type(screen.getByLabelText('API key', { selector: 'input' }), KEY);

      await user.click(
        within(dialog('Connect Anthropic')).getByRole('button', { name: 'Get a key from the Anthropic Console' }),
      );

      expect(await screen.findByRole('alert')).toHaveTextContent('Kubetail could not open the page.');
      expect(screen.getByLabelText('API key', { selector: 'input' })).toHaveValue(KEY);
      expect(p.onClose).not.toHaveBeenCalled();
    });

    it('takes one Anthropic Console open at a time, and a retry after a failure', async () => {
      const user = userEvent.setup();
      const opens: ((opened: boolean) => void)[] = [];
      const p = props({
        providerID: 'anthropic',
        onOpenKeys: vi.fn(
          () =>
            new Promise<boolean>((resolve) => {
              opens.push(resolve);
            }),
        ),
      });
      render(<ConnectDialog {...p} />);
      const link = within(dialog('Connect Anthropic')).getByRole('button', {
        name: 'Get a key from the Anthropic Console',
      });

      await user.click(link);
      expect(link).toBeDisabled();
      await user.click(link);
      expect(p.onOpenKeys).toHaveBeenCalledOnce();

      await act(async () => opens[0](false));
      expect(screen.getByRole('alert')).toHaveTextContent('Kubetail could not open the page.');
      expect(link).toBeEnabled();

      await user.click(link);
      expect(screen.queryByRole('alert')).not.toBeInTheDocument();
      await act(async () => opens[1](true));
      expect(p.onOpenKeys).toHaveBeenCalledTimes(2);
      expect(screen.queryByRole('alert')).not.toBeInTheDocument();
      expect(link).toBeEnabled();
    });

    it('keeps the key in the form and says why when a save fails', async () => {
      const user = userEvent.setup();
      const p = props({ providerID: 'anthropic', keys: keys(vi.fn(() => Promise.resolve<SaveKeyResult>('bad-key'))) });
      render(<ConnectDialog {...p} />);

      const key = screen.getByLabelText('API key', { selector: 'input' });
      await user.type(key, KEY);
      await user.click(screen.getByRole('button', { name: 'Save' }));

      expect(await screen.findByRole('alert')).toHaveTextContent('That does not look like an API key.');
      expect(p.onClose).not.toHaveBeenCalled();
    });

    it('names a plain key provider by its label, spelled out', () => {
      render(<ConnectDialog {...props({ providerID: 'mistral' })} />);
      const d = screen.getByRole('dialog');
      expect(d).toHaveTextContent('Connect Mis\\u{200B}tral');
      expect(d).toHaveTextContent('Paste an API key from your Mis\\u{200B}tral account.');
      expect(within(d).getByLabelText('API key', { selector: 'input' })).not.toHaveAttribute('placeholder');
    });

    it('draws a box that saves nothing for a provider the state watch does not key', () => {
      render(<ConnectDialog {...props({ providerID: 'unknown' })} />);
      expect(screen.getByRole('dialog')).toHaveTextContent('Connect unknown');
      expect(screen.getByLabelText('API key', { selector: 'input' })).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
    });

    it('is connected while the catalog serves the provider', async () => {
      const p = props({ providerID: 'anthropic', served: new Set(['anthropic']) });
      render(<ConnectDialog {...p} />);

      const d = dialog('Connect Anthropic');
      expect(d).toHaveTextContent('Connected');
      expect(within(d).queryByLabelText('API key', { selector: 'input' })).toBeNull();
      await userEvent.setup().click(within(d).getByRole('button', { name: 'Done' }));
      expect(p.onClose).toHaveBeenCalledOnce();
    });
  });

  describe('a host', () => {
    it('says where chats go, and turns a provider that is off on, closing once it is', async () => {
      const p = props({ providerID: 'ollama' });
      render(<ConnectDialog {...p} />);

      const d = dialog('Connect Ollama');
      expect(d).toHaveAccessibleDescription(`Kubetail sends your chats to ${OLLAMA_HOST}.`);
      expect(within(d).queryByLabelText('API key', { selector: 'input' })).toBeNull();
      await userEvent.setup().click(within(d).getByRole('button', { name: 'Enable' }));

      expect(p.keys.setEnabled).toHaveBeenCalledExactlyOnceWith('ollama', true);
      await waitFor(() => expect(p.onClose).toHaveBeenCalledOnce());
    });

    it('holds Enable while the credentials watch reconnects, its host maybe stale', () => {
      render(<ConnectDialog {...props({ providerID: 'ollama', keys: { ...keys(), snapshotComplete: false } })} />);
      expect(within(dialog('Connect Ollama')).getByRole('button', { name: 'Enable' })).toBeDisabled();
    });

    it('stays open and says so when turning it on is refused', async () => {
      const user = userEvent.setup();
      let answer: (ok: boolean) => void = () => {};
      const refusing = keys();
      refusing.setEnabled = vi.fn(
        () =>
          new Promise<boolean>((resolve) => {
            answer = resolve;
          }),
      );
      const p = props({ providerID: 'ollama', keys: refusing });
      render(<ConnectDialog {...p} />);

      await user.click(screen.getByRole('button', { name: 'Enable' }));
      expect(screen.getByRole('button', { name: 'Enable' })).toBeDisabled();
      answer(false);

      expect(await screen.findByRole('alert')).toHaveTextContent('Kubetail could not enable Ollama.');
      expect(screen.getByRole('button', { name: 'Enable' })).toBeEnabled();
      expect(p.onClose).not.toHaveBeenCalled();
    });

    it('closes, sending nothing, on Cancel or once the provider is on', async () => {
      const user = userEvent.setup();
      const p = props({ providerID: 'ollama' });
      const { rerender } = render(<ConnectDialog {...p} />);
      await user.click(screen.getByRole('button', { name: 'Cancel' }));
      expect(p.onClose).toHaveBeenCalledOnce();

      const on = keys();
      on.credentials[4] = { ...on.credentials[4], enabled: true };
      rerender(<ConnectDialog {...p} keys={on} />);
      // By its text: the dialog's x is a Close button too, named by hidden text.
      await user.click(screen.getByText('Close', { selector: 'button' }));

      expect(p.onClose).toHaveBeenCalledTimes(2);
      expect(p.keys.setEnabled).not.toHaveBeenCalled();
      expect(on.setEnabled).not.toHaveBeenCalled();
    });
  });

  describe('a disabled provider', () => {
    function disabled(id: string) {
      const k = keys();
      const i = k.credentials.findIndex((c) => c.id === id);
      k.credentials[i] = { ...k.credentials[i], enabled: false };
      return k;
    }

    it('offers to enable a keyed provider before its key, then draws the form', async () => {
      const p = props({ providerID: 'anthropic', keys: disabled('anthropic') });
      const { rerender } = render(<ConnectDialog {...p} />);

      const d = dialog('Connect Anthropic');
      expect(d).toHaveTextContent('Anthropic is disabled. Enable it to connect it.');
      expect(within(d).queryByLabelText('API key', { selector: 'input' })).toBeNull();
      await userEvent.setup().click(within(d).getByRole('button', { name: 'Enable' }));
      expect(p.keys.setEnabled).toHaveBeenCalledExactlyOnceWith('anthropic', true);
      // The watch turns it on: the dialog stays, now for the key.
      expect(p.onClose).not.toHaveBeenCalled();

      rerender(<ConnectDialog {...p} keys={keys()} />);
      expect(screen.getByLabelText('API key', { selector: 'input' })).toBeEnabled();
    });

    it('offers to enable a sign-in provider before its sign-in', async () => {
      const k = keys();
      k.credentials.push(credential('chatgpt', 'ChatGPT plan', { keyVariable: null, enabled: false }));
      const p = props({ keys: k });
      render(<ConnectDialog {...p} />);

      const d = dialog('Connect ChatGPT');
      expect(within(d).queryByRole('button', { name: 'Sign in with ChatGPT' })).toBeNull();
      await userEvent.setup().click(within(d).getByRole('button', { name: 'Enable' }));
      expect(k.setEnabled).toHaveBeenCalledExactlyOnceWith('chatgpt', true);
      expect(chatGPTActions.connect).not.toHaveBeenCalled();
    });

    it("offers to enable Google's sign-in on its tab alone, leaving the Gemini key's form", async () => {
      const user = userEvent.setup();
      const k = keys();
      k.credentials.push(credential('google', 'Vertex AI', { keyVariable: null, enabled: false }));
      render(<ConnectDialog {...props({ providerID: 'google', keys: k })} />);

      const d = dialog('Connect Google');
      expect(d).toHaveTextContent('Vertex AI is disabled. Enable it to connect it.');
      expect(within(d).queryByRole('button', { name: 'Sign in with Google' })).toBeNull();
      await user.click(within(d).getByRole('tab', { name: 'API key' }));
      expect(screen.getByLabelText('API key', { selector: 'input' })).toBeEnabled();
      expect(k.setEnabled).not.toHaveBeenCalled();
    });

    it('stays open when a sign-in to a provider turned off connects', () => {
      const k = keys();
      k.credentials.push(credential('google', 'Vertex AI', { keyVariable: null, enabled: false }));
      const p = props({ providerID: 'google', keys: k, connectors: [google({ phase: 'SigningIn' })] });
      const { rerender } = render(<ConnectDialog {...p} />);

      rerender(<ConnectDialog {...p} connectors={[google({ phase: 'Connected', project: 'acme' })]} />);
      expect(p.onClose).not.toHaveBeenCalled();
      expect(dialog('Connect Google')).toHaveTextContent('Vertex AI is disabled.');
    });

    it("offers to enable the key's provider on the API key tab, and Cancel closes", async () => {
      const user = userEvent.setup();
      const p = props({ providerID: 'google', keys: disabled('gemini') });
      render(<ConnectDialog {...p} />);

      await user.click(within(dialog('Connect Google')).getByRole('tab', { name: 'API key' }));
      expect(screen.getByText('Gemini is disabled. Enable it to connect it.')).toBeInTheDocument();
      expect(screen.queryByLabelText('API key', { selector: 'input' })).toBeNull();
      await user.click(screen.getByRole('button', { name: 'Cancel' }));
      expect(p.onClose).toHaveBeenCalledOnce();
      expect(p.keys.setEnabled).not.toHaveBeenCalled();
    });
  });

  it('closes on Escape', async () => {
    const p = props();
    render(<ConnectDialog {...p} />);
    await screen.findByRole('dialog');
    await userEvent.setup().keyboard('{Escape}');
    await waitFor(() => expect(p.onClose).toHaveBeenCalled());
  });
});
