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

import { render, renderHook, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { PermissionMode } from '@/gql/graphql';

// The cluster's mode, as Settings › Permissions gives it: an entry of its own
// for cluster 1, the default for every other. It starts a new chat alone.
const { usePermissionModesMock } = vi.hoisted(() => ({ usePermissionModesMock: vi.fn() }));
vi.mock('@/lib/permission-settings', () => ({ usePermissionModes: usePermissionModesMock }));

const { ModePopover, OutsideModePopover, useClusterMode } = await import('./mode-popover');
const { runScope } = await import('@/lib/when-settings-apply');

// A command's card names the run that started it, whose settings every card of the run shares.
const RUN = runScope('its turn');
const RUN_APPLIES =
  "Applies to its turn's next actions, and to the commands and agents it starts after. Commands already running keep the sandbox they started in. The chat and its other work keep their settings.";

const onOpenSettings = vi.fn();

const clusterAt = (mode: PermissionMode, defaultMode: PermissionMode = 'Manual') => {
  usePermissionModesMock.mockReturnValue({
    targets: [{ target: 'Kubernetes', defaultMode, accounts: [{ clusterID: '1', mode }] }],
  });
};

const onPick = vi.fn();
const trigger = () => screen.getByRole('button', { name: /^Permission mode:/ });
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
  it("names the chat's mode", () => {
    render(<ModePopover mode="ReadOnly" onPick={onPick} onOpenSettings={onOpenSettings} />);
    expect(trigger()).toHaveTextContent('Read-only');
  });

  // The Local Server decides a chat's actions on its cluster under the chat's mode
  // alone, so the button draws no cap.
  it('shows an existing chat at Manual on a Read-only cluster as Manual', async () => {
    const user = userEvent.setup();
    render(<ModePopover mode="Manual" onPick={onPick} onOpenSettings={onOpenSettings} />);
    expect(trigger()).toHaveTextContent('Manual');
    await open(user);
    expect(row(/^Manual/)).toHaveAttribute('aria-pressed', 'true');
    expect(row(/^Manual/)).toBeEnabled();
    expect(row(/^Manual/)).not.toHaveTextContent('Not allowed');
  });

  // The button keeps its place so the model picker beside it does not move.
  it('keeps its place, disabled and naming no mode, until the mode is known', () => {
    const view = render(<ModePopover mode="Manual" onPick={onPick} onOpenSettings={onOpenSettings} />);
    const { className } = trigger();
    view.rerender(<ModePopover mode={undefined} onPick={onPick} onOpenSettings={onOpenSettings} />);
    const placeholder = screen.getByRole('button', { name: 'Permission mode' });
    expect(placeholder).toBeDisabled();
    expect(placeholder).toHaveTextContent('');
    expect(placeholder.className).toBe(className);
  });

  it("says what each mode does, and checks the chat's", async () => {
    const user = userEvent.setup();
    render(<ModePopover mode="Manual" onPick={onPick} onOpenSettings={onOpenSettings} />);
    await open(user);
    expect(row(/^Manual/)).toHaveAttribute('aria-pressed', 'true');
    expect(row(/^Manual/)).toHaveTextContent(
      'Normal reads are allowed without asking. Secrets and changes require permission.',
    );
    expect(row(/^Read-only/)).toHaveTextContent(
      'Normal reads are allowed without asking. Secrets require permission. Changes are always refused.',
    );
    expect(row(/^Read-only/)).toHaveAttribute('aria-pressed', 'false');
  });

  it('says running work keeps its settings', async () => {
    const user = userEvent.setup();
    render(<ModePopover mode="Manual" onPick={onPick} onOpenSettings={onOpenSettings} />);
    await open(user);
    expect(screen.getByText('Work already running keeps the settings it started with.')).toBeInTheDocument();
  });

  it("sets the chat's mode on a click, and closes", async () => {
    const user = userEvent.setup();
    render(<ModePopover mode="Manual" onPick={onPick} onOpenSettings={onOpenSettings} />);
    await open(user);
    await user.click(row(/^Read-only/));
    expect(onPick).toHaveBeenCalledWith('ReadOnly');
    await waitFor(() => expect(screen.queryByText('Permission mode')).toBeNull());
  });

  it('sends nothing for the mode the chat already has', async () => {
    const user = userEvent.setup();
    render(<ModePopover mode="ReadOnly" onPick={onPick} onOpenSettings={onOpenSettings} />);
    await open(user);
    await user.click(row(/^Read-only/));
    expect(onPick).not.toHaveBeenCalled();
  });

  it('never offers Auto yet', async () => {
    const user = userEvent.setup();
    render(<ModePopover mode="ReadOnly" onPick={onPick} onOpenSettings={onOpenSettings} />);
    await open(user);
    expect(row(/^Manual/)).toBeEnabled();
    expect(row(/^Auto/)).toBeDisabled();
    expect(row(/^Auto/)).toHaveTextContent(/^AutoComing soon$/);
  });

  it('opens Settings › Permissions, closing itself', async () => {
    const user = userEvent.setup();
    render(<ModePopover mode="Manual" onPick={onPick} onOpenSettings={onOpenSettings} />);
    await open(user);
    await user.click(screen.getByRole('button', { name: 'Open Settings › Permissions' }));
    expect(onOpenSettings).toHaveBeenCalledOnce();
    expect(onPick).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByText('Permission mode')).toBeNull());
  });

  it('is disabled while a set is in flight', () => {
    render(<ModePopover mode="Manual" disabled onPick={onPick} onOpenSettings={onOpenSettings} />);
    expect(trigger()).toBeDisabled();
  });
});

