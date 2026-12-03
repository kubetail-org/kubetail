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

import type { EnvVarShellCandidate } from '@/lib/env-vars';

const { shell } = vi.hoisted(() => ({
  shell: {
    candidates: undefined as EnvVarShellCandidate[] | undefined,
    loadError: null as string | null,
    importing: false,
    readValue: vi.fn((name: string) => Promise.resolve({ value: name === 'EDITOR' ? 'vi' : 'apps' })),
    importNames: vi.fn<(names: string[]) => Promise<string | null>>(),
    mounts: 0,
  },
}));
vi.mock('@/lib/env-vars', async () => {
  const { useEffect } = await import('react');
  return {
    useEnvVarImport: () => {
      useEffect(() => {
        shell.mounts += 1;
      }, []);
      return shell;
    },
  };
});

const { SandboxShellImport } = await import('./sandbox-shell-import');

beforeEach(() => {
  shell.candidates = [{ name: 'EDITOR' }, { name: 'HELM_NAMESPACE' }];
  shell.loadError = null;
  shell.importing = false;
  shell.importNames = vi.fn().mockResolvedValue(null);
  shell.mounts = 0;
});

function renderOpen(onImported = vi.fn(), onOpenChange = vi.fn()) {
  render(<SandboxShellImport open onOpenChange={onOpenChange} onImported={onImported} />);
  return screen.getByRole('dialog', { name: 'Import from shell' });
}

describe('SandboxShellImport', () => {
  it('lists what the shell offers, names through VisibleText and values masked, with nothing ticked', async () => {
    const dialog = renderOpen();
    const boxes = within(dialog).getAllByRole('checkbox');
    expect(boxes.map((b) => b.getAttribute('aria-checked'))).toEqual(['false', 'false']);
    expect(within(dialog).getByRole('checkbox', { name: 'HELM_NAMESPACE' })).toBeInTheDocument();
    expect(within(dialog).queryByText('vi')).not.toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole('button', { name: 'Show the value of EDITOR' }));
    expect(within(dialog).getByText('vi')).toBeInTheDocument();
    expect(shell.readValue).toHaveBeenCalledWith('EDITOR');
    expect(boxes.map((b) => b.getAttribute('aria-checked'))).toEqual(['false', 'false']);
    expect(within(dialog).getByRole('button', { name: 'Import' })).toBeDisabled();
  });

  it('says the shell reads only its startup places, and how to add a folder', () => {
    const dialog = renderOpen();
    expect(
      within(dialog).getByText(/Shell startup reads only the places under Folders, Login shell/),
    ).toBeInTheDocument();
  });

  it('reads the shell only while it is open', () => {
    render(<SandboxShellImport open={false} onOpenChange={vi.fn()} onImported={vi.fn()} />);
    expect(shell.mounts).toBe(0);
  });

  it('imports the names ticked, then closes and says so', async () => {
    const onImported = vi.fn();
    const onOpenChange = vi.fn();
    const dialog = renderOpen(onImported, onOpenChange);
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'EDITOR' }));
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import' }));
    expect(shell.importNames).toHaveBeenCalledWith(['EDITOR']);
    expect(onImported).toHaveBeenCalled();
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it('leaves out a name unticked again', async () => {
    const dialog = renderOpen();
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'EDITOR' }));
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'HELM_NAMESPACE' }));
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'EDITOR' }));
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import' }));
    expect(shell.importNames).toHaveBeenCalledWith(['HELM_NAMESPACE']);
  });

  it('holds Cancel while an import is in flight', () => {
    shell.importing = true;
    const dialog = renderOpen();
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeDisabled();
  });

  it('lets an import sent from a dismissed opening close no later one', async () => {
    let answer!: (refusal: string | null) => void;
    shell.importNames = vi.fn(
      () =>
        new Promise<string | null>((resolve) => {
          answer = resolve;
        }),
    );
    const onImported = vi.fn();
    const onOpenChange = vi.fn();
    const { rerender } = render(<SandboxShellImport open onOpenChange={onOpenChange} onImported={onImported} />);
    await userEvent.click(screen.getByRole('checkbox', { name: 'EDITOR' }));
    await userEvent.click(screen.getByRole('button', { name: 'Import' }));

    rerender(<SandboxShellImport open={false} onOpenChange={onOpenChange} onImported={onImported} />);
    rerender(<SandboxShellImport open onOpenChange={onOpenChange} onImported={onImported} />);
    await act(async () => answer(null));

    expect(onImported).toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  it('keeps the dialog open with the refusal', async () => {
    shell.importNames = vi.fn().mockResolvedValue('The list holds at most 100 variables.');
    const onOpenChange = vi.fn();
    const dialog = renderOpen(vi.fn(), onOpenChange);
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'EDITOR' }));
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import' }));
    expect(await within(dialog).findByText('The list holds at most 100 variables.')).toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  it('says when the shell is being read, offers nothing, or did not answer', () => {
    shell.candidates = undefined;
    const { rerender } = render(<SandboxShellImport open onOpenChange={vi.fn()} onImported={vi.fn()} />);
    expect(screen.getByText('Reading your shell…')).toBeInTheDocument();

    shell.candidates = [];
    rerender(<SandboxShellImport open onOpenChange={vi.fn()} onImported={vi.fn()} />);
    expect(screen.getByText('Your shell exports nothing Kubetail can add.')).toBeInTheDocument();

    shell.candidates = undefined;
    shell.loadError = 'Your shell did not answer: timeout.';
    rerender(<SandboxShellImport open onOpenChange={vi.fn()} onImported={vi.fn()} />);
    expect(screen.getByText('Your shell did not answer: timeout.')).toBeInTheDocument();
  });
});
