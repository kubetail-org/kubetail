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

import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { FolderGrantMutations } from '@/lib/folder-grants';
import { expectCodeText } from '@/test-utils';

type Held = FolderGrantMutations & { wide: string[] | null };

// The seams: the mutations, and every subscription opened, by its document's
// name; the boundaries watch answers wide.
const { folders, chats, subscribed } = vi.hoisted(() => ({
  folders: { current: {} as Held },
  chats: [] as (string | undefined)[],
  subscribed: [] as string[],
}));
vi.mock('@/gql', () => ({ graphql: (source: string) => /(?:query|subscription|mutation) (\w+)/.exec(source)![1] }));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: ({ query }: { query: string }) => {
    subscribed.push(query);
    return { data: { never: [], closed: [], wide: folders.current.wide }, connected: true, phase: 'live' };
  },
}));
vi.mock('@/lib/folder-grants', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/folder-grants')>()),
  useFolderGrantMutations: (chatID?: string) => {
    chats.push(chatID);
    return folders.current;
  },
}));

const { FolderGrantForm } = await import('./folder-grant-form');

function withFolders(over: Partial<Held>) {
  folders.current = {
    wide: ['/Users/ren', '/Users'],
    granting: false,
    revoking: new Set(),
    grantError: null,
    revokeError: null,
    grant: vi.fn(async () => true),
    revoke: vi.fn(async () => {}),
    ...over,
  };
}

const field = () => screen.getByRole('textbox', { name: 'Folder to grant' });

beforeEach(() => {
  chats.length = 0;
  subscribed.length = 0;
  withFolders({});
});