// A menu left open would take a pick over a mode that may be out of date.
it.each([
  [
    'ModePopover',
    (disabled: boolean) => (
      <ModePopover mode="Manual" disabled={disabled} onPick={onPick} onOpenSettings={onOpenSettings} />
    ),
  ],
  [
    'OutsideModePopover',
    (disabled: boolean) => <OutsideModePopover disabled={disabled} onOpenSettings={onOpenSettings} />,
  ],
])('%s closes its menu when it is disabled, and leaves it closed', async (_, draw) => {
  const user = userEvent.setup();
  const view = render(draw(false));
  await open(user);
  view.rerender(draw(true));
  await waitFor(() => expect(screen.queryByText('Permission mode')).toBeNull());
  expect(trigger()).toBeDisabled();
  view.rerender(draw(false));
  expect(trigger()).toBeEnabled();
  expect(screen.queryByText('Permission mode')).toBeNull();
});

describe('useClusterMode', () => {
  const clusterModeOf = (clusterID: string | undefined) => renderHook(() => useClusterMode(clusterID)).result.current;

  it("is the cluster's own mode, else the default's", () => {
    clusterAt('ReadOnly', 'Manual');
    expect(clusterModeOf('1').clusterMode).toBe('ReadOnly');
    expect(clusterModeOf('2').clusterMode).toBe('Manual');
  });

  it('is undefined until the Local Server says, and with no cluster', () => {
    usePermissionModesMock.mockReturnValue({ targets: undefined });
    expect(clusterModeOf('1').clusterMode).toBeUndefined();
    clusterAt('Manual');
    expect(clusterModeOf(undefined).clusterMode).toBeUndefined();
  });
});

describe('OutsideModePopover', () => {
  it('says every command asks, and opens Settings › Permissions, closing itself', async () => {
    const user = userEvent.setup();
    render(<OutsideModePopover onOpenSettings={onOpenSettings} />);
    await user.click(screen.getByRole('button', { name: 'Permission mode: Manual' }));
    expect(await screen.findByText(/every command asks you first, reads included/)).toBeInTheDocument();
    expect(screen.getByText('Work already running keeps the settings it started with.')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Open Settings › Permissions' }));
    expect(onOpenSettings).toHaveBeenCalledOnce();
    await waitFor(() => expect(screen.queryByText('Permission mode')).toBeNull());
  });

  it("says a running task's change reaches its run and not the commands already running, on a card's chip", async () => {
    const user = userEvent.setup();
    render(<OutsideModePopover onOpenSettings={onOpenSettings} scope={RUN} />);
    const chip = screen.getByRole('button', { name: 'Permission mode: Manual' });
    expect(chip.querySelector('svg')).toHaveClass('lucide-chevron-down');
    await user.click(chip);
    expect(await screen.findByText(RUN_APPLIES)).toBeInTheDocument();
  });
});

describe('ModePopover for a running task', () => {
  it("says the change reaches the card's run and not the commands already running, on a chip with a chevron", async () => {
    const user = userEvent.setup();
    render(<ModePopover mode="Manual" onPick={onPick} onOpenSettings={onOpenSettings} scope={RUN} />);
    expect(trigger().querySelector('svg')).toHaveClass('lucide-chevron-down');
    await open(user);
    expect(screen.getByText(RUN_APPLIES)).toBeInTheDocument();
    expect(screen.queryByText('Work already running keeps the settings it started with.')).toBeNull();
  });
});
