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
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Attachment, Rewind } from '@/lib/chat-outbox';

import { RewindDialog } from './rewind-dialog';

vi.mock('@/lib/models', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/models')>()),
  useModels: () => ({ models: [], snapshotComplete: true, live: true }),
}));

const onConfirm = vi.fn();
const onClose = vi.fn();

const RELOAD: Rewind = { fromID: 'q1', text: 'what is a pod?', edit: false, refused: null };
const EDIT: Rewind = { ...RELOAD, edit: true };

const button = (name: string) => screen.getByRole('button', { name });

// The dialog as the transcript draws it: the outbox entry holds the edit.
function Harness({
  initial,
  unavailable = null,
  attachments = [],
}: {
  initial: Rewind | null;
  unavailable?: string | null;
  attachments?: Attachment[];
}) {
  const [rewind, setRewind] = useState(initial);
  return (
    <RewindDialog
      rewind={rewind}
      unavailable={unavailable}
      attachments={attachments}
      onEdit={(text) => setRewind((current) => current && { ...current, text })}
      onConfirm={() => onConfirm(rewind?.text)}
      onClose={onClose}
    />
  );
}

beforeEach(() => {
  vi.clearAllMocks();
});

const ATTACHED: Attachment[] = [
  { kind: 'File', path: '/tmp/app\u202e.log' },
  { kind: 'Folder', path: '/Users/me' },
];

describe('RewindDialog', () => {
  it('stays closed with nothing to ask again', () => {
    render(<Harness initial={null} />);
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  // What goes and what stays is said before anything runs.
  it('says what is replaced, deleted and stopped, and what stays done', () => {
    const { unmount } = render(<Harness initial={RELOAD} />);
    expect(screen.getByRole('dialog')).toHaveAccessibleName('Ask again?');
    expect(screen.getByRole('dialog')).toHaveAccessibleDescription(
      'This message is asked again in its place. Every message after it is deleted from every window, and the background tasks those turns started are stopped. What their commands ran, the files they wrote and the changes they made to the cluster stay done.',
    );
    unmount();

    render(<Harness initial={EDIT} />);
    expect(screen.getByRole('dialog')).toHaveAccessibleDescription(
      'Your edit replaces this message. Every message after it is deleted from every window, and the background tasks those turns started are stopped. What their commands ran, the files they wrote and the changes they made to the cluster stay done.',
    );
  });

  // Another window can start a turn while the dialog is open: the edit waits it out.
  it('keeps the edit, says why and sends nothing while the chat cannot be asked again', () => {
    const { rerender } = render(<Harness initial={EDIT} />);
    fireEvent.change(screen.getByRole('textbox', { name: 'Message' }), { target: { value: 'what is a node?' } });

    rerender(<Harness initial={EDIT} unavailable="This chat is busy." />);
    expect(button('Send')).toBeDisabled();
    expect(screen.getByText('This chat is busy.')).toBeInTheDocument();
    expect(screen.getByRole('textbox', { name: 'Message' })).toHaveValue('what is a node?');

    rerender(<Harness initial={EDIT} />);
    fireEvent.click(button('Send'));
    expect(onConfirm).toHaveBeenCalledWith('what is a node?');
  });

  it('asks the question again as it was', () => {
    render(<Harness initial={RELOAD} />);
    fireEvent.click(button('Ask again'));
    expect(onConfirm).toHaveBeenCalledWith('what is a pod?');
  });

  it('sends the question as edited, and nothing while it is empty', () => {
    render(<Harness initial={EDIT} />);
    expect(screen.getByRole('dialog')).toHaveAccessibleName('Edit message');
    const box = screen.getByRole('textbox', { name: 'Message' });
    expect(box).toHaveValue('what is a pod?');

    fireEvent.change(box, { target: { value: '  ' } });
    expect(button('Send')).toBeDisabled();

    fireEvent.change(box, { target: { value: 'what is a node?' } });
    fireEvent.click(button('Send'));
    expect(onConfirm).toHaveBeenCalledWith('what is a node?');
  });

  // A refusal is drawn whatever holds Send, so the user reads what to change.
  it("draws a refusal's line beside what holds Send, and a refusal with none as not sent", () => {
    const { unmount } = render(
      <Harness initial={{ ...EDIT, refused: { refusal: { kind: 'cluster-disabled' } } }} unavailable="Waiting." />,
    );
    expect(screen.getByText("This chat's cluster is disabled. Enable it, then send again.")).toBeInTheDocument();
    expect(screen.getByText('Waiting.')).toBeInTheDocument();
    unmount();

    render(<Harness initial={{ ...EDIT, refused: { refusal: null } }} unavailable="Waiting." />);
    expect(
      screen.getByText('It was not sent: the chat changed meanwhile. Check it and send again.'),
    ).toBeInTheDocument();
  });

  // A model refusal says to copy the message, which the dialog holds after its row goes.
  it("shows a Reload's question beside a refusal that says to copy it", () => {
    render(
      <Harness
        initial={{
          ...RELOAD,
          refused: { refusal: { kind: 'model-unavailable', model: { providerID: 'fake', id: 'fake' } } },
        }}
      />,
    );
    expect(screen.getByText('what is a pod?').tagName).toBe('BLOCKQUOTE');
    expect(
      screen.getByText(
        'fake is not available. To ask on another model, copy the message and send it from the composer.',
      ),
    ).toBeInTheDocument();
  });

  it('closes on Escape', () => {
    render(<Harness initial={RELOAD} />);
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' });
    expect(onClose).toHaveBeenCalled();
  });

  it('keeps the transcript on Cancel', () => {
    render(<Harness initial={EDIT} />);
    fireEvent.click(button('Cancel'));
    expect(onClose).toHaveBeenCalled();
    expect(onConfirm).not.toHaveBeenCalled();
  });

  // A Reload attaches its question's files and folders again, by path: each is
  // the user's pick, drawn as text, and the dialog promises no access.
  it('lists what a Reload attaches again', () => {
    render(<Harness initial={RELOAD} attachments={ATTACHED} />);
    const items = screen.getAllByRole('listitem');
    expect(items.map((li) => li.textContent)).toEqual(['File /tmp/app\\u{202E}.log', 'Folder /Users/me']);
    expect(items[0].querySelector('mark')?.textContent).toBe('\\u{202E}');
    fireEvent.click(button('Ask again'));
    expect(onConfirm).toHaveBeenCalledWith('what is a pod?');
  });

  it('says an Edit sends without the attachments, and lists none', () => {
    render(<Harness initial={EDIT} attachments={ATTACHED} />);
    expect(screen.getByText("Your edit is sent without this message's attachments.")).toBeInTheDocument();
    expect(screen.queryByRole('list', { name: 'Attached again' })).toBeNull();
  });

  it('says nothing of attachments for a question with none', () => {
    render(<Harness initial={EDIT} />);
    expect(screen.queryByText(/attachments/)).toBeNull();
  });
});
