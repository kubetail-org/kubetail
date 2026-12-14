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

import { MASK } from '@/components/primitives/masked-value';
import type { EnvVar } from '@/lib/env-vars';
import { SelectSettingsTab } from '@/lib/settings-tab';

// The time every fixture's variable was last written.
const T0 = '2026-11-20T10:00:00Z';

const { env, shellImport } = vi.hoisted(() => ({
  env: {
    vars: [] as EnvVar[] | undefined,
    loadError: null as string | null,
    scopes: [] as (string | null)[],
    reload: vi.fn(),
    values: new Map<string, string>(),
  },
  shellImport: { open: false, onImported: () => {} },
}));
vi.mock('@/lib/env-vars', () => ({
  useEnvVars: (clusterID: string | null) => {
    env.scopes.push(clusterID);
    return {
      vars: env.vars,
      loadError: env.loadError,
      reload: env.reload,
      readValue: (name: string) => Promise.resolve({ value: env.values.get(name) ?? '' }),
    };
  },
}));
vi.mock('./sandbox-shell-import', () => ({
  SandboxShellImport: ({ open, onImported }: { open: boolean; onImported: () => void }) => {
    shellImport.open = open;
    shellImport.onImported = onImported;
    return null;
  },
}));

const { SandboxEnvironment } = await import('./sandbox-environment');

beforeEach(() => {
  env.vars = [];
  env.loadError = null;
  env.scopes = [];
  env.reload = vi.fn();
  shellImport.open = false;
});

describe('SandboxEnvironment', () => {
  // Placeholder: these rows are static until the Local Server serves the run's environment.
  it("lists the variables from the shell and Kubetail's own, marked as coming soon", () => {
    render(<SandboxEnvironment />);
    const group = screen.getByRole('group', { name: 'Environment' });
    expect(screen.getByText('From your shell').closest('li')).toHaveTextContent('PATHLANGTZ');
    expect(screen.getByText('Set by Kubetail').closest('li')).toHaveTextContent('TERM=dumb');
    expect(within(group).getByText('Coming soon')).toBeInTheDocument();
  });

  it("imports from the shell, then asks for every cluster's list again", async () => {
    render(<SandboxEnvironment />);
    expect(shellImport.open).toBe(false);
    await userEvent.click(screen.getByRole('button', { name: 'Import from shell' }));
    expect(shellImport.open).toBe(true);
    act(() => shellImport.onImported());
    expect(env.reload).toHaveBeenCalled();
  });

  it('lists the variables never passed', async () => {
    render(<SandboxEnvironment />);
    await userEvent.click(screen.getByRole('button', { name: 'Never passed' }));
    const list = await screen.findByRole('list', { name: 'Never passed' });
    expect(within(list).getByText('SSH_AUTH_SOCK')).toBeInTheDocument();
  });

  it("lists every cluster's variables a sandboxed command gets, values masked, with nothing to edit", async () => {
    env.vars = [
      { name: 'HELM_NAMESPACE', target: 'Both', refusal: null, updatedAt: T0 },
      { name: 'PAGER', target: 'Sandbox', refusal: null, updatedAt: T0 },
      { name: 'AWS_PROFILE', target: 'Outside', refusal: null, updatedAt: T0 },
      { name: 'LD_PRELOAD', target: 'Both', refusal: 'LD_PRELOAD changes how a program starts.', updatedAt: T0 },
    ];
    env.values.set('HELM_NAMESPACE', 'apps\u200b');
    render(<SandboxEnvironment />);
    expect(env.scopes).toEqual([null]);
    const rows = within(screen.getByRole('list', { name: 'Custom' })).getAllByRole('listitem');
    expect(rows.map((r) => r.textContent)).toEqual([`HELM_NAMESPACE=${MASK}`, `PAGER=${MASK}`]);
    await userEvent.click(screen.getByRole('button', { name: 'Show the value of HELM_NAMESPACE' }));
    expect(rows[0]).toHaveTextContent('HELM_NAMESPACE=apps\\u{200B}');
    expect(screen.getByText(/^For every cluster\./)).toHaveTextContent("A chat's cluster may add its own.");
    expect(screen.queryByRole('button', { name: 'Remove' })).not.toBeInTheDocument();
  });

  it('says when there is none, and neither before the list answers', () => {
    const { rerender } = render(<SandboxEnvironment />);
    expect(screen.getByText(/^None for every cluster\./)).toBeInTheDocument();

    env.vars = undefined;
    rerender(<SandboxEnvironment />);
    expect(screen.queryByText(/^None for every cluster\./)).not.toBeInTheDocument();
  });

  it('says why the variables could not be read', () => {
    env.vars = undefined;
    env.loadError = 'no app.db';
    render(<SandboxEnvironment />);
    expect(screen.getByText('no app.db')).toBeInTheDocument();
  });

  it('sends the user to the Environment tab to edit them', async () => {
    const selectTab = vi.fn();
    render(
      <SelectSettingsTab value={selectTab}>
        <SandboxEnvironment />
      </SelectSettingsTab>,
    );
    await userEvent.click(screen.getByRole('button', { name: 'Edit variables' }));
    expect(selectTab).toHaveBeenCalledWith('Environment');
  });
});
