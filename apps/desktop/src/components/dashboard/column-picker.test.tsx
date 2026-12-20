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
import type { ComponentProps } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { ColumnPicker } from './column-picker';

const COLUMNS = [
  { key: 'name', header: 'Name', shown: true, hideable: false },
  { key: 'status', header: 'Status', shown: true, hideable: true },
  { key: 'node', header: 'No​de', shown: false, hideable: true },
];

async function open(props: Partial<ComponentProps<typeof ColumnPicker>> = {}) {
  const user = userEvent.setup();
  render(
    <ColumnPicker
      columns={COLUMNS}
      onToggle={vi.fn()}
      onReorder={vi.fn()}
      onReset={vi.fn()}
      changed={false}
      {...props}
    />,
  );
  await user.click(screen.getByRole('button', { name: 'Columns' }));
  return user;
}

afterEach(() => vi.restoreAllMocks());

describe('ColumnPicker', () => {
  it('opens the columns, checks the shown ones and reports a toggle', async () => {
    const onToggle = vi.fn();
    const user = await open({ onToggle });

    const [name, status, node] = await screen.findAllByRole('checkbox');
    expect(name).toBeChecked();
    expect(status).toBeChecked();
    expect(node).not.toBeChecked();

    await user.click(status);
    expect(onToggle).toHaveBeenLastCalledWith('status', false);
    await user.click(node);
    expect(onToggle).toHaveBeenLastCalledWith('node', true);
  });

  // A window shorter than the list: the header stays, the rows scroll.
  it('holds the popup to the height it has and scrolls the list', async () => {
    await open();
    const list = screen.getByTestId('column-list');
    expect(list).toHaveClass('overflow-y-auto');
    expect(list.parentElement).toHaveClass('max-h-(--available-height)');
  });

  it('resets only once something differs from the defaults', async () => {
    const onReset = vi.fn();
    const user = await open({ onReset, changed: true });
    await user.click(screen.getByRole('button', { name: 'Reset' }));
    expect(onReset).toHaveBeenCalled();
  });

  it('disables Reset with nothing to reset', async () => {
    await open();
    expect(await screen.findByRole('button', { name: 'Reset' })).toBeDisabled();
  });
});
