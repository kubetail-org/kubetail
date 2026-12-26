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
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  MAC_USER_AGENT,
  NON_MAC_USER_AGENT,
  expectCodeText,
  restoreUserAgent,
  setUserAgent,
  stackColumnListRows,
} from '@/test-utils';

import { type ColumnChoices, DEFAULT_CHOICES, PICKABLE_COLUMNS } from './columns';
import { LogViewerToolbar, type LogViewerToolbarProps } from './toolbar';

function renderToolbar(over: Partial<LogViewerToolbarProps> = {}) {
  const props: LogViewerToolbarProps = {
    loading: false,
    paused: false,
    columnChoices: DEFAULT_CHOICES,
    timestamps: {
      savedTimezone: 'UTC',
      systemTimezone: 'UTC',
      settings: { timezone: 'UTC', format: 'ISO_8601', precision: 3 },
      changed: false,
      choose: vi.fn(),
      reset: vi.fn(),
    },
    wrap: false,
    grep: '(?i)error',
    onJumpTo: vi.fn(),
    onStart: vi.fn(),
    onEnd: vi.fn(),
    onPausedChange: vi.fn(),
    onColumnChoicesChange: vi.fn(),
    onWrapChange: vi.fn(),
    onGrepChange: vi.fn(),
    ...over,
  };
  render(<LogViewerToolbar {...props} />);
  return props;
}

const button = (name: string) => screen.getByRole('button', { name });

afterEach(() => vi.restoreAllMocks());

