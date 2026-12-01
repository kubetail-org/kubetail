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

import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { type AppError, onError } from '@/lib/error-bus';

import { MASK, MaskedValue, UNREADABLE } from './masked-value';

describe('MaskedValue', () => {
  it('reads the value only to show it, and drops it on Hide', async () => {
    const read = vi.fn().mockResolvedValue({ value: 'hvs.opaque' });
    render(<MaskedValue name="VAULT_TOKEN" read={read} />);
    expect(screen.getByText(MASK)).toBeInTheDocument();
    expect(read).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole('button', { name: 'Show the value of VAULT_TOKEN' }));
    expect(screen.getByText('hvs.opaque')).toBeInTheDocument();
    expect(screen.queryByText(MASK)).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: 'Hide the value of VAULT_TOKEN' }));
    expect(screen.queryByText('hvs.opaque')).not.toBeInTheDocument();

    // Shown again, it is read again.
    await userEvent.click(screen.getByRole('button', { name: 'Show the value of VAULT_TOKEN' }));
    expect(read).toHaveBeenCalledTimes(2);
  });

  it('holds the button while the value is read', async () => {
    let answer!: (shown: { value: string }) => void;
    const read = vi.fn(
      () =>
        new Promise<{ value: string }>((resolve) => {
          answer = resolve;
        }),
    );
    render(<MaskedValue name="EDITOR" read={read} />);
    await userEvent.click(screen.getByRole('button', { name: 'Show the value of EDITOR' }));
    expect(screen.getByRole('button', { name: 'Show the value of EDITOR' })).toBeDisabled();
    answer({ value: 'vi' });
    expect(await screen.findByRole('button', { name: 'Hide the value of EDITOR' })).toBeEnabled();
  });

  it('says why a value could not be read, still masked', async () => {
    render(<MaskedValue name="EDITOR" read={() => Promise.resolve({ error: 'That variable is not set.' })} />);
    await userEvent.click(screen.getByRole('button', { name: 'Show the value of EDITOR' }));
    expect(screen.getByText('That variable is not set.')).toBeInTheDocument();
    expect(screen.getByText(MASK)).toBeInTheDocument();
  });

  it('says so, reports it and holds no button when a read throws', async () => {
    const reported: AppError[] = [];
    const stop = onError((e) => reported.push(e));
    render(<MaskedValue name="EDITOR" read={() => Promise.reject(new Error('boom'))} />);
    await userEvent.click(screen.getByRole('button', { name: 'Show the value of EDITOR' }));
    stop();
    expect(screen.getByText(UNREADABLE)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Show the value of EDITOR' })).toBeEnabled();
    expect(reported.map((e) => e.message)).toEqual(['boom']);
  });

  it('masks every value at one length', () => {
    const { container } = render(<MaskedValue name="A" read={vi.fn()} />);
    expect(container.textContent).toBe(MASK);
  });

  it('draws a shown value through VisibleText', async () => {
    const value = 'a​b';
    render(<MaskedValue name="NOTE" read={() => Promise.resolve({ value })} />);
    await userEvent.click(screen.getByRole('button', { name: 'Show the value of NOTE' }));
    expect(screen.getByTitle('An invisible character')).toBeInTheDocument();
  });

  it('reads nothing while disabled', async () => {
    const read = vi.fn();
    render(<MaskedValue name="EDITOR" read={read} disabled />);
    await userEvent.click(screen.getByRole('button', { name: 'Show the value of EDITOR' }));
    expect(read).not.toHaveBeenCalled();
  });
});
