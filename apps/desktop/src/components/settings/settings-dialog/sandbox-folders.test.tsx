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

import type { FolderGrant, FolderGrantMutations } from '@/lib/folder-grants';
import type { SandboxPath, SandboxPathFolder } from '@/lib/sandbox-path';
import type { SandboxReads } from '@/lib/sandbox-reads';

// The grants, the folder boundaries and the mutations, as the three hooks answer
// them: always is every cluster's grants, cluster the picked cluster's.
type Folders = FolderGrantMutations & {
  always: FolderGrant[] | undefined;
  cluster?: FolderGrant[];
  // Whether the grants are current, not held through a replay.
  live?: boolean;
  never: string[] | null;
  closed: string[] | null;
  wide: string[] | null;
};

// scopes records the cluster each grants hook was asked for; the scope picker
// is a button per cluster, prod and staging. A cluster in gone is no longer listed.
const { folders, reads, mac, scopes, gone } = vi.hoisted(() => ({
  folders: { current: {} as Folders },
  reads: { current: undefined as SandboxReads | undefined },
  mac: { current: false },
  scopes: { watch: [] as (string | undefined)[], mutations: [] as (string | undefined)[] },
  gone: new Set<string>(),
}));
vi.mock('@/lib/folder-grants', () => ({
  useFolderGrantsStateWatch: (_chatID?: string, clusterID?: string) => {
    scopes.watch.push(clusterID);
    const { always, cluster = [], live = true } = folders.current;
    return { grants: always && { always, cluster, chat: [] }, live };
  },
  useFolderGrantMutations: (_chatID?: string, clusterID?: string) => {
    scopes.mutations.push(clusterID);
    return folders.current;
  },
}));
vi.mock('@/lib/cluster-scope', () => ({
  EVERY: '',
  useScope: (picked: string) => ({
    present: [],
    archived: [],
    cluster: picked && !gone.has(picked) ? { id: picked } : undefined,
  }),
}));
vi.mock('./scope-picker', () => ({
  ScopePicker: ({ onPick }: { onPick: (picked: string) => void }) => (
    <>
      <button type="button" onClick={() => onPick('prod')}>
        pick prod
      </button>
      <button type="button" onClick={() => onPick('staging')}>
        pick staging
      </button>
    </>
  ),
}));
vi.mock('@/lib/folder-boundaries', () => ({
  useFolderBoundariesStateWatch: () => {
    const { never, closed, wide } = folders.current;
    return { never, closed, wide };
  },
}));
vi.mock('@/lib/sandbox-reads', () => ({ useSandboxReads: () => reads.current }));
vi.mock('@/lib/platform', () => ({ isMacOS: () => mac.current }));

const { SandboxFolderGroups } = await import('./sandbox-folders');

const folder = (path: string, extra: Partial<FolderGrant> = {}): FolderGrant => ({
  id: path,
  path,
  access: 'Read',
  refusal: null,
  ...extra,
});

const pathFolder = (path: string, extra: Partial<SandboxPathFolder> = {}): SandboxPathFolder => ({
  path,
  origin: 'Shell',
  target: path,
  searched: true,
  reason: null,
  addable: false,
  shared: false,
  ...extra,
});

