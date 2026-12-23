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

import { cleanup, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { SandboxDefaults } from '@/lib/sandbox-defaults';
import type { SandboxSettingsPatch } from '@/lib/sandbox-settings';
import { sandboxDefaultsOf } from '@/test-utils';

// The seams: each scope's watched default, and its change, recorded; the
// clusters dev and prod, dev listed first; the scope picker, a button that
// picks prod.
const { defaults, clusters, setMock, clearMock } = vi.hoisted(() => {
  const byScope: Record<string, SandboxDefaults | undefined> = {};
  return {
    defaults: { byScope, live: true, switching: false, everyClusterChanged: false },
    clusters: { present: [] as { id: string }[] },
    setMock: vi.fn(),
    clearMock: vi.fn(),
  };
});
vi.mock('@/lib/sandbox-defaults', () => ({
  useSandboxDefaults: (clusterID: string | undefined) => ({
    sandboxDefaults: clusterID ? defaults.byScope[clusterID] : undefined,
    live: defaults.live,
  }),
  useSandboxDefaultsSwitch: (clusterID: string | null) => ({
    switching: defaults.switching,
    set: (patch: SandboxSettingsPatch) => setMock(clusterID, patch),
    clear: (expected: SandboxSettingsPatch) => clearMock(clusterID, expected),
    everyClusterChanged: defaults.everyClusterChanged,
  }),
}));
vi.mock('@/lib/cluster-scope', () => ({
  useScope: (picked: string) => ({
    present: clusters.present,
    archived: [],
    cluster: clusters.present.find((c) => c.id === picked),
  }),
}));
vi.mock('./scope-picker', () => ({
  ScopePicker: ({ onPick, everyCluster }: { onPick: (picked: string) => void; everyCluster?: boolean }) => (
    <button type="button" data-every-cluster={String(everyCluster)} onClick={() => onPick('prod')}>
      pick prod
    </button>
  ),
}));

const { SandboxNewChats, SandboxNewChatsEverywhere } = await import('./sandbox-new-chats');

const toggle = () => screen.getByRole('switch', { name: 'Start new chats in the sandbox' });
const networkToggle = () => screen.getByRole('switch', { name: 'Start new chats with full network access' });
const cloudToggle = (name: string) => screen.getByRole('switch', { name: `Start new chats with ${name} on` });
const RESET_SWITCH = "Use every cluster's: Start new chats in the sandbox";
const RESET_NETWORK = "Use every cluster's: Start new chats with full network access";
const NETWORK_DIALOG = 'Start new chats with full network access?';
const SANDBOXED = sandboxDefaultsOf();
const OUTSIDE = sandboxDefaultsOf({ enabled: { value: false, source: 'Global' } });
const OWN_SANDBOXED = sandboxDefaultsOf({ enabled: { value: true, source: 'Cluster' } });
const OWN_OUTSIDE = sandboxDefaultsOf({ enabled: { value: false, source: 'Cluster' } });

beforeEach(() => {
  vi.clearAllMocks();
  clusters.present = [{ id: 'dev' }, { id: 'prod' }];
  defaults.byScope = { '': SANDBOXED, dev: SANDBOXED, prod: SANDBOXED };
  defaults.live = true;
  defaults.switching = false;
  defaults.everyClusterChanged = false;
});

describe('SandboxNewChats', () => {
  it('offers no change of a default held through a reconnect', () => {
    const props = { everyCluster: SANDBOXED, fullNetworkAvailable: true };
    const view = render(<SandboxNewChats {...props} />);
    expect(toggle()).toBeInTheDocument();
    defaults.live = false;
    view.rerender(<SandboxNewChats {...props} />);
    expect(screen.queryByRole('switch')).toBeNull();
  });

  // Every cluster's default is the status card's switch.
  it('picks among the clusters alone, the first listed until one is picked', async () => {
    const user = userEvent.setup();
    defaults.byScope = { '': SANDBOXED, dev: SANDBOXED, prod: OWN_OUTSIDE };
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(screen.getByRole('button', { name: 'pick prod' })).toHaveAttribute('data-every-cluster', 'false');
    expect(toggle()).toBeChecked();

    await user.click(screen.getByRole('button', { name: 'pick prod' }));
    expect(toggle()).not.toBeChecked();
  });

  it('draws nothing with no cluster', () => {
    clusters.present = [];
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(screen.queryByRole('switch')).toBeNull();
    expect(screen.queryByText('New chats on a cluster')).toBeNull();
  });

  it('draws nothing until the default arrives', () => {
    defaults.byScope = {};
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(screen.queryByRole('switch')).toBeNull();
  });

  it("draws a cluster's default, worded as what new chats start with", () => {
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(toggle()).toBeChecked();
    expect(screen.getByText(/Chats that exist keep their own settings/)).toBeInTheDocument();
    expect(toggle().closest('li')).toHaveTextContent(/Follows every cluster's setting/);
    expect(screen.queryByRole('button', { name: /^Use every cluster's/ })).toBeNull();
  });

  // Widening what a new chat's commands reach is said before it is done.
  it('starts new chats outside only once the dialog is confirmed', async () => {
    const user = userEvent.setup();
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);

    await user.click(toggle());
    let dialog = await screen.findByRole('dialog', { name: 'Start new chats outside the sandbox?' });
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(setMock).not.toHaveBeenCalled();

    await user.click(toggle());
    dialog = await screen.findByRole('dialog', { name: 'Start new chats outside the sandbox?' });
    await user.click(within(dialog).getByRole('button', { name: 'Start outside the sandbox' }));
    expect(setMock).toHaveBeenCalledWith('dev', { enabled: false });
  });

  it('keeps new chats in the sandbox when the dialog is dismissed', async () => {
    const user = userEvent.setup();
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    await user.click(toggle());
    await screen.findByRole('dialog');
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(setMock).not.toHaveBeenCalled();
  });

  // Narrowing needs no warning.
  it('starts new chats in the sandbox again at once', async () => {
    defaults.byScope = { '': OUTSIDE, dev: OUTSIDE };
    const user = userEvent.setup();
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(toggle()).not.toBeChecked();

    await user.click(toggle());
    expect(setMock).toHaveBeenCalledWith('dev', { enabled: true });
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('holds the switch while a change is in flight', () => {
    defaults.switching = true;
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(toggle()).toHaveAttribute('aria-disabled', 'true');
  });

  it("takes a cluster back to every cluster's at once when that keeps it in the sandbox", async () => {
    defaults.byScope = { '': SANDBOXED, dev: OWN_OUTSIDE };
    const user = userEvent.setup();
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);

    await user.click(screen.getByRole('button', { name: RESET_SWITCH }));
    expect(clearMock).toHaveBeenCalledWith('dev', { enabled: true });
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  // Whether a reset confirms rests on every cluster's value, so it waits for it.
  it("holds the reset until every cluster's default arrives", () => {
    defaults.byScope = { dev: OWN_SANDBOXED };
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(screen.getByRole('button', { name: RESET_SWITCH })).toBeDisabled();
  });

  // A reset that takes the cluster outside widens it, so it confirms too.
  it('confirms a reset that takes a cluster outside', async () => {
    defaults.byScope = { '': OUTSIDE, dev: OWN_SANDBOXED };
    const user = userEvent.setup();
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);

    await user.click(screen.getByRole('button', { name: RESET_SWITCH }));
    const dialog = await screen.findByRole('dialog', { name: 'Start new chats outside the sandbox?' });
    expect(clearMock).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole('button', { name: 'Start outside the sandbox' }));
    expect(clearMock).toHaveBeenCalledWith('dev', { enabled: false });
  });

  // The cluster's value on screen can be stale, so a reset that lands outside
  // confirms even from a cluster already outside.
  it('confirms a reset that lands outside from a cluster already outside', async () => {
    defaults.byScope = { '': OUTSIDE, dev: OWN_OUTSIDE };
    const user = userEvent.setup();
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);

    await user.click(screen.getByRole('button', { name: RESET_SWITCH }));
    expect(await screen.findByRole('dialog', { name: 'Start new chats outside the sandbox?' })).toBeInTheDocument();
    expect(clearMock).not.toHaveBeenCalled();
  });

  it("says when a reset was refused because every cluster's default changed", () => {
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(screen.queryByText(/default changed/)).toBeNull();
    cleanup();

    defaults.everyClusterChanged = true;
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(screen.getByText("Every cluster's default changed. Check it, then try again.")).toBeInTheDocument();
  });

  it("draws each of the build's capabilities, one of the cluster's own with its reset", () => {
    defaults.byScope.dev = sandboxDefaultsOf({ aws: { value: false, source: 'Cluster' } });
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(screen.getAllByRole('switch')).toEqual([toggle(), networkToggle(), cloudToggle('AWS')]);
    expect(networkToggle()).not.toBeChecked();
    expect(cloudToggle('AWS')).not.toBeChecked();
    expect(screen.getAllByRole('button', { name: /^Use every cluster's/ })).toEqual([
      screen.getByRole('button', { name: "Use every cluster's: Start new chats with AWS on" }),
    ]);
  });

  // What a command sends a platform is still the permission mode's to decide.
  it('sets a cloud platform, and takes it back, at once', async () => {
    const user = userEvent.setup();
    defaults.byScope.dev = sandboxDefaultsOf({ aws: { value: false, source: 'Cluster' } });
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    await user.click(cloudToggle('AWS'));
    expect(setMock).toHaveBeenCalledExactlyOnceWith('dev', { capabilities: { aws: true } });
    await user.click(screen.getByRole('button', { name: "Use every cluster's: Start new chats with AWS on" }));
    expect(clearMock).toHaveBeenCalledExactlyOnceWith('dev', { capabilities: { aws: true } });
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('starts new chats with network on only once the dialog is confirmed, and off at once', async () => {
    const user = userEvent.setup();
    const { unmount } = render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    await user.click(networkToggle());
    const dialog = await screen.findByRole('dialog', { name: NETWORK_DIALOG });
    expect(dialog).toHaveTextContent(
      /any server on the internet.*any folder you have granted.*Every new chat on this cluster starts with full network access/,
    );
    expect(setMock).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole('button', { name: 'Start with full network access' }));
    expect(setMock).toHaveBeenCalledExactlyOnceWith('dev', { capabilities: { fullNetwork: true } });

    defaults.byScope.dev = sandboxDefaultsOf({ fullNetwork: { value: true, source: 'Cluster' } });
    unmount();
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    await user.click(networkToggle());
    expect(setMock).toHaveBeenLastCalledWith('dev', { capabilities: { fullNetwork: false } });
  });

  it('confirms a reset that lands on network on, and no other', async () => {
    const user = userEvent.setup();
    defaults.byScope[''] = sandboxDefaultsOf({ fullNetwork: { value: true, source: 'Global' } });
    defaults.byScope.dev = sandboxDefaultsOf({ fullNetwork: { value: false, source: 'Cluster' } });
    const { unmount } = render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    await user.click(screen.getByRole('button', { name: RESET_NETWORK }));
    const dialog = await screen.findByRole('dialog', { name: NETWORK_DIALOG });
    expect(clearMock).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole('button', { name: 'Start with full network access' }));
    expect(clearMock).toHaveBeenLastCalledWith('dev', { capabilities: { fullNetwork: true } });

    defaults.byScope[''] = SANDBOXED;
    unmount();
    render(<SandboxNewChats everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    await user.click(screen.getByRole('button', { name: RESET_NETWORK }));
    expect(clearMock).toHaveBeenLastCalledWith('dev', { capabilities: { fullNetwork: false } });
  });
});

describe('SandboxNewChatsEverywhere', () => {
  // The default is kept, but a new chat starts with network off there.
  it('promises no network where the machine has none', async () => {
    const user = userEvent.setup();
    const off = 'This computer cannot give commands full network access, so new chats start with it off.';
    const { unmount } = render(
      <SandboxNewChatsEverywhere everyCluster={defaults.byScope['']} fullNetworkAvailable={false} />,
    );
    await user.click(networkToggle());
    const dialog = await screen.findByRole('dialog', { name: NETWORK_DIALOG });
    expect(dialog).toHaveTextContent(`${off} Once it can, every new chat`);
    await user.click(within(dialog).getByRole('button', { name: 'Start with full network access' }));
    expect(setMock).toHaveBeenCalledExactlyOnceWith(null, { capabilities: { fullNetwork: true } });
    unmount();

    const on = sandboxDefaultsOf({ fullNetwork: { value: true, source: 'Global' } });
    render(<SandboxNewChatsEverywhere everyCluster={on} fullNetworkAvailable={false} />);
    expect(networkToggle()).toBeChecked();
    expect(networkToggle().closest('li')).toHaveTextContent(off);
  });

  // The status card holds every cluster's switch.
  it("draws every cluster's capabilities, with no switch and nothing to go back to", async () => {
    const user = userEvent.setup();
    defaults.byScope[''] = sandboxDefaultsOf({ aws: { value: false, source: 'Global' } });
    render(<SandboxNewChatsEverywhere everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    expect(screen.getAllByRole('switch')).toEqual([networkToggle(), cloudToggle('AWS')]);
    expect(screen.queryByRole('button')).toBeNull();
    expect(screen.queryByText(/Follows every cluster's setting/)).toBeNull();

    await user.click(cloudToggle('AWS'));
    expect(setMock).toHaveBeenCalledExactlyOnceWith(null, { capabilities: { aws: true } });
  });

  it('confirms network on for every cluster', async () => {
    const user = userEvent.setup();
    render(<SandboxNewChatsEverywhere everyCluster={defaults.byScope['']} fullNetworkAvailable />);
    await user.click(networkToggle());
    const dialog = await screen.findByRole('dialog', { name: NETWORK_DIALOG });
    expect(dialog).toHaveTextContent(
      'Every new chat on a cluster without its own setting starts with full network access.',
    );
    await user.click(within(dialog).getByRole('button', { name: 'Start with full network access' }));
    expect(setMock).toHaveBeenCalledExactlyOnceWith(null, { capabilities: { fullNetwork: true } });
  });
});
