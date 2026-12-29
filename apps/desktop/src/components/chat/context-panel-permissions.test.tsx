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

import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ChatPermissionRuleUse, ChatPermissionTarget } from '@/lib/chat-permissions';

const { state, revoke, openDialog } = vi.hoisted(() => ({
  state: {
    targets: undefined as ChatPermissionTarget[] | undefined,
    phase: 'live',
    platforms: undefined as { target: string; enabled: boolean }[] | undefined,
    cloudReadFailed: false,
    watched: [] as (string | undefined)[],
  },
  revoke: vi.fn(),
  openDialog: vi.fn(),
}));
vi.mock('@/lib/chat-permissions', () => ({
  useChatPermissions: (chatID: string | undefined) => {
    state.watched.push(chatID);
    return { targets: state.targets, phase: state.phase, revoke };
  },
}));
vi.mock('@/lib/sandbox-cloud-access', () => ({
  useSandboxCloudAccess: () => ({ platforms: state.platforms, readFailed: state.cloudReadFailed }),
}));
vi.mock('@/lib/dialog', () => ({ useDialog: () => ({ openDialog }), useDialogHost: () => null }));

const { ContextPanelPermissions } = await import('./context-panel-permissions');

const rule = (id: string, over: Partial<ChatPermissionRuleUse['rule']> = {}): ChatPermissionRuleUse['rule'] => ({
  id,
  effect: 'Allow',
  accessLevel: 'Write',
  principal: null,
  target: 'Kubernetes',
  scope: 'cluster-a/default',
  service: '*',
  operation: '*',
  resource: '*',
  ...over,
});
const use = (id: string, label: string, over: Partial<ChatPermissionRuleUse> = {}): ChatPermissionRuleUse => ({
  rule: rule(id),
  place: 'Chat',
  uses: 1,
  label,
  ...over,
});
const target = (t: ChatPermissionTarget['target'], over: Partial<ChatPermissionTarget> = {}): ChatPermissionTarget => ({
  target: t,
  applicable: 0,
  unused: 0,
  used: [],
  ...over,
});

const platformRow = (name: string) => screen.getByText(name, { selector: 'span' }).parentElement!;

beforeEach(() => {
  vi.clearAllMocks();
  state.watched = [];
  state.phase = 'live';
  state.cloudReadFailed = false;
  state.platforms = [
    { target: 'GitHub', enabled: true },
    { target: 'AWS', enabled: false },
    { target: 'Azure', enabled: true },
  ];
  state.targets = [
    target('Kubernetes', {
      applicable: 3,
      unused: 1,
      used: [
        use('r1', 'Write in default', { uses: 3 }),
        use('r2', 'Read Secrets in payments', { place: 'Always', rule: rule('r2', { accessLevel: 'DataRead' }) }),
      ],
    }),
    target('GitHub', { applicable: 1, unused: 0, used: [use('r3', 'Write in kubetail-org/kubetail')] }),
    target('AWS', { applicable: 1, unused: 1 }),
    target('GCP'),
    target('Azure', { applicable: 2, unused: 2 }),
  ];
});