function withFolders(over: Partial<Folders> = {}) {
  folders.current = {
    always: [],
    never: [],
    closed: [],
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

// Holds a grant open until the function it answers lands it.
function withPendingGrant(): (granted: boolean) => void {
  let land = (_granted: boolean) => {};
  withFolders({
    grant: vi.fn(
      () =>
        new Promise<boolean>((resolve) => {
          land = resolve;
        }),
    ),
  });
  return (granted) => land(granted);
}

function withReads(over: Partial<SandboxReads> = {}) {
  reads.current = { system: [], toolchains: [], ...over };
}

function pathOf(over: Partial<SandboxPath> = {}): SandboxPath {
  return {
    value: '$PATH',
    refusal: null,
    folders: [],
    fault: null,
    untrustedShell: null,
    saving: false,
    refreshing: false,
    saveError: null,
    refreshError: null,
    save: vi.fn(async () => true),
    refresh: vi.fn(async () => true),
    ...over,
  };
}

const group = (name: RegExp) => screen.getByRole('button', { name }).closest('section')!;

beforeEach(() => {
  mac.current = false;
  gone.clear();
  withFolders();
  withReads();
});

describe('SandboxFolderGroups', () => {
  it('lists each always grant with its access and a refused reason', () => {
    withFolders({
      always: [folder('/Users/ren/src', { access: 'Write' }), folder('/Users/ren/k9s', { refusal: 'not a folder' })],
    });
    render(<SandboxFolderGroups path={pathOf()} />);

    const mine = group(/^Custom · 2$/);
    const rows = within(mine).getAllByRole('listitem');
    expect(within(rows[0]).getByTestId('folder').textContent).toBe('/Users/ren/src');
    expect(within(rows[0]).getByRole('combobox')).toHaveTextContent('Read and write');
    expect(within(rows[1]).getByRole('combobox')).toHaveTextContent('Read');
    expect(within(rows[1]).getByText('not a folder')).toBeInTheDocument();
  });

  it("spells a folder's trailing whitespace", () => {
    withFolders({ always: [folder('/Users/ren/my src ')] });
    render(<SandboxFolderGroups path={pathOf()} />);
    expect(within(group(/^Custom · /)).getByTestId('folder').textContent).toBe('/Users/ren/my src\\u{20}');
  });

  it("changes a folder's access by granting it again, always", async () => {
    withFolders({ always: [folder('/Users/ren/k9s')] });
    render(<SandboxFolderGroups path={pathOf()} />);
    await userEvent.click(screen.getByRole('combobox'));
    await userEvent.click(await screen.findByRole('option', { name: 'Read and write' }));
    expect(folders.current.grant).toHaveBeenCalledWith('/Users/ren/k9s', 'Write', false);
  });

  it("holds a folder's access and Remove while the grants are held through a replay", () => {
    withFolders({ always: [folder('/Users/ren/k9s')], live: false });
    render(<SandboxFolderGroups path={pathOf()} />);
    expect(screen.getByTestId('folder').textContent).toBe('/Users/ren/k9s');
    expect(screen.getByRole('combobox')).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Remove' })).toBeDisabled();
  });

  it('removes a folder, and draws a refused remove', async () => {
    withFolders({ always: [folder('/Users/ren/k9s')], revokeError: 'held' });
    render(<SandboxFolderGroups path={pathOf()} />);
    await userEvent.click(screen.getByRole('button', { name: 'Remove' }));
    expect(folders.current.revoke).toHaveBeenCalledWith('/Users/ren/k9s', false);
    expect(screen.getByText('held')).toBeInTheDocument();
  });

  // A folder grant's Remove and access depend on no rule: only its own
  // removal in flight holds them.
  it('holds the controls of the row being removed alone', () => {
    withFolders({ always: [folder('/a'), folder('/b')], revoking: new Set(['/b']) });
    render(<SandboxFolderGroups path={pathOf()} />);
    const rows = within(group(/^Custom · /)).getAllByRole('listitem');
    expect(within(rows[0]).getByRole('button', { name: 'Remove' })).toBeEnabled();
    expect(within(rows[0]).getByRole('combobox')).toBeEnabled();
    expect(within(rows[1]).getByRole('button', { name: 'Remove' })).toBeDisabled();
    expect(within(rows[1]).getByRole('combobox')).toBeDisabled();
  });

  it('says a folder inside Documents may meet a macOS prompt, on macOS alone', () => {
    withFolders({ always: [folder('/Users/ren/Documents/runbooks')] });
    const { unmount } = render(<SandboxFolderGroups path={pathOf()} />);
    expect(screen.queryByText(/macOS may ask/)).toBeNull();
    unmount();
    mac.current = true;
    render(<SandboxFolderGroups path={pathOf()} />);
    expect(screen.getByText('macOS may ask you to let Kubetail reach this folder.')).toBeInTheDocument();
  });

  it('mounts the folder-grant form from Add folder, for always', async () => {
    render(<SandboxFolderGroups path={pathOf()} />);
    expect(screen.queryByRole('textbox')).toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    await userEvent.type(screen.getByRole('textbox'), '/Users/ren/new');
    await userEvent.click(screen.getByRole('button', { name: 'Add' }));
    expect(folders.current.grant).toHaveBeenCalledWith('/Users/ren/new', 'Read', false);
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it("lists, grants and removes the picked cluster's folders in place of every cluster's", async () => {
    withFolders({ always: [folder('/srv/every')], cluster: [folder('/srv/prod')] });
    scopes.watch = [];
    scopes.mutations = [];
    render(<SandboxFolderGroups path={pathOf()} />);
    expect(scopes.watch.at(-1)).toBeUndefined();
    expect(screen.getByText('/srv/every')).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: 'pick prod' }));
    expect(scopes.watch.at(-1)).toBe('prod');
    expect(scopes.mutations.at(-1)).toBe('prod');
    expect(screen.getByText('/srv/prod')).toBeInTheDocument();
    expect(screen.queryByText('/srv/every')).toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Remove' }));
    expect(folders.current.revoke).toHaveBeenCalledWith('/srv/prod', false);
  });

  it('lists what is never readable, and the folders only a folder inside of can be granted', async () => {
    withFolders({
      never: ['/Users/ren/.ssh', '/Users/ren/.aws '],
      closed: ['/opt/homebrew/var'],
    });
    render(<SandboxFolderGroups path={pathOf()} />);
    await userEvent.click(screen.getByRole('button', { name: 'Closed folders' }));
    const never = await screen.findByRole('list', { name: 'Never, not even a folder inside' });
    expect(
      within(never)
        .getAllByRole('listitem')
        .map((li) => li.textContent),
    ).toEqual(['/Users/ren/.ssh', '/Users/ren/.aws\\u{20}']);
    const inside = screen.getByRole('list', { name: 'Only a folder inside can be granted' });
    expect(
      within(inside)
        .getAllByRole('listitem')
        .map((li) => li.textContent),
    ).toEqual(['/opt/homebrew/var']);
    expect(screen.queryByText(/other users/)).toBeNull();
  });

  // The PATH card edits the setting; here are only the folders a command reads.
  it('lists the PATH folders a command searches, read only', () => {
    const path = pathOf({
      folders: [
        pathFolder('/opt/homebrew/bin'),
        pathFolder('/Users/ren/bin', { origin: 'Typed', shared: true, target: '/Users/ren/real' }),
        pathFolder('/Users/ren/.local/bin', { searched: false, reason: 'Not read.', addable: true }),
        // A folder with no target draws as expanded.
        pathFolder('/opt/tools', { target: null }),
      ],
    });
    render(<SandboxFolderGroups path={path} />);

    const rows = within(group(/^PATH · 3$/)).getAllByRole('listitem');
    expect(rows.map((row) => within(row).getByTestId('folder').textContent)).toEqual([
      '/opt/homebrew/bin',
      '/Users/ren/real',
      '/opt/tools',
    ]);
    expect(within(rows[1]).getByText('shared with its group')).toBeInTheDocument();
    expect(within(group(/^PATH · /)).queryByRole('switch')).toBeNull();
  });

  it("lists each toolchain location's folders, saying which every command reads", () => {
    withReads({
      toolchains: [
        { name: 'user binaries', folders: ['/Users/ren/.local/bin', '/Users/ren/bin '], read: ['/Users/ren/bin '] },
        // A name comes from Local-Server, so an invisible character in it is spelled.
        { name: 'asdf\u{200B}', folders: ['/Users/ren/.asdf'], read: [] },
      ],
    });
    render(<SandboxFolderGroups path={pathOf()} />);

    const rows = within(group(/^Tools · 3$/)).getAllByRole('listitem');
    expect(rows.map((row) => within(row).getByTestId('folder').textContent)).toEqual([
      '/Users/ren/.local/bin',
      '/Users/ren/bin\\u{20}',
      '/Users/ren/.asdf',
    ]);
    expect(rows.map((row) => within(row).getByTestId('toolchain').textContent)).toEqual([
      'user binaries · not found or closed',
      'user binaries · read',
      'asdf\\u{200B} · not found or closed',
    ]);
    expect(within(group(/^Tools · /)).queryByRole('switch')).toBeNull();
  });

  it('lists the system folders every command reads, collapsed', async () => {
    withReads({ system: ['/usr', '/Applications/Kubetail.app'] });
    render(<SandboxFolderGroups path={pathOf()} />);

    expect(within(group(/^System · 2$/)).queryAllByRole('listitem')).toHaveLength(0);
    await userEvent.click(screen.getByRole('button', { name: /^System · / }));
    const system = within(group(/^System · /)).getAllByRole('listitem');
    expect(system.map((row) => within(row).getByTestId('folder').textContent)).toEqual([
      '/usr',
      '/Applications/Kubetail.app',
    ]);
  });

  it('collapses a group from its header', async () => {
    withFolders({ always: [folder('/a')] });
    render(<SandboxFolderGroups path={pathOf()} />);
    await userEvent.click(screen.getByRole('button', { name: /^Custom · / }));
    expect(within(group(/^Custom · /)).queryAllByRole('listitem')).toHaveLength(0);
  });

  // What every command reads is a watch apart, which a stalled mount fails:
  // the grants stay drawn, and removable, while it is unknown.
  it('keeps the grants while what every command reads is unknown', () => {
    withFolders({ always: [folder('/Users/ren/k9s')] });
    reads.current = undefined;
    render(<SandboxFolderGroups path={pathOf()} />);
    const custom = within(group(/^Custom · 1$/)).getAllByRole('listitem');
    expect(within(custom[0]).getByRole('button', { name: 'Remove' })).toBeEnabled();
    for (const name of ['Tools', 'System']) {
      expect(screen.getByRole('button', { name })).toBeInTheDocument();
    }
  });

  // Local-Server sends the folder boundaries null when it could not read the
  // sandbox's folders in time; the grants are a watch apart, so they stay
  // drawn, and removable.
  it('keeps the grants when the lists are unknown', async () => {
    withFolders({ always: [folder('/Users/ren/k9s')], never: null, closed: null, wide: null });
    render(<SandboxFolderGroups path={pathOf()} />);
    const custom = within(group(/^Custom · 1$/)).getAllByRole('listitem');
    expect(within(custom[0]).getByRole('button', { name: 'Remove' })).toBeEnabled();
    await userEvent.click(screen.getByRole('button', { name: 'Closed folders' }));
    const never = await screen.findByRole('list', { name: 'Never, not even a folder inside' });
    expect(within(never).queryAllByRole('listitem')).toHaveLength(0);
  });

  // Undefined is unknown, before the first frame and while the watch
  // reconnects: a count of 0 would say the sandbox reads nothing.
  it('draws no counts before the server answers', async () => {
    withFolders({
      always: undefined,
      never: null,
      closed: null,
    });
    reads.current = undefined;
    render(<SandboxFolderGroups path={pathOf({ folders: undefined })} />);
    for (const name of ['Custom', 'PATH', 'Tools', 'System']) {
      expect(screen.getByRole('button', { name })).toBeInTheDocument();
    }
    await userEvent.click(screen.getByRole('button', { name: 'Closed folders' }));
    const never = await screen.findByRole('list', { name: 'Never, not even a folder inside' });
    expect(within(never).queryAllByRole('listitem')).toHaveLength(0);
    const inside = screen.getByRole('list', { name: 'Only a folder inside can be granted' });
    expect(within(inside).queryAllByRole('listitem')).toHaveLength(0);
  });

  it("leaves another scope's form open when a grant lands after a switch", async () => {
    const land = withPendingGrant();
    render(<SandboxFolderGroups path={pathOf()} />);
    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    await userEvent.type(screen.getByRole('textbox'), '/srv/every');
    await userEvent.click(screen.getByRole('button', { name: 'Add' }));

    await userEvent.click(screen.getByRole('button', { name: 'pick prod' }));
    expect(screen.queryByRole('textbox')).toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    await userEvent.type(screen.getByRole('textbox'), '/srv/prod');
    await act(async () => land(true));
    expect(screen.getByRole('textbox')).toHaveValue('/srv/prod');
  });

  it("drops a cluster's draft when the cluster goes away, so it never grants to every cluster", async () => {
    const { rerender } = render(<SandboxFolderGroups path={pathOf()} />);
    await userEvent.click(screen.getByRole('button', { name: 'pick prod' }));
    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    await userEvent.type(screen.getByRole('textbox'), '/srv/prod');

    gone.add('prod');
    rerender(<SandboxFolderGroups path={pathOf()} />);
    expect(screen.queryByRole('textbox')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Add' })).toBeNull();

    gone.delete('prod');
    rerender(<SandboxFolderGroups path={pathOf()} />);
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it("drops a cluster's draft on a switch to another cluster", async () => {
    render(<SandboxFolderGroups path={pathOf()} />);
    await userEvent.click(screen.getByRole('button', { name: 'pick prod' }));
    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    await userEvent.type(screen.getByRole('textbox'), '/srv/prod');

    await userEvent.click(screen.getByRole('button', { name: 'pick staging' }));
    expect(screen.queryByRole('textbox')).toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    expect(screen.getByRole('textbox')).toHaveValue('');
  });

  it('keeps the draft through a second press of Add folder', async () => {
    render(<SandboxFolderGroups path={pathOf()} />);
    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    await userEvent.type(screen.getByRole('textbox'), '/srv/every');
    await userEvent.click(screen.getByRole('checkbox', { name: 'read and write' }));

    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    expect(screen.getByRole('textbox')).toHaveValue('/srv/every');
    expect(screen.getByRole('checkbox', { name: 'read and write' })).toBeChecked();
  });

  it('leaves a form opened since in place when a cancelled grant lands', async () => {
    const land = withPendingGrant();
    render(<SandboxFolderGroups path={pathOf()} />);
    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    await userEvent.type(screen.getByRole('textbox'), '/srv/first');
    await userEvent.click(screen.getByRole('button', { name: 'Add' }));
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));

    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    await userEvent.type(screen.getByRole('textbox'), '/srv/second');
    await act(async () => land(true));
    expect(screen.getByRole('textbox')).toHaveValue('/srv/second');
  });

  it('closes the folder-grant form on Cancel', async () => {
    render(<SandboxFolderGroups path={pathOf()} />);
    await userEvent.click(screen.getByRole('button', { name: 'Add folder' }));
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it('says Documents itself may meet a macOS prompt, and nothing before the home is known', () => {
    mac.current = true;
    withFolders({ always: [folder('/Users/ren/Desktop')] });
    const { unmount } = render(<SandboxFolderGroups path={pathOf()} />);
    expect(screen.getByText('macOS may ask you to let Kubetail reach this folder.')).toBeInTheDocument();
    unmount();

    withFolders({ always: [folder('/Users/ren/Desktop')], wide: null });
    render(<SandboxFolderGroups path={pathOf()} />);
    expect(screen.queryByText(/macOS may ask/)).toBeNull();
  });
});