describe('LogViewerToolbar', () => {
  it("turns off the webview's suggestions in the grep box", () => {
    renderToolbar();
    expectCodeText(screen.getByRole('textbox', { name: 'Search' }));
  });

  it('jumps to the start and the end', async () => {
    const props = renderToolbar();
    await userEvent.click(button('Jump to the start'));
    expect(props.onStart).toHaveBeenCalledOnce();
    await userEvent.click(button('Jump to the end'));
    expect(props.onEnd).toHaveBeenCalledOnce();
  });

  it('jumps to a time picked in its popover', async () => {
    const props = renderToolbar();
    await userEvent.click(button('Jump to a time'));
    await userEvent.click(button('5'));
    expect(props.onJumpTo).toHaveBeenCalledOnce();
  });

  it('offers Pause while playing and Play while paused', async () => {
    const playing = renderToolbar();
    await userEvent.click(button('Pause'));
    expect(playing.onPausedChange).toHaveBeenCalledWith(true);
  });

  it('plays again from paused', async () => {
    const paused = renderToolbar({ paused: true });
    expect(screen.queryByRole('button', { name: 'Pause' })).not.toBeInTheDocument();
    await userEvent.click(button('Play'));
    expect(paused.onPausedChange).toHaveBeenCalledWith(false);
  });

  it('disables every control while loading', () => {
    renderToolbar({ loading: true });
    ['Jump to a time', 'Jump to the start', 'Pause', 'Jump to the end', 'View'].forEach((name) =>
      expect(button(name)).toBeDisabled(),
    );
  });

  it('lists every column but the message, and no position, then Wrap', async () => {
    renderToolbar();
    await userEvent.click(button('View'));
    const boxes = await screen.findAllByRole('checkbox');
    expect(boxes.map((box) => box.getAttribute('aria-label') ?? box.closest('label')?.textContent)).toEqual([
      'Timestamp',
      'Dot',
      'Pod',
      'Container',
      'Node',
      'Region',
      'Zone',
      'OS',
      'Arch',
      'Wrap',
    ]);
    expect(screen.getByRole('checkbox', { name: 'Timestamp' })).toBeChecked();
    expect(screen.getByRole('checkbox', { name: 'Pod' })).not.toBeChecked();
  });

  it('shows and hides a column where it sits, keeping the order', async () => {
    const order = ['Node', 'Dot', ...PICKABLE_COLUMNS.filter((col) => col !== 'Node' && col !== 'Dot')] as const;
    const props = renderToolbar({ columnChoices: { order, shown: ['Dot', 'Timestamp'] } });
    await userEvent.click(button('View'));
    await userEvent.click(await screen.findByRole('checkbox', { name: 'Node' }));
    expect(props.onColumnChoicesChange).toHaveBeenLastCalledWith<[ColumnChoices]>({
      order,
      shown: ['Dot', 'Timestamp', 'Node'],
    });
    await userEvent.click(screen.getByRole('checkbox', { name: 'Dot' }));
    expect(props.onColumnChoicesChange).toHaveBeenLastCalledWith<[ColumnChoices]>({ order, shown: ['Timestamp'] });
  });

  it('lists every column in the order, shown or hidden, each with a handle, and not the message', async () => {
    const order = [
      'Pod',
      'Zone',
      'Timestamp',
      ...PICKABLE_COLUMNS.filter((col) => !['Pod', 'Zone', 'Timestamp'].includes(col)),
    ];
    renderToolbar({ columnChoices: { order: order as ColumnChoices['order'], shown: ['Timestamp', 'Pod'] } });
    await userEvent.click(button('View'));
    const rows = [...screen.getByTestId('column-list').querySelectorAll<HTMLElement>('[data-column]')];
    expect(rows.map((row) => row.dataset.column)).toEqual(order);
    expect(screen.getByRole('checkbox', { name: 'Zone' })).not.toBeChecked();
    expect(screen.getByRole('button', { name: 'Move Zone' })).toBeInTheDocument();
    expect(screen.queryByRole('checkbox', { name: 'Message' })).toBeNull();
  });

  it('moves a column from the keyboard', async () => {
    const props = renderToolbar();
    await userEvent.click(button('View'));
    stackColumnListRows(PICKABLE_COLUMNS);
    screen.getByRole('button', { name: 'Move Timestamp' }).focus();
    await userEvent.keyboard(' ');
    await userEvent.keyboard('{ArrowDown}');
    await userEvent.keyboard(' ');
    expect(props.onColumnChoicesChange).toHaveBeenLastCalledWith<[ColumnChoices]>({
      order: ['Dot', 'Timestamp', ...PICKABLE_COLUMNS.slice(2)],
      shown: DEFAULT_CHOICES.shown,
    });
  });

  it('moves a hidden column dragged by its handle', async () => {
    const props = renderToolbar();
    await userEvent.click(button('View'));
    stackColumnListRows(PICKABLE_COLUMNS);
    // dnd-kit swallows clicks for 50ms after a drag; run that out, or the next test's click is lost.
    vi.useFakeTimers({ toFake: ['setTimeout'] });
    fireEvent.pointerDown(button('Move Pod'), { isPrimary: true, button: 0, clientX: 4, clientY: 60 });
    fireEvent.pointerMove(document, { isPrimary: true, clientX: 4, clientY: 12 });
    fireEvent.pointerUp(document, { isPrimary: true, clientX: 4, clientY: 12 });
    vi.runAllTimers();
    vi.useRealTimers();
    expect(props.onColumnChoicesChange).toHaveBeenLastCalledWith<[ColumnChoices]>({
      order: ['Pod', 'Timestamp', 'Dot', ...PICKABLE_COLUMNS.slice(3)],
      shown: DEFAULT_CHOICES.shown,
    });
  });

  it('writes the timestamps between the columns and the options', async () => {
    renderToolbar();
    await userEvent.click(button('View'));
    expect(button('View').ownerDocument.body).toHaveTextContent(
      /Columns.*Timestamp.*UTC.*ISO 8601.*Milliseconds.*Options/,
    );
  });

  it('toggles wrap', async () => {
    const props = renderToolbar();
    await userEvent.click(button('View'));
    await userEvent.click(await screen.findByRole('checkbox', { name: 'Wrap' }));
    expect(props.onWrapChange).toHaveBeenCalledWith(true);
  });

  describe('the grep box', () => {
    const box = () => screen.getByRole('textbox', { name: 'Search' });

    it('starts with the grep in effect and submits a new one on Enter', async () => {
      const props = renderToolbar();
      expect(box()).toHaveValue('error');
      await userEvent.clear(box());
      await userEvent.type(box(), 'warn|fail');
      expect(props.onGrepChange).not.toHaveBeenCalled();
      await userEvent.type(box(), '{Enter}');
      expect(props.onGrepChange).toHaveBeenCalledWith('(?i)warn|fail');
    });

    it.each([
      ['(?i)panic', 'panic'],
      ['panic', '(?-i)panic'],
      ['Panic', 'Panic'],
    ])('seeds the box with the grep %j as the text %j', (grep, text) => {
      renderToolbar({ grep });
      expect(box()).toHaveValue(text);
    });

    it.each([
      ['error', '(?i)error'],
      ['Error', 'Error'],
      ['\\S+error', '(?i)\\S+error'],
      ['(?-i)error', '(?-i)error'],
    ])('submits the text %j as the grep %j', (text, grep) => {
      const props = renderToolbar({ grep: '' });
      fireEvent.change(box(), { target: { value: text } });
      fireEvent.keyDown(box(), { key: 'Enter' });
      expect(props.onGrepChange).toHaveBeenCalledWith(grep);
    });

    it('submits the grep in effect for text that runs as it', () => {
      const props = renderToolbar({ grep: 'panic' });
      expect(box()).toHaveValue('(?-i)panic');
      fireEvent.keyDown(box(), { key: 'Enter' });
      expect(props.onGrepChange).toHaveBeenCalledWith('panic');
    });

    it('says how it treats case', () => {
      renderToolbar();
      expect(box()).toHaveAttribute('title', 'Ignores case unless the text has a capital letter');
    });

    it('leaves Enter to an input method composing a character', () => {
      const props = renderToolbar();
      fireEvent.keyDown(box(), { key: 'Enter', isComposing: true });
      expect(props.onGrepChange).not.toHaveBeenCalled();
      fireEvent.keyDown(box(), { key: 'Enter' });
      expect(props.onGrepChange).toHaveBeenCalledWith('(?i)error');
    });

    it('submits an empty box as no grep', async () => {
      const props = renderToolbar();
      await userEvent.clear(box());
      await userEvent.type(box(), '{Enter}');
      expect(props.onGrepChange).toHaveBeenCalledWith('');
    });

    it("marks a refused grep's box, described by the caller's line", () => {
      render(<p id="refusal">missing closing ): `(a`</p>);
      renderToolbar({ grepErrorId: 'refusal' });
      expect(box()).toHaveAttribute('aria-invalid', 'true');
      expect(box()).toHaveAccessibleDescription('missing closing ): `(a`');
    });

    it('gives up its width in a narrow row, where every button keeps its own', () => {
      renderToolbar();
      expect(box()).toHaveClass('min-w-0', 'shrink');
      ['Jump to a time', 'Jump to the start', 'Pause', 'Jump to the end', 'View'].forEach((name) =>
        expect(button(name)).toHaveClass('shrink-0'),
      );
    });

    it("sits on the log window bar's tint", () => {
      renderToolbar();
      expect(button('View').parentElement).toHaveClass('bg-app-bar');
    });

    it("draws the caller's control after View", () => {
      renderToolbar({ end: <button type="button">Mine</button> });
      expect(button('View').nextElementSibling).toBe(button('Mine'));
    });

    it('is valid with no refusal', () => {
      renderToolbar();
      expect(box()).toHaveAttribute('aria-invalid', 'false');
    });
  });
  it("draws the filter's toggle first, with the class the toolbar's buttons take", () => {
    renderToolbar({
      filterToggle: (className) => (
        <button type="button" className={className}>
          Filter
        </button>
      ),
    });
    expect(button('Filter')).toHaveClass('hover:bg-app-bar-hover');
    expect(button('Filter').parentElement!.firstElementChild).toBe(button('Filter'));
    const rule = button('Filter').nextElementSibling!;
    expect(rule).toBe(screen.getByTestId('filter-separator'));
    expect(rule.nextElementSibling).toBe(button('Jump to a time'));
  });

  it('draws no rule without a filter toggle', () => {
    renderToolbar();
    expect(screen.queryByTestId('filter-separator')).toBeNull();
  });

  describe('in the bar layout', () => {
    const box = () => screen.getByRole('textbox', { name: 'Search' });

    it('draws the filter toggle before the jump, in the first column', () => {
      renderToolbar({
        layout: 'bar',
        filterToggle: (className) => (
          <button type="button" className={className}>
            Filter
          </button>
        ),
      });
      expect(button('Filter')).toHaveClass('rounded-full', 'hover:bg-app-bar-hover');
      const controls = button('Jump to a time').parentElement!;
      expect(controls.firstElementChild).toBe(button('Filter').parentElement);
      const rule = button('Filter').parentElement!.nextElementSibling!;
      expect(rule).toBe(screen.getByTestId('filter-separator'));
      expect(rule.nextElementSibling).toBe(button('Jump to a time'));
    });

    it("draws the bar's buttons round, washed as the app bar's are where they sit on the bar", () => {
      renderToolbar({ layout: 'bar', grep: '' });
      for (const name of ['Jump to a time', 'Search', 'View']) {
        expect(button(name)).toHaveClass('rounded-full', 'hover:bg-app-bar-hover');
      }
      for (const name of ['Jump to the start', 'Pause', 'Jump to the end']) {
        expect(button(name)).toHaveClass('rounded-full');
        expect(button(name)).not.toHaveClass('hover:bg-app-bar-hover');
      }
    });

    it("leaves the panel's buttons as the library draws them", () => {
      renderToolbar();
      expect(button('Jump to a time')).not.toHaveClass('rounded-full');
      expect(button('Pause')).not.toHaveClass('rounded-full');
    });

    it('groups the jump and the playback pill in the first column, and the grep box and View at the end', () => {
      renderToolbar({ layout: 'bar' });
      expect(button('Pause').parentElement).toHaveClass('rounded-full', 'border');
      expect(button('Jump to the start').parentElement).toBe(button('Pause').parentElement);
      expect(button('Jump to the end').parentElement).toBe(button('Pause').parentElement);
      const controls = button('Jump to a time').parentElement!;
      expect(controls).toHaveClass('col-start-1');
      expect([...controls.children]).toEqual([button('Jump to a time'), button('Pause').parentElement]);
      const end = button('View').parentElement!;
      expect(end).toHaveClass('col-start-3', 'justify-self-end');
      expect([...end.children]).toEqual([box().parentElement, button('View')]);
    });

    it('draws a search box that opts out of the drag region', () => {
      renderToolbar({ layout: 'bar' });
      expect(box()).toHaveAttribute('placeholder', 'Search');
      // Its border is drawn as the playback pill's, around a borderless box.
      expect(box().parentElement).toHaveClass('h-7.5', 'rounded-full', 'border', 'bg-background');
      expect(box()).toHaveClass('border-0', 'bg-transparent');
      expect(box()).toHaveAttribute('data-tauri-drag-region', 'false');
      expectCodeText(box());
    });

    it('seeds the box with smart-case text and submits it as a grep', () => {
      const props = renderToolbar({ layout: 'bar', grep: 'panic' });
      expect(box()).toHaveValue('(?-i)panic');
      expect(box()).toHaveAttribute('title', 'Ignores case unless the text has a capital letter');
      fireEvent.change(box(), { target: { value: 'error' } });
      fireEvent.keyDown(box(), { key: 'Enter' });
      expect(props.onGrepChange).toHaveBeenCalledWith('(?i)error');
    });

    it("leaves the refusal to the caller's line, which describes the box", () => {
      render(<p id="refusal">bad pattern</p>);
      renderToolbar({ layout: 'bar', grepErrorId: 'refusal' });
      expect(screen.getAllByText('bad pattern')).toHaveLength(1);
      expect(box()).toHaveAttribute('aria-invalid', 'true');
      expect(box()).toHaveAccessibleDescription('bad pattern');
    });

    describe('with nothing to hold', () => {
      const glass = () => screen.getByRole('button', { name: 'Search' });
      afterEach(restoreUserAgent);

      it('folds to a magnifying glass before View', () => {
        renderToolbar({ layout: 'bar', grep: '' });
        expect(screen.queryByRole('textbox', { name: 'Search' })).not.toBeInTheDocument();
        expect(glass().nextElementSibling).toBe(button('View'));
      });

      it('opens on a press, focused, and folds again on a click away while empty', async () => {
        const user = userEvent.setup();
        renderToolbar({ layout: 'bar', grep: '' });
        await user.click(glass());
        expect(box()).toHaveFocus();
        await user.click(document.body);
        expect(screen.queryByRole('textbox', { name: 'Search' })).not.toBeInTheDocument();
      });

      it('folds on a press that takes no focus, such as one that drags the window', () => {
        renderToolbar({ layout: 'bar', grep: '' });
        fireEvent.click(glass());
        const bar = document.createElement('div');
        document.body.append(bar);
        fireEvent.pointerDown(bar);
        expect(screen.queryByRole('textbox', { name: 'Search' })).not.toBeInTheDocument();
        bar.remove();
      });

      it('stays open on a press in the box', () => {
        renderToolbar({ layout: 'bar', grep: '' });
        fireEvent.click(glass());
        fireEvent.pointerDown(box());
        expect(box()).toBeInTheDocument();
      });

      it('folds on Escape while empty, and stays open while it holds a draft', async () => {
        const user = userEvent.setup();
        renderToolbar({ layout: 'bar', grep: '' });
        await user.click(glass());
        await user.type(box(), 'panic{Escape}');
        expect(box()).toHaveValue('panic');
        await user.click(document.body);
        expect(box()).toBeInTheDocument();

        await user.clear(box());
        await user.keyboard('{Escape}');
        expect(screen.queryByRole('textbox', { name: 'Search' })).not.toBeInTheDocument();
        expect(glass()).toHaveFocus();
      });

      it('leaves focus where a press away puts it', async () => {
        const user = userEvent.setup();
        renderToolbar({ layout: 'bar', grep: '' });
        await user.click(glass());
        await user.click(button('Pause'));
        expect(screen.queryByRole('textbox', { name: 'Search' })).not.toBeInTheDocument();
        expect(glass()).not.toHaveFocus();
      });

      it.each([
        ['macOS', MAC_USER_AGENT, { metaKey: true }],
        ['other platforms', NON_MAC_USER_AGENT, { ctrlKey: true }],
      ])('opens and focuses on its shortcut on %s', (_, agent, modifier) => {
        setUserAgent(agent);
        renderToolbar({ layout: 'bar', grep: '' });
        const pressed = fireEvent.keyDown(window, { key: 'f', ...modifier });
        expect(pressed).toBe(false);
        expect(box()).toHaveFocus();
      });

      it('focuses the box its shortcut finds already open', () => {
        setUserAgent(MAC_USER_AGENT);
        renderToolbar({ layout: 'bar', grep: 'error' });
        expect(box()).not.toHaveFocus();
        fireEvent.keyDown(window, { key: 'f', metaKey: true });
        expect(box()).toHaveFocus();
      });

      it('folds when Tab leaves it empty', async () => {
        const user = userEvent.setup();
        renderToolbar({ layout: 'bar', grep: '' });
        await user.click(glass());
        await user.tab();
        expect(screen.queryByRole('textbox', { name: 'Search' })).not.toBeInTheDocument();
      });

      it('leaves the find shortcut of the other platform alone', () => {
        setUserAgent(MAC_USER_AGENT);
        renderToolbar({ layout: 'bar', grep: '' });
        fireEvent.keyDown(window, { key: 'f', ctrlKey: true });
        expect(screen.queryByRole('textbox', { name: 'Search' })).not.toBeInTheDocument();
      });
    });

    it('stays open while a grep is in effect, the glass alone meaning no filter', async () => {
      const user = userEvent.setup();
      renderToolbar({ layout: 'bar', grep: 'error' });
      await user.clear(box());
      await user.click(document.body);
      expect(box()).toBeInTheDocument();
      expect(screen.queryByRole('button', { name: 'Search' })).not.toBeInTheDocument();
    });
  });
});
