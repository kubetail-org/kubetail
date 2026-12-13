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

import { MASK, UNREADABLE } from '@/components/primitives/masked-value';
import type { EnvVars } from '@/lib/env-vars';
import { type AppError, onError } from '@/lib/error-bus';
import { expectCodeText } from '@/test-utils';

// The seams: the variables hook, which records the scope it is asked for and
// reads each value from `values`, and the scope picker, a button that picks the
// cluster prod.
const { env } = vi.hoisted(() => {
  const values: Record<string, string> = {};
  return { env: { current: {} as EnvVars, scopes: [] as (string | null)[], values } };
});
vi.mock('@/lib/env-vars', () => ({
  useEnvVars: (clusterID: string | null) => {
    env.scopes.push(clusterID);
    return env.current;
  },
}));
vi.mock('@/lib/cluster-scope', () => ({
  EVERY: '',
  useScope: (picked: string) => ({ present: [], archived: [], cluster: picked ? { id: picked } : undefined }),
}));
vi.mock('./scope-picker', () => ({
  ScopePicker: ({ onPick }: { onPick: (picked: string) => void }) => (
    <button type="button" onClick={() => onPick('prod')}>
      pick prod
    </button>
  ),
}));

const { EnvironmentSettings } = await import('./environment');

function withEnv(over: Partial<EnvVars>) {
  env.current = {
    vars: [],
    loadError: null,
    changing: false,
    removeError: null,
    set: vi.fn(async () => null),
    remove: vi.fn(async () => {}),
    reload: vi.fn(),
    readValue: vi.fn(async (name: string) =>
      name in env.values ? { value: env.values[name] } : { error: 'That variable is not set.' },
    ),
    ...over,
  };
}

// The time every fixture's variable was last written.
const T0 = '2026-11-20T10:00:00Z';
const helm = { name: 'HELM_NAMESPACE', target: 'Both', refusal: null, updatedAt: T0 } as const;

beforeEach(() => {
  env.values = { HELM_NAMESPACE: 'apps', AWS_PROFILE: 'dev', PAGER: 'less' };
  withEnv({});
  env.scopes = [];
});