describe('ContextPanelPermissions', () => {
  it("watches the chat's permissions under its heading", () => {
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(state.watched.at(-1)).toBe('chat-1');
    expect(screen.getByRole('region', { name: 'Permission grants' })).toBeInTheDocument();
  });

  it('on a chat not yet started, says no grant is used', async () => {
    const user = userEvent.setup();
    render(<ContextPanelPermissions chatID={undefined} clusterID="cluster-a" />);
    expect(state.watched.at(-1)).toBeUndefined();
    expect(screen.getByRole('region', { name: 'Permission grants' })).toHaveTextContent('No grants used yet.');
    await user.click(screen.getByRole('button', { name: 'See all' }));
    expect(openDialog).toHaveBeenCalledWith('settings', { tab: 'Permissions', clusterId: 'cluster-a' });
  });

  // The cluster always shows; a cloud platform only while its switch is on in this build.
  it('lists the cluster and each cloud platform the sandbox can reach, with what went unused', () => {
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    const names = screen.getAllByText(/^(Cluster|GitHub|AWS|Google Cloud|Azure)$/).map((n) => n.textContent);
    expect(names).toEqual(['Cluster', 'GitHub', 'Azure']);
    expect(platformRow('Cluster')).toHaveTextContent(/^Cluster1 unused$/);
    expect(platformRow('GitHub')).toHaveTextContent(/^GitHub$/);
    expect(platformRow('Azure')).toHaveTextContent(/^Azure2 unused$/);
  });

  it('lists no platform until the first answer', () => {
    state.targets = undefined;
    state.platforms = undefined;
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(screen.getByRole('button', { name: 'See all' })).toBeInTheDocument();
    expect(screen.queryByText('Cluster')).not.toBeInTheDocument();
    expect(screen.queryByText('No grants apply to this chat.')).not.toBeInTheDocument();
  });

  it('leaves out a platform no grant applies to', () => {
    state.targets = [target('Kubernetes'), target('GitHub', { applicable: 1, unused: 1 }), target('Azure')];
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(screen.queryByText('Cluster')).not.toBeInTheDocument();
    expect(screen.queryByText('Azure')).not.toBeInTheDocument();
    expect(platformRow('GitHub')).toHaveTextContent(/^GitHub1 unused$/);
    expect(screen.queryByText('No grants apply to this chat.')).not.toBeInTheDocument();
  });

  // A GitHub grant applies, so until its switch is read the panel can say nothing of it.
  it('says no grant applies only once the cloud switches are read', () => {
    state.targets = [target('Kubernetes'), target('GitHub', { applicable: 1, unused: 1 })];
    state.platforms = undefined;
    const { rerender } = render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(screen.queryByText('No grants apply to this chat.')).not.toBeInTheDocument();
    expect(screen.queryByText('The cloud platforms’ switches could not be read.')).not.toBeInTheDocument();

    state.cloudReadFailed = true;
    rerender(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(screen.queryByText('No grants apply to this chat.')).not.toBeInTheDocument();
    expect(screen.getByText('The cloud platforms’ switches could not be read.')).toBeInTheDocument();

    state.cloudReadFailed = false;
    state.platforms = [{ target: 'GitHub', enabled: true }];
    rerender(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(platformRow('GitHub')).toHaveTextContent(/^GitHub1 unused$/);

    state.platforms = [{ target: 'GitHub', enabled: false }];
    rerender(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(screen.getByText('No grants apply to this chat.')).toBeInTheDocument();
  });

  // A switch no cloud grant depends on is no reason to wait.
  it('says no grant applies with the switches unread when no cloud grant applies', () => {
    state.targets = [target('Kubernetes'), target('GitHub')];
    state.platforms = undefined;
    state.cloudReadFailed = true;
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(screen.getByText('No grants apply to this chat.')).toBeInTheDocument();
    expect(screen.queryByText('The cloud platforms’ switches could not be read.')).not.toBeInTheDocument();
  });

  // jsdom has no hover, so this pins the classes that keep a hidden Revoke from taking a
  // tap; a keyboard still reaches it.
  it('keeps a hidden Revoke from taking a press, and reaches it by keyboard', async () => {
    const user = userEvent.setup();
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    const action = within(screen.getByRole('list', { name: 'Cluster' })).getAllByTestId('revoke-action')[0];
    expect(action).toHaveClass('pointer-events-none', 'group-hover/row:pointer-events-auto');
    expect(action).toHaveClass('group-focus-within/row:pointer-events-auto');
    await user.tab(); // See all
    await user.tab();
    expect(screen.getByRole('button', { name: 'Revoke: Write in default' })).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(revoke).toHaveBeenCalledWith(expect.objectContaining({ label: 'Write in default' }));
  });

  it('says so when no grant applies on any platform', () => {
    state.targets = [target('Kubernetes'), target('GitHub')];
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(screen.getByText('No grants apply to this chat.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'See all' })).toBeInTheDocument();
  });

  it('shows the cluster alone until the cloud switches are read', () => {
    state.platforms = undefined;
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(screen.getByText('Cluster')).toBeInTheDocument();
    expect(screen.queryByText('GitHub')).not.toBeInTheDocument();
  });

  it('lists each rule used, led by its access level, with where it lives and how often', () => {
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    const items = within(screen.getByRole('list', { name: 'Cluster' })).getAllByRole('listitem');
    expect(items[0]).toHaveTextContent('Write in defaultThis chat · 3 uses');
    expect(within(items[0]).getByRole('img', { name: 'Write' })).toBeInTheDocument();
    expect(items[1]).toHaveTextContent('Read Secrets in paymentsAlways · 1 use');
    expect(within(items[1]).getByRole('img', { name: 'Data read' })).toBeInTheDocument();
  });

  it.each([
    ['AccessControl', 'Access control'],
    ['Destructive', 'Destructive'],
    ['Read', 'Read'],
    ['Reach', 'Reach'],
  ] as const)('names a %s grant by its level', (accessLevel, name) => {
    state.targets = [
      target('Kubernetes', { applicable: 1, used: [use('r1', 'A rule', { rule: rule('r1', { accessLevel }) })] }),
    ];
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    const item = within(screen.getByRole('list', { name: 'Cluster' })).getByRole('listitem');
    expect(within(item).getByRole('img', { name })).toBeInTheDocument();
  });

  // A rule's scope is cluster text.
  it('spells an invisible character in a label', () => {
    state.targets = [target('Kubernetes', { applicable: 1, used: [use('r1', 'Write in prod\u202Eue')] })];
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    const item = within(screen.getByRole('list', { name: 'Cluster' })).getByRole('listitem');
    expect(item.querySelector('mark')).toHaveTextContent('\\u{202E}');
  });

  it("revokes a chat's rule at once", async () => {
    const user = userEvent.setup();
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    await user.click(screen.getByRole('button', { name: 'Revoke: Write in default' }));
    expect(revoke).toHaveBeenCalledWith(state.targets![0].used[0]);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('revokes an always rule only once the user confirms it reaches every chat on the cluster', async () => {
    const user = userEvent.setup();
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    await user.click(screen.getByRole('button', { name: 'Revoke: Read Secrets in payments' }));
    expect(revoke).not.toHaveBeenCalled();
    const dialog = await screen.findByRole('dialog', { name: 'Revoke for every chat?' });
    expect(dialog).toHaveTextContent(
      'This removes the rule that lets agents read Secrets in payments in every chat on this cluster, including the turns running now.',
    );
    await user.click(within(dialog).getByRole('button', { name: 'Revoke' }));
    expect(revoke).toHaveBeenCalledWith(state.targets![0].used[1]);
  });

  it("names every chat, not the cluster, for a cloud platform's always rule", async () => {
    const user = userEvent.setup();
    state.targets = [
      target('Kubernetes'),
      target('GitHub', { applicable: 1, used: [use('r3', 'Write in kubetail-org/kubetail', { place: 'Always' })] }),
    ];
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    await user.click(screen.getByRole('button', { name: 'Revoke: Write in kubetail-org/kubetail' }));
    const dialog = await screen.findByRole('dialog');
    expect(dialog).toHaveTextContent(
      'This removes the rule that lets agents write in kubetail-org/kubetail in every chat, including the turns',
    );
  });

  // An edit keeps the rule's id, and can keep its label, so the confirm must not remove
  // what it no longer drew.
  const edit = (over: Partial<ChatPermissionRuleUse['rule']>) => (t: ChatPermissionTarget) => ({
    ...t,
    used: t.used.map((u) => (u.rule.id === 'r2' ? { ...u, rule: { ...u.rule, ...over } } : u)),
  });
  it.each([
    ['is edited to another scope', edit({ scope: 'cluster-a/billing' })],
    ['is edited to a narrower resource that keeps its label', edit({ service: '', resource: 'secrets' })],
    ['is edited to another platform', edit({ target: 'AWS' })],
    [
      'is removed in another window',
      (t: ChatPermissionTarget) => ({ ...t, used: t.used.filter((u) => u.rule.id !== 'r2') }),
    ],
  ])('closes the confirm when its rule %s', async (_, change) => {
    const user = userEvent.setup();
    const { rerender } = render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    await user.click(screen.getByRole('button', { name: 'Revoke: Read Secrets in payments' }));
    await screen.findByRole('dialog');
    state.targets = state.targets!.map((t) => (t.target === 'Kubernetes' ? change(t) : t));
    rerender(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(revoke).not.toHaveBeenCalled();
  });

  it('keeps the confirm open while its rule holds', async () => {
    const user = userEvent.setup();
    const { rerender } = render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    await user.click(screen.getByRole('button', { name: 'Revoke: Read Secrets in payments' }));
    state.targets = state.targets!.map((t) => ({ ...t, used: t.used.map((u) => ({ ...u, uses: u.uses + 1 })) }));
    rerender(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(await screen.findByRole('dialog')).toBeInTheDocument();
  });

  it('says the permissions could not be read when the watch is refused', () => {
    state.targets = undefined;
    state.phase = 'failed';
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(screen.getByText('The chat’s permissions could not be read.')).toBeInTheDocument();
  });

  it('names a Revoke with its label spelled, and wraps a long label', () => {
    state.targets = [target('Kubernetes', { applicable: 1, used: [use('r1', 'Write in prod\u202Eue')] })];
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    expect(screen.getByRole('button', { name: 'Revoke: Write in prod\\u{202E}ue' })).toBeInTheDocument();
    expect(screen.getByText('Write in prod', { exact: false })).toHaveClass('wrap-anywhere');
  });

  it('keeps an always rule when the user cancels', async () => {
    const user = userEvent.setup();
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    await user.click(screen.getByRole('button', { name: 'Revoke: Read Secrets in payments' }));
    await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Cancel' }));
    expect(revoke).not.toHaveBeenCalled();
  });

  it('keeps an always rule when the user dismisses the confirm', async () => {
    const user = userEvent.setup();
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    await user.click(screen.getByRole('button', { name: 'Revoke: Read Secrets in payments' }));
    await screen.findByRole('dialog');
    await user.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(revoke).not.toHaveBeenCalled();
  });

  it("opens Settings › Permissions on the chat's cluster from See all", async () => {
    const user = userEvent.setup();
    render(<ContextPanelPermissions chatID="chat-1" clusterID="cluster-a" />);
    await user.click(screen.getByRole('button', { name: 'See all' }));
    expect(openDialog).toHaveBeenCalledWith('settings', { tab: 'Permissions', clusterId: 'cluster-a' });
  });

  it('opens every rule from See all in a window with no cluster', async () => {
    const user = userEvent.setup();
    render(<ContextPanelPermissions chatID="chat-1" clusterID={undefined} />);
    await user.click(screen.getByRole('button', { name: 'See all' }));
    expect(openDialog).toHaveBeenCalledWith('settings', 'Permissions');
  });
});