describe('FolderGrantForm', () => {
  it("turns off the webview's suggestions in the path", () => {
    render(<FolderGrantForm durations={['Always']} submitLabel="Add" />);
    expectCodeText(field());
  });

  it('grants the folder as typed, read or read and write, and clears once it is taken', async () => {
    render(<FolderGrantForm durations={['Always']} submitLabel="Add" />);
    await userEvent.type(field(), ' /Users/ren/code  ');
    await userEvent.click(screen.getByRole('button', { name: 'Add' }));
    expect(folders.current.grant).toHaveBeenCalledWith(' /Users/ren/code  ', 'Read', false);
    expect(field()).toHaveValue('');

    await userEvent.type(field(), '/Users/ren/svc');
    await userEvent.click(screen.getByRole('checkbox', { name: 'read and write' }));
    await userEvent.click(screen.getByRole('button', { name: 'Add' }));
    expect(folders.current.grant).toHaveBeenLastCalledWith('/Users/ren/svc', 'Write', false);
    expect(screen.getByRole('checkbox', { name: 'read and write' })).not.toBeChecked();
  });

  it('grants for the chat it names', () => {
    render(<FolderGrantForm chatID="c1" durations={['Always']} submitLabel="Grant" />);
    expect(chats).toContain('c1');
  });

  // Mounted beside a list already open, it adds no second grants watch.
  it('opens the boundaries watch alone, and no watch of the grants', () => {
    render(<FolderGrantForm chatID="c1" durations={['Chat', 'Always']} submitLabel="Grant" />);
    expect(subscribed).not.toHaveLength(0);
    expect(new Set(subscribed)).toEqual(new Set(['FolderBoundariesStateWatch']));
  });

  it('holds the submit while the field is empty or a grant is in flight', async () => {
    const { unmount } = render(<FolderGrantForm durations={['Always']} submitLabel="Grant" />);
    expect(screen.getByRole('button', { name: 'Grant' })).toBeDisabled();
    await userEvent.type(field(), '/Users/ren/code');
    expect(screen.getByRole('button', { name: 'Grant' })).toBeEnabled();
    unmount();

    withFolders({ granting: true });
    render(<FolderGrantForm durations={['Always']} submitLabel="Grant" />);
    await userEvent.type(field(), '/Users/ren/code');
    expect(screen.getByRole('button', { name: 'Grant' })).toBeDisabled();
  });

  // Unknown is not empty: a grant of /Users would draw no warning.
  it('holds the submit while the wide folders are unknown, and says why', async () => {
    withFolders({ wide: null });
    render(<FolderGrantForm durations={['Always']} submitLabel="Grant" />);
    await userEvent.type(field(), '/Users');
    expect(screen.getByRole('button', { name: 'Grant' })).toBeDisabled();
    expect(screen.getByText("Kubetail could not read the sandbox's folders in time.")).toBeInTheDocument();
  });

  // For this chat is the narrower grant, so it comes first and is picked.
  it('offers both durations, For this chat first and picked', async () => {
    render(<FolderGrantForm chatID="c1" durations={['Chat', 'Always']} submitLabel="Grant" />);
    const picker = screen.getByRole('tablist', { name: 'How long' });
    expect(
      within(picker)
        .getAllByRole('tab')
        .map((t) => t.textContent),
    ).toEqual(['For this chat', 'Every cluster']);
    expect(screen.getByRole('tab', { name: 'For this chat', selected: true })).toBeInTheDocument();

    await userEvent.type(field(), '/Users/ren/code');
    await userEvent.click(screen.getByRole('button', { name: 'Grant' }));
    expect(folders.current.grant).toHaveBeenLastCalledWith('/Users/ren/code', 'Read', true);

    await userEvent.click(screen.getByRole('tab', { name: 'Every cluster' }));
    expect(screen.getByRole('tab', { name: 'Every cluster', selected: true })).toBeInTheDocument();
    await userEvent.type(field(), '/Users/ren/svc');
    await userEvent.click(screen.getByRole('button', { name: 'Grant' }));
    expect(folders.current.grant).toHaveBeenLastCalledWith('/Users/ren/svc', 'Read', false);
  });

  it('draws no picker for Always alone', () => {
    render(<FolderGrantForm durations={['Always']} submitLabel="Add" />);
    expect(screen.queryByRole('tablist', { name: 'How long' })).toBeNull();
  });

  it('starts from initial', () => {
    render(
      <FolderGrantForm
        durations={['Always']}
        submitLabel="Grant"
        initial={{ path: '/Users/ren/.helm', write: true }}
      />,
    );
    expect(field()).toHaveValue('/Users/ren/.helm');
    expect(screen.getByRole('checkbox', { name: 'read and write' })).toBeChecked();
  });

  it('warns of a wide folder as it is typed', async () => {
    withFolders({ wide: ['/Users/ren', '/Users', '/Volumes'] });
    render(<FolderGrantForm durations={['Chat', 'Always']} submitLabel="Grant" />);
    const home =
      /This lets commands read everything in your home folder except the credential folders Kubetail knows of/;
    const typeIn = async (typed: string) => {
      await userEvent.clear(field());
      await userEvent.type(field(), typed);
    };
    await typeIn('/Users/ren/');
    expect(screen.getByText(home)).toBeInTheDocument();
    await typeIn('/Users/ren/code/..');
    expect(screen.getByText(home)).toBeInTheDocument();
    await typeIn('/Users/ren/code');
    expect(screen.queryByText(home)).toBeNull();
    await typeIn('/Users');
    expect(screen.queryByText(home)).toBeNull();
    expect(
      screen.getByText(/everything in this folder that your account can, other users. files included/),
    ).toBeInTheDocument();
    await typeIn('/Volumes');
    expect(screen.getByText(/This lets commands read every disk mounted on this Mac\./)).toBeInTheDocument();
  });

  it("keeps the field on a refusal, draws its reason, and offers a link's target", async () => {
    withFolders({
      grant: vi.fn(async () => false),
      grantError: {
        message: '/Users/ren/src is a link to /Users/ren/code; grant /Users/ren/code instead.',
        target: '/Users/ren/code',
      },
    });
    render(<FolderGrantForm durations={['Chat', 'Always']} submitLabel="Grant" />);
    await userEvent.type(field(), '/Users/ren/src');
    await userEvent.click(screen.getByRole('button', { name: 'Grant' }));
    expect(field()).toHaveValue('/Users/ren/src');
    expect(
      screen.getByText('/Users/ren/src is a link to /Users/ren/code; grant /Users/ren/code instead.'),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Grant /Users/ren/code' }));
    expect(field()).toHaveValue('/Users/ren/code');
  });

  it('draws Cancel with onCancel alone', async () => {
    const { unmount } = render(<FolderGrantForm durations={['Always']} submitLabel="Add" />);
    expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull();
    unmount();

    const onCancel = vi.fn();
    render(<FolderGrantForm durations={['Chat', 'Always']} submitLabel="Grant" onCancel={onCancel} />);
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(onCancel).toHaveBeenCalledOnce();
  });

  it('keeps what was typed when its pane draws it again, and grants it', async () => {
    const onCancel = vi.fn();
    const { rerender } = render(<FolderGrantForm durations={['Always']} submitLabel="Grant" onCancel={onCancel} />);
    await userEvent.type(field(), '/Users/ren/code');

    rerender(<FolderGrantForm durations={['Always']} submitLabel="Grant" onCancel={onCancel} />);
    expect(field()).toHaveValue('/Users/ren/code');
    await userEvent.click(screen.getByRole('button', { name: 'Grant' }));
    expect(folders.current.grant).toHaveBeenCalledWith('/Users/ren/code', 'Read', false);
  });

  it('calls onGranted once the server takes the grant, and not on a refusal', async () => {
    const onGranted = vi.fn();
    withFolders({ grant: vi.fn(async () => false) });
    const { unmount } = render(<FolderGrantForm durations={['Always']} submitLabel="Grant" onGranted={onGranted} />);
    await userEvent.type(field(), '/Users/ren/code');
    await userEvent.click(screen.getByRole('button', { name: 'Grant' }));
    expect(onGranted).not.toHaveBeenCalled();
    unmount();

    withFolders({});
    render(<FolderGrantForm durations={['Always']} submitLabel="Grant" onGranted={onGranted} />);
    await userEvent.type(field(), '/Users/ren/code');
    await userEvent.click(screen.getByRole('button', { name: 'Grant' }));
    expect(onGranted).toHaveBeenCalledOnce();
  });
});