describe('EnvironmentSettings', () => {
  it("reads every cluster's variables, then the picked cluster's, closing any open form", async () => {
    render(<EnvironmentSettings />);
    expect(env.scopes.at(-1)).toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Add variable' }));

    await userEvent.click(screen.getByRole('button', { name: 'pick prod' }));
    expect(env.scopes.at(-1)).toBe('prod');
    expect(screen.queryByRole('textbox', { name: 'Variable name' })).not.toBeInTheDocument();
  });

  it('says when the scope has no variable, and nothing before the list answers', () => {
    const { rerender } = render(<EnvironmentSettings />);
    expect(screen.getByText('No variables.')).toBeInTheDocument();

    withEnv({ vars: undefined });
    rerender(<EnvironmentSettings />);
    expect(screen.queryByText('No variables.')).not.toBeInTheDocument();
  });

  it('lists each variable, its name spelled out and its value masked, with the commands it reaches', async () => {
    env.values.HELM_NAMESPACE = 'apps\u200b';
    withEnv({
      vars: [
        helm,
        { name: 'AWS_PROFILE', target: 'Outside', refusal: null, updatedAt: T0 },
        { name: 'PAGER', target: 'Sandbox', refusal: null, updatedAt: T0 },
      ],
    });
    render(<EnvironmentSettings />);
    const rows = within(screen.getByRole('list', { name: 'Variables' })).getAllByRole('listitem');
    expect(rows[0]).toHaveTextContent(`HELM_NAMESPACE=${MASK}`);
    await userEvent.click(within(rows[0]).getByRole('button', { name: 'Show the value of HELM_NAMESPACE' }));
    expect(rows[0]).toHaveTextContent('HELM_NAMESPACE=apps\\u{200B}');
    expect(rows[0]).toHaveTextContent('All commands');
    expect(rows[1]).toHaveTextContent('Commands outside the sandbox');
    expect(rows[2]).toHaveTextContent('Sandboxed commands');
  });

  it('adds a variable for the commands picked, saying a value is no secret, and closes once it is taken', async () => {
    const user = userEvent.setup();
    render(<EnvironmentSettings />);
    await user.click(screen.getByRole('button', { name: 'Add variable' }));
    expect(screen.getByRole('button', { name: 'Add variable' })).toBeDisabled();
    expect(screen.getByText(/Not a secret/)).toHaveTextContent('any command can print it');
    const name = screen.getByRole('textbox', { name: 'Variable name' });
    const value = screen.getByRole('textbox', { name: 'Variable value' });
    expectCodeText(name);
    expectCodeText(value);
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();

    await user.type(name, 'AWS_PROFILE');
    await user.type(value, 'dev');
    expect(screen.getByRole('combobox', { name: 'Given to' })).toHaveTextContent('All commands');
    await user.click(screen.getByRole('combobox', { name: 'Given to' }));
    await user.click(await screen.findByRole('option', { name: 'Commands outside the sandbox' }));
    await user.click(screen.getByRole('button', { name: 'Save' }));

    expect(env.current.set).toHaveBeenCalledWith('AWS_PROFILE', 'dev', 'Outside');
    expect(screen.queryByRole('textbox', { name: 'Variable name' })).not.toBeInTheDocument();
  });

  it("keeps the form open with the refusal's reason, which closes with it", async () => {
    withEnv({ set: vi.fn(async () => 'Kubetail sets PATH itself.') });
    render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Add variable' }));
    await userEvent.type(screen.getByRole('textbox', { name: 'Variable name' }), 'PATH');
    await userEvent.click(screen.getByRole('button', { name: 'Save' }));

    expect(screen.getByRole('textbox', { name: 'Variable name' })).toBeInTheDocument();
    expect(screen.getByText('Kubetail sets PATH itself.')).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('textbox', { name: 'Variable name' })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Add variable' }));
    expect(screen.queryByText('Kubetail sets PATH itself.')).not.toBeInTheDocument();
  });

  it('edits a variable in place, its name fixed and its commands kept', async () => {
    withEnv({ vars: [{ ...helm, target: 'Sandbox' }] });
    render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Edit' }));

    expect(screen.getByRole('textbox', { name: 'Variable name' })).toBeDisabled();
    const value = screen.getByRole('textbox', { name: 'Variable value' });
    await waitFor(() => expect(value).toHaveValue('apps'));
    await userEvent.clear(value);
    await userEvent.type(value, 'web');
    await userEvent.click(screen.getByRole('button', { name: 'Save' }));

    expect(env.current.set).toHaveBeenCalledWith('HELM_NAMESPACE', 'web', 'Sandbox');
  });

  it('closes the form of a variable removed elsewhere', async () => {
    withEnv({ vars: [helm] });
    const { rerender } = render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Edit' }));
    expect(screen.getByRole('button', { name: 'Add variable' })).toBeDisabled();

    withEnv({ vars: [] });
    rerender(<EnvironmentSettings />);

    expect(screen.queryByRole('textbox', { name: 'Variable value' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Add variable' })).toBeEnabled();
  });

  // The list carries no value: its updatedAt alone says another window changed it.
  it('reopens an edit, reading the value again, when another window changes the value alone', async () => {
    withEnv({ vars: [helm] });
    const { rerender } = render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Edit' }));
    const value = screen.getByRole('textbox', { name: 'Variable value' });
    await waitFor(() => expect(value).toHaveValue('apps'));

    env.values.HELM_NAMESPACE = 'web';
    withEnv({ vars: [{ ...helm, updatedAt: '2026-11-20T10:05:00Z' }] });
    rerender(<EnvironmentSettings />);
    await waitFor(() => expect(screen.getByRole('textbox', { name: 'Variable value' })).toHaveValue('web'));
    await userEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect(env.current.set).toHaveBeenCalledWith('HELM_NAMESPACE', 'web', 'Both');
  });

  it('hides a shown value once another window changes it', async () => {
    withEnv({ vars: [helm] });
    const { rerender } = render(<EnvironmentSettings />);
    const row = () => within(screen.getByRole('list', { name: 'Variables' })).getByRole('listitem');
    await userEvent.click(screen.getByRole('button', { name: 'Show the value of HELM_NAMESPACE' }));
    await waitFor(() => expect(row()).toHaveTextContent('HELM_NAMESPACE=apps'));

    withEnv({ vars: [{ ...helm, updatedAt: '2026-11-20T10:05:00Z' }] });
    rerender(<EnvironmentSettings />);
    expect(row()).toHaveTextContent(`HELM_NAMESPACE=${MASK}`);
  });

  it('drops a value read that ends after its form closed', async () => {
    let answer!: (read: { value: string }) => void;
    withEnv({
      vars: [helm],
      readValue: vi.fn(
        () =>
          new Promise<{ value: string }>((resolve) => {
            answer = resolve;
          }),
      ),
    });
    render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Edit' }));
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await act(async () => answer({ value: 'apps' }));
    expect(screen.queryByRole('textbox', { name: 'Variable value' })).not.toBeInTheDocument();
  });

  it('reports a value read that throws after its form closed, and shows nothing', async () => {
    let fail!: (err: Error) => void;
    withEnv({
      vars: [helm],
      readValue: vi.fn(
        () =>
          new Promise<never>((_, reject) => {
            fail = reject;
          }),
      ),
    });
    const reported: AppError[] = [];
    const stop = onError((e) => reported.push(e));
    render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Edit' }));
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await act(async () => fail(new Error('boom')));
    stop();
    expect(reported.map((e) => e.message)).toEqual(['boom']);
    expect(screen.queryByText(UNREADABLE)).not.toBeInTheDocument();
  });

  it('says so when the reader throws before it answers, and saves nothing', async () => {
    withEnv({
      vars: [helm],
      readValue: vi.fn(() => {
        throw new Error('boom');
      }),
    });
    render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Edit' }));
    expect(await screen.findByText(UNREADABLE)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
  });

  it('says so when reading the value throws, and saves nothing', async () => {
    withEnv({ vars: [helm], readValue: vi.fn(() => Promise.reject(new Error('boom'))) });
    render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Edit' }));
    expect(await screen.findByText(UNREADABLE)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
  });

  it('holds an edit until its value is read, and says when it cannot be', async () => {
    env.values = {};
    withEnv({ vars: [helm] });
    render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Edit' }));
    expect(await screen.findByText('That variable is not set.')).toBeInTheDocument();
    expect(screen.getByRole('textbox', { name: 'Variable value' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
  });

  it('removes a variable, and shows a refused remove', async () => {
    withEnv({ vars: [helm], removeError: 'That variable is not set.' });
    render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Remove' }));

    expect(env.current.remove).toHaveBeenCalledWith('HELM_NAMESPACE');
    expect(screen.getByText('That variable is not set.')).toBeInTheDocument();
  });

  it('keeps a value across lines', async () => {
    const user = userEvent.setup();
    render(<EnvironmentSettings />);
    await user.click(screen.getByRole('button', { name: 'Add variable' }));
    await user.type(screen.getByRole('textbox', { name: 'Variable name' }), 'CERT');
    await user.type(screen.getByRole('textbox', { name: 'Variable value' }), 'a{Enter}b');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    expect(env.current.set).toHaveBeenCalledWith('CERT', 'a\nb', 'Both');
  });

  it('holds Edit while a form is open, so nothing typed is dropped', async () => {
    withEnv({ vars: [helm] });
    render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Add variable' }));
    expect(screen.getByRole('button', { name: 'Edit' })).toBeDisabled();
  });

  it('says why the list could not be read', () => {
    withEnv({ vars: undefined, loadError: 'no app.db\u{202E}' });
    render(<EnvironmentSettings />);
    expect(screen.getByText('no app.db', { exact: false })).toHaveTextContent('no app.db\\u{202E}');
  });

  it('holds the buttons while a change is in flight', () => {
    withEnv({ vars: [helm], changing: true });
    render(<EnvironmentSettings />);
    expect(screen.getByRole('button', { name: 'Edit' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Remove' })).toBeDisabled();
  });

  it('holds Cancel while a save is in flight, since its answer closes the form', async () => {
    const { rerender } = render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Add variable' }));
    withEnv({ changing: true });
    rerender(<EnvironmentSettings />);
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled();
  });

  it('refuses to add a name already listed', async () => {
    withEnv({ vars: [{ ...helm, name: 'EDITOR' }] });
    render(<EnvironmentSettings />);
    await userEvent.click(screen.getByRole('button', { name: 'Add variable' }));
    await userEvent.type(screen.getByRole('textbox', { name: 'Variable name' }), 'EDITOR');

    expect(screen.getByText(/is already listed\. Edit it instead\./)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
  });

  it('draws a refused variable on its own row with its reason, and removes it', async () => {
    withEnv({
      vars: [
        {
          name: 'LD_PRELOAD',
          target: 'Both',
          refusal: 'LD_PRELOAD changes how\u200b a program starts.',
          updatedAt: T0,
        },
      ],
    });
    render(<EnvironmentSettings />);
    const row = within(screen.getByRole('list', { name: 'Variables' })).getByRole('listitem');
    expect(row).toHaveTextContent(`LD_PRELOAD=${MASK}`);
    expect(row).toHaveTextContent('Not given to any command: LD_PRELOAD changes how\\u{200B} a program starts.');
    expect(row).not.toHaveTextContent('All commands');

    await userEvent.click(within(row).getByRole('button', { name: 'Remove' }));
    expect(env.current.remove).toHaveBeenCalledWith('LD_PRELOAD');
  });
});
