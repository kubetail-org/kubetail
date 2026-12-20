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

import { fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { stackColumnListRows } from '@/test-utils';

import { ColumnList, type PickerColumn } from './column-list';

const COLUMNS: PickerColumn[] = [
  { key: 'name', header: 'Name', shown: true, hideable: false },
  { key: 'status', header: 'Status', shown: true, hideable: true },
  { key: 'node', header: 'No​de', shown: false, hideable: true },
];

function renderList(props: Partial<ComponentProps<typeof ColumnList>> = {}) {
  const user = userEvent.setup();
  render(<ColumnList columns={COLUMNS} onToggle={vi.fn()} onReorder={vi.fn()} {...props} />);
  return user;
}

afterEach(() => vi.restoreAllMocks());

describe('ColumnList', () => {
  it('lists the columns in order, checks the shown ones and reports a toggle', async () => {
    const onToggle = vi.fn();
    const user = renderList({ onToggle });

    const [name, status, node] = screen.getAllByRole('checkbox');
    expect(name).toBeChecked();
    expect(status).toBeChecked();
    expect(node).not.toBeChecked();

    await user.click(status);
    expect(onToggle).toHaveBeenLastCalledWith('status', false);
    await user.click(node);
    expect(onToggle).toHaveBeenLastCalledWith('node', true);
  });

  it('scrolls when its popup is shorter than the list', () => {
    renderList();
    expect(screen.getByTestId('column-list')).toHaveClass('overflow-y-auto');
  });

  // jsdom lays nothing out, so this pins the classes: a checkbox's hit area reaches 8px past it.
  it('pads its ends past a checkbox’s hit area, so a list that fits does not scroll', () => {
    renderList();
    expect(screen.getByTestId('column-list')).toHaveClass('-my-2', 'py-2');
  });

  it('keeps a column that cannot be hidden checked', async () => {
    const onToggle = vi.fn();
    const user = renderList({ onToggle });
    const [name] = screen.getAllByRole('checkbox');
    expect(name).toHaveAttribute('aria-disabled', 'true');
    await user.click(name);
    expect(onToggle).not.toHaveBeenCalled();
  });

  it('names a column through VisibleText', () => {
    renderList();
    expect(screen.getByText(/^No/)).toHaveTextContent('No\\u{200B}de');
  });

  it('moves a column from the keyboard, reporting the new order', async () => {
    stackColumnListRows(COLUMNS.map((c) => c.key));
    const onReorder = vi.fn();
    const user = renderList({ onReorder });

    screen.getByRole('button', { name: 'Move Name' }).focus();
    await user.keyboard(' ');
    await user.keyboard('{ArrowDown}');
    await user.keyboard(' ');
    expect(onReorder).toHaveBeenCalledWith(['status', 'name', 'node']);
  });

  it('moves a column dragged by its handle, reporting the new order', () => {
    stackColumnListRows(COLUMNS.map((c) => c.key));
    const onReorder = vi.fn();
    renderList({ onReorder });

    const handle = screen.getByRole('button', { name: 'Move Status' });
    // dnd-kit swallows clicks for 50ms after a drag; run that out, or the next test's click is lost.
    vi.useFakeTimers({ toFake: ['setTimeout'] });
    fireEvent.pointerDown(handle, { isPrimary: true, button: 0, clientX: 4, clientY: 36 });
    fireEvent.pointerMove(document, { isPrimary: true, clientX: 4, clientY: 12 });
    fireEvent.pointerUp(document, { isPrimary: true, clientX: 4, clientY: 12 });
    vi.runAllTimers();
    vi.useRealTimers();
    expect(onReorder).toHaveBeenCalledWith(['status', 'name', 'node']);
  });

  it('reports nothing for a column dropped where it was', async () => {
    stackColumnListRows(COLUMNS.map((c) => c.key));
    const onReorder = vi.fn();
    const user = renderList({ onReorder });
    screen.getByRole('button', { name: 'Move Status' }).focus();
    await user.keyboard(' ');
    await user.keyboard(' ');
    expect(onReorder).not.toHaveBeenCalled();
  });
});
