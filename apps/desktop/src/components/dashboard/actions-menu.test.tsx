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
import { useEffect, useRef } from 'react';
import { describe, expect, it, vi } from 'vitest';

import { ChatOutboxProvider, useAppendChatDraft, useChatOutbox } from '@/lib/chat-outbox';
import { HEADER_MENU_ITEMS, rowMenuItems } from '@/lib/object-actions';
import type { ObjectAction } from '@/lib/object-actions';

import { ActionsMenu } from './actions-menu';

vi.mock('urql', () => ({ useMutation: () => [{}, vi.fn()] }));

const POD_ITEMS = rowMenuItems({ apiVersion: 'v1', resource: 'pods' });

// The menu gone, and the return of focus its close queues run.
async function closed() {
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull());
  await act(async () => {});
}

// The new chat's box as `ChatComposer` holds it: it takes focus when text joined onto its
// draft asks for it.
function ChatBox() {
  const { draft, focusRequested, clearFocusRequest } = useChatOutbox('dashboard', null, 'c1');
  const box = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (!focusRequested) return;
    box.current!.focus();
    clearFocusRequest();
  }, [focusRequested, clearFocusRequest]);
  return <textarea ref={box} aria-label="Message" value={draft} readOnly />;
}

// A row's menu beside the chat, its Ask joining a line onto the new chat's draft.
function RowWithChat({ onAction }: { onAction: (action: ObjectAction) => void }) {
  const appendDraft = useAppendChatDraft();
  return (
    <>
      <ActionsMenu
        items={POD_ITEMS}
        kind="Pod"
        name="web-1"
        disabled={[]}
        onAction={(action) => {
          if (action === 'ask') appendDraft('dashboard', 'c1', 'About Pod shop/web-1: ');
          onAction(action);
        }}
      />
      <ChatBox />
    </>
  );
}

describe('ActionsMenu', () => {
  // The menu's close would return focus to its trigger, taking it from the box.
  it('leaves focus in the chat’s box after Ask, and returns it to the trigger otherwise', async () => {
    const user = userEvent.setup();
    render(
      <ChatOutboxProvider>
        <RowWithChat onAction={vi.fn()} />
      </ChatOutboxProvider>,
    );
    const trigger = screen.getByRole('button', { name: 'Actions for web-1' });
    const box = screen.getByRole('textbox', { name: 'Message' });

    await user.click(trigger);
    await user.click(await screen.findByRole('menuitem', { name: 'Ask about this pod' }));
    await closed();
    expect(box).toHaveFocus();
    expect(box).toHaveValue('About Pod shop/web-1: ');

    // A later choice returns focus as before.
    await user.click(trigger);
    await user.click(await screen.findByRole('menuitem', { name: 'View YAML' }));
    await closed();
    expect(trigger).toHaveFocus();
  });

  it('opens a menu of its items, each handing its action on', async () => {
    const user = userEvent.setup();
    const onAction = vi.fn();
    render(<ActionsMenu disabled={[]} items={POD_ITEMS} kind="Pod" name="web-1" onAction={onAction} />);

    const open = () => user.click(screen.getByRole('button', { name: 'Actions for web-1' }));
    await open();
    expect((await screen.findAllByRole('menuitem')).map((i) => i.textContent)).toEqual([
      'View YAML',
      'View logs',
      'Copy name',
      'Ask about this pod',
    ]);
    expect(screen.getByRole('menu')).toHaveClass('w-50');
    await user.click(screen.getByRole('menuitem', { name: 'View YAML' }));
    await open();
    await user.click(await screen.findByRole('menuitem', { name: 'View logs' }));
    await open();
    await user.click(await screen.findByRole('menuitem', { name: 'Ask about this pod' }));
    expect(onAction.mock.calls).toEqual([['yaml'], ['logs'], ['ask']]);
  });

  it('draws an action that cannot run yet disabled, handing nothing on', async () => {
    const user = userEvent.setup();
    const onAction = vi.fn();
    render(<ActionsMenu items={POD_ITEMS} kind="Pod" name="web-1" disabled={['ask']} onAction={onAction} />);
    await user.click(screen.getByRole('button', { name: 'Actions for web-1' }));
    const ask = await screen.findByRole('menuitem', { name: 'Ask about this pod' });
    expect(ask).toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByRole('menuitem', { name: 'Copy name' })).not.toHaveAttribute('aria-disabled');
    await user.click(ask);
    expect(onAction).not.toHaveBeenCalled();
  });

  it('draws a separator before Ask alone', async () => {
    const user = userEvent.setup();
    render(<ActionsMenu disabled={[]} items={POD_ITEMS} kind="Pod" name="web-1" onAction={vi.fn()} />);
    await user.click(screen.getByRole('button', { name: 'Actions for web-1' }));
    const menu = await screen.findByRole('menu');
    const roles = [...menu.querySelectorAll('[role="menuitem"], [role="separator"]')].map((e) =>
      e.getAttribute('role'),
    );
    expect(roles).toEqual(['menuitem', 'menuitem', 'menuitem', 'separator', 'menuitem']);
  });

  // A custom resource's kind is cluster text.
  it('spells out the kind in Ask', async () => {
    const user = userEvent.setup();
    render(<ActionsMenu disabled={[]} items={['ask']} kind={'Wid\u200bget'} name="w" onAction={vi.fn()} />);
    await user.click(screen.getByRole('button', { name: 'Actions for w' }));
    const ask = await screen.findByRole('menuitem', { name: 'Ask about this wid\\u{200B}get' });
    // An unbroken kind wider than the menu wraps.
    expect(within(ask).getByText(/^Ask about this/)).toHaveClass('min-w-0', 'wrap-anywhere');
  });

  it('copies the name itself, handing nothing on', async () => {
    const user = userEvent.setup();
    const onAction = vi.fn();
    render(<ActionsMenu disabled={[]} items={HEADER_MENU_ITEMS} kind="Pod" name="web-1" onAction={onAction} />);
    await user.click(screen.getByRole('button', { name: 'Actions for web-1' }));
    expect((await screen.findAllByRole('menuitem')).map((i) => i.textContent)).toEqual([
      'View YAML',
      'Copy name',
      'Ask about this pod',
    ]);
    await user.click(screen.getByRole('menuitem', { name: 'Copy name' }));
    expect(await navigator.clipboard.readText()).toBe('web-1');
    expect(onAction).not.toHaveBeenCalled();
  });

  // The trigger spells a name as its Name cell does, so two rows told apart there sound apart.
  it('names its trigger by the name as the row spells it', () => {
    render(<ActionsMenu disabled={[]} items={POD_ITEMS} kind="Pod" name={'web\u200b1'} onAction={vi.fn()} />);
    expect(screen.getByRole('button', { name: 'Actions for web\\u{200B}1' })).toBeInTheDocument();
  });
});
