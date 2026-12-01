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
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { RewindDialog } from './rewind-dialog';

const onConfirm = vi.fn();
const onClose = vi.fn();

const RELOAD = { fromID: 'q1', question: 'what is a pod?', edit: false };
const EDIT = { ...RELOAD, edit: true };

const button = (name: string) => screen.getByRole('button', { name });

beforeEach(() => {
  vi.clearAllMocks();
});

describe('RewindDialog', () => {
  it('stays closed with nothing to ask again', () => {
    render(<RewindDialog rewind={null} unavailable={null} onConfirm={onConfirm} onClose={onClose} />);
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  // What goes and what stays is said before anything runs.
  it('says what is replaced, deleted and stopped, and what stays done', () => {
    const { rerender } = render(
      <RewindDialog rewind={RELOAD} unavailable={null} onConfirm={onConfirm} onClose={onClose} />,
    );
    expect(screen.getByRole('dialog')).toHaveAccessibleName('Ask again?');
    expect(screen.getByRole('dialog')).toHaveAccessibleDescription(
      'This message is asked again in its place. Every message after it is deleted from every window, and the background tasks those turns started are stopped. What their commands ran, the files they wrote and the changes they made to the cluster stay done.',
    );

    rerender(<RewindDialog rewind={EDIT} unavailable={null} onConfirm={onConfirm} onClose={onClose} />);
    expect(screen.getByRole('dialog')).toHaveAccessibleDescription(
      'Your edit replaces this message. Every message after it is deleted from every window, and the background tasks those turns started are stopped. What their commands ran, the files they wrote and the changes they made to the cluster stay done.',
    );
  });

  // Another window can start a turn while the dialog is open: the edit waits it out.
  it('keeps the edit, says why and sends nothing while the chat cannot be asked again', () => {
    const { rerender } = render(
      <RewindDialog rewind={EDIT} unavailable={null} onConfirm={onConfirm} onClose={onClose} />,
    );
    fireEvent.change(screen.getByRole('textbox', { name: 'Message' }), { target: { value: 'what is a node?' } });

    rerender(<RewindDialog rewind={EDIT} unavailable="This chat is busy." onConfirm={onConfirm} onClose={onClose} />);
    expect(button('Send')).toBeDisabled();
    expect(screen.getByText('This chat is busy.')).toBeInTheDocument();
    expect(screen.getByRole('textbox', { name: 'Message' })).toHaveValue('what is a node?');

    rerender(<RewindDialog rewind={EDIT} unavailable={null} onConfirm={onConfirm} onClose={onClose} />);
    fireEvent.click(button('Send'));
    expect(onConfirm).toHaveBeenCalledWith('what is a node?');
  });

  it('asks the question again as it was', () => {
    render(<RewindDialog rewind={RELOAD} unavailable={null} onConfirm={onConfirm} onClose={onClose} />);
    fireEvent.click(button('Ask again'));
    expect(onConfirm).toHaveBeenCalledWith('what is a pod?');
  });

  it('sends the question as edited, and nothing while it is empty', () => {
    render(<RewindDialog rewind={EDIT} unavailable={null} onConfirm={onConfirm} onClose={onClose} />);
    expect(screen.getByRole('dialog')).toHaveAccessibleName('Edit message');
    const box = screen.getByRole('textbox', { name: 'Message' });
    expect(box).toHaveValue('what is a pod?');

    fireEvent.change(box, { target: { value: '  ' } });
    expect(button('Send')).toBeDisabled();

    fireEvent.change(box, { target: { value: 'what is a node?' } });
    fireEvent.click(button('Send'));
    expect(onConfirm).toHaveBeenCalledWith('what is a node?');
  });

  // Each open starts from the question it names, not from an earlier edit.
  it('starts each edit from its question', () => {
    const { rerender } = render(
      <RewindDialog rewind={EDIT} unavailable={null} onConfirm={onConfirm} onClose={onClose} />,
    );
    fireEvent.change(screen.getByRole('textbox', { name: 'Message' }), { target: { value: 'never sent' } });

    rerender(
      <RewindDialog
        rewind={{ ...EDIT, fromID: 'q2', question: 'and a node?' }}
        unavailable={null}
        onConfirm={onConfirm}
        onClose={onClose}
      />,
    );
    expect(screen.getByRole('textbox', { name: 'Message' })).toHaveValue('and a node?');
  });

  it('closes on Escape', () => {
    render(<RewindDialog rewind={RELOAD} unavailable={null} onConfirm={onConfirm} onClose={onClose} />);
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' });
    expect(onClose).toHaveBeenCalled();
  });

  it('keeps the transcript on Cancel', () => {
    render(<RewindDialog rewind={EDIT} unavailable={null} onConfirm={onConfirm} onClose={onClose} />);
    fireEvent.click(button('Cancel'));
    expect(onClose).toHaveBeenCalled();
    expect(onConfirm).not.toHaveBeenCalled();
  });
});
