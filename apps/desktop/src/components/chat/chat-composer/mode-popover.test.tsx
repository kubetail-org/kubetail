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

import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { PermissionMode } from '@/gql/graphql';
import { MODES } from '@/lib/permission-modes';
import { clusterRecord } from '@/test-utils';

// The cluster's mode, as Settings › Permissions gives it: an entry of its own
// for cluster 1, the default for every other.
const { usePermissionModesMock } = vi.hoisted(() => ({ usePermissionModesMock: vi.fn() }));
vi.mock('@/lib/permission-settings', () => ({ usePermissionModes: usePermissionModesMock }));
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: () => ({ clusters: [{ ...clusterRecord({ context: 'prod' }), id: '1' }] }),
}));

const { ModePopover, OutsideModePopover, useClusterMode } = await import('./mode-popover');

const onOpenSettings = vi.fn();

// The popover with its cluster's mode read as the composer reads it.
function Harness(props: Omit<Parameters<typeof ModePopover>[0], 'clusterMode' | 'onOpenSettings'>) {
  return (
    <ModePopover {...props} clusterMode={useClusterMode(props.clusterID).clusterMode} onOpenSettings={onOpenSettings} />
  );
}

const clusterAt = (mode: PermissionMode, defaultMode: PermissionMode = 'Manual') => {
  usePermissionModesMock.mockReturnValue({
    targets: [{ target: 'Kubernetes', defaultMode, accounts: [{ clusterID: '1', mode }] }],
  });
};

const onPick = vi.fn();
const trigger = Object.assign(() => screen.getByRole('button', { name: /^Permission mode:/ }), {
  // The trigger's look, which the placeholder shares.
  classes: ['shrink-0', 'px-1', 'text-sm', 'font-normal', 'text-muted-foreground'],
});
// The placeholder drawn while no mode can be named.
const placeholder = () => screen.getByRole('button', { name: 'Permission mode' });
// The labels whose widths a button reserves, drawn by no text of their own.
const reservedLabels = (el: HTMLElement) =>
  [...el.querySelectorAll<HTMLElement>('[data-label]')].map((s) => s.dataset.label);
const row = (name: RegExp) => screen.getByRole('button', { name });

async function open(user: ReturnType<typeof userEvent.setup>) {
  await user.click(trigger());
  return screen.findByText('Permission mode');
}

beforeEach(() => {
  vi.clearAllMocks();
  clusterAt('Manual');
});

describe('ModePopover', () => {
  it("names the cluster's mode while the chat follows it", () => {
    render(<Harness clusterID="1" mode={null} onPick={onPick} />);
    expect(trigger()).toHaveTextContent('Manual');
  });

  it("names the chat's own mode, never looser than the cluster's", () => {
    const view = render(<Harness clusterID="1" mode="ReadOnly" onPick={onPick} />);
    expect(trigger()).toHaveTextContent('Read-only');
    // A stored Auto under a cluster at Manual is decided as Manual.
    view.rerender(<Harness clusterID="1" mode="Auto" onPick={onPick} />);
    expect(trigger()).toHaveTextContent('Manual');
  });

  it("takes a cluster without a mode of its own at the default's", () => {
    usePermissionModesMock.mockReturnValue({
      targets: [{ target: 'Kubernetes', defaultMode: 'ReadOnly', accounts: [] }],
    });
    render(<Harness clusterID="1" mode={null} onPick={onPick} />);
    expect(trigger()).toHaveTextContent('Read-only');
  });

  it('names no mode until both modes are known', () => {
    usePermissionModesMock.mockReturnValue({ targets: undefined });
    const view = render(<Harness clusterID="1" mode={null} onPick={onPick} />);
    expect(screen.queryByRole('button', { name: /^Permission mode:/ })).toBeNull();
    expect(placeholder()).toBeDisabled();
    clusterAt('Manual');
    view.rerender(<Harness clusterID="1" mode={undefined} onPick={onPick} />);
    expect(screen.queryByRole('button', { name: /^Permission mode:/ })).toBeNull();
    expect(placeholder()).toBeDisabled();
  });

  // The watch folds with hold: false (#2496), so a reconnect leaves no mode to
  // draw. A disabled placeholder holds the button's width meanwhile, so the
  // model picker beside it stays put; jsdom has no layout, so the width is
  // pinned as the labels both reserve.
  it('keeps its place, naming no mode, while the modes watch reconnects', () => {
    const view = render(<Harness clusterID="1" mode={null} onPick={onPick} />);
    expect(trigger()).toHaveTextContent(/^Manual$/);
    expect(reservedLabels(trigger())).toEqual(MODES.map((m) => m.label));

    usePermissionModesMock.mockReturnValue({ targets: undefined, readError: null });
    view.rerender(<Harness clusterID="1" mode={null} onPick={onPick} />);
    expect(screen.queryByRole('button', { name: /^Permission mode:/ })).toBeNull();
    expect(placeholder()).toBeDisabled();
    expect(placeholder()).toHaveTextContent(/^$/);
    expect(placeholder()).toHaveClass(...trigger.classes);
    expect(reservedLabels(placeholder())).toEqual(MODES.map((m) => m.label));

    clusterAt('ReadOnly');
    view.rerender(<Harness clusterID="1" mode={null} onPick={onPick} />);
    expect(trigger()).toHaveTextContent(/^Read-only$/);
    expect(screen.queryByRole('button', { name: 'Permission mode' })).toBeNull();
  });

  it('says what each mode does, and checks the mode in effect', async () => {
    const user = userEvent.setup();
    render(<Harness clusterID="1" mode={null} onPick={onPick} />);
    await open(user);
    expect(row(/^Manual/)).toHaveAttribute('aria-pressed', 'true');
    expect(row(/^Manual/)).toHaveTextContent('By default, a chat asks before each change.');
    expect(row(/^Read-only/)).toHaveTextContent('Changes are refused.');
    expect(row(/^Read-only/)).toHaveAttribute('aria-pressed', 'false');
  });

  it("sets the chat's mode on a click, and closes", async () => {
    const user = userEvent.setup();
    render(<Harness clusterID="1" mode={null} onPick={onPick} />);
    await open(user);
    await user.click(row(/^Read-only/));
    expect(onPick).toHaveBeenCalledWith('ReadOnly');
    await waitFor(() => expect(screen.queryByText('Permission mode')).toBeNull());
  });

  it('sends nothing for the mode the chat already has', async () => {
    const user = userEvent.setup();
    render(<Harness clusterID="1" mode="ReadOnly" onPick={onPick} />);
    await open(user);
    await user.click(row(/^Read-only/));
    expect(onPick).not.toHaveBeenCalled();
  });

  // A click on the ticked row would pin the cluster's mode on a chat that
  // follows it, capping every account the chat acts on.
  it('sends nothing for the mode in effect on a chat that follows its cluster', async () => {
    const user = userEvent.setup();
    render(<Harness clusterID="1" mode={null} onPick={onPick} />);
    await open(user);
    await user.click(row(/^Manual/));
    expect(onPick).not.toHaveBeenCalled();
  });

  it('sends nothing for the mode in effect when the chat holds a looser one', async () => {
    const user = userEvent.setup();
    clusterAt('ReadOnly');
    render(<Harness clusterID="1" mode="Manual" onPick={onPick} />);
    await open(user);
    await user.click(row(/^Read-only/));
    expect(onPick).not.toHaveBeenCalled();
  });

  // The Local Server refuses a mode looser than the cluster's account, and Auto
  // is not offered yet.
  it('offers Manual only where the cluster allows it, and never Auto', async () => {
    const user = userEvent.setup();
    clusterAt('ReadOnly');
    render(<Harness clusterID="1" mode={null} onPick={onPick} />);
    await open(user);
    expect(row(/^Read-only/)).toBeEnabled();
    expect(row(/^Manual/)).toBeDisabled();
    expect(row(/^Manual/)).toHaveTextContent('Not allowed on prod.');
    expect(row(/^Auto/)).toBeDisabled();
    expect(row(/^Auto/)).toHaveTextContent(/^AutoComing soon$/);
  });

  it('speaks of its cluster while the clusters list lacks it', async () => {
    const user = userEvent.setup();
    clusterAt('Manual', 'ReadOnly');
    render(<Harness clusterID="2" mode={null} onPick={onPick} />);
    await open(user);
    expect(row(/^Manual/)).toHaveTextContent('Not allowed on its cluster.');
  });

  it('opens Settings › Permissions, closing itself', async () => {
    const user = userEvent.setup();
    render(<Harness clusterID="1" mode={null} onPick={onPick} />);
    await open(user);
    await user.click(screen.getByRole('button', { name: 'Open Settings › Permissions' }));
    expect(onOpenSettings).toHaveBeenCalledOnce();
    expect(onPick).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByText('Permission mode')).toBeNull());
  });

  it('keeps Auto disabled on a cluster that allows it', async () => {
    const user = userEvent.setup();
    clusterAt('Auto');
    render(<Harness clusterID="1" mode={null} onPick={onPick} />);
    await open(user);
    expect(row(/^Manual/)).toBeEnabled();
    expect(row(/^Auto/)).toBeDisabled();
  });

  it('is disabled while a set is in flight', () => {
    render(<Harness clusterID="1" mode={null} disabled onPick={onPick} />);
    expect(trigger()).toBeDisabled();
  });
});

describe('OutsideModePopover', () => {
  it('says every command asks, and opens Settings › Permissions, closing itself', async () => {
    const user = userEvent.setup();
    render(<OutsideModePopover onOpenSettings={onOpenSettings} />);
    await user.click(screen.getByRole('button', { name: 'Permission mode: Manual' }));
    expect(await screen.findByText(/every command asks you first, reads included/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Open Settings › Permissions' }));
    expect(onOpenSettings).toHaveBeenCalledOnce();
    await waitFor(() => expect(screen.queryByText('Permission mode')).toBeNull());
  });
});
