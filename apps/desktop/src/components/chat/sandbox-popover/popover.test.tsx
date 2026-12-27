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

import type { SandboxCloudAccess } from '@/lib/sandbox-cloud-access';
import { capabilitiesOf, sandboxStateOf } from '@/test-utils';

const { cloud } = vi.hoisted(() => ({ cloud: { current: {} as SandboxCloudAccess } }));
vi.mock('@/lib/sandbox-cloud-access', () => ({ useSandboxCloudAccess: () => cloud.current }));

const { SandboxPopover } = await import('./popover');
const { runScope } = await import('@/lib/when-settings-apply');

// The popover's trigger, the first button drawn.
const trigger = () => screen.getAllByRole('button')[0];
const chatSwitch = () => screen.findByRole('switch', { name: 'Run this chat in the sandbox' });
const networkSwitch = () => screen.findByRole('switch', { name: "Give this chat's commands full network access" });
const row = (control: HTMLElement) => control.parentElement!.parentElement!;
const onSwitch = vi.fn();
const onOpenSettings = vi.fn();
const props = { sandboxState: sandboxStateOf({ fullNetworkAvailable: true }), locked: false, onSwitch, onOpenSettings };

const IN = { enabled: true, capabilities: capabilitiesOf(false) };
const IN_WITH_NETWORK = { enabled: true, capabilities: capabilitiesOf(true) };
const OUTSIDE = { enabled: false, capabilities: capabilitiesOf(false) };

const APPLIES = 'Applies from your next message, or sooner if background work finishes and the agent replies.';

const cloudSwitch = (name: string) => screen.findByRole('switch', { name: `Let this chat's commands use ${name}` });
const cloudLine = (name: string) =>
  `Sandboxed commands can use ${name} as you. Applies from your next message, or sooner if background work finishes and the agent replies.`;

beforeEach(() => {
  vi.clearAllMocks();
  cloud.current = {
    platforms: [
      { target: 'AWS', enabled: true },
      { target: 'GCP', enabled: true },
    ],
    readFailed: false,
  };
});

describe('SandboxPopover', () => {
  it.each([
    [
      'in it with no network',
      IN,
      true,
      'lock',
      'Sandbox',
      'Sandbox enabled · Full network off',
      'Sandbox, full network off',
    ],
    [
      'in it with network',
      IN_WITH_NETWORK,
      true,
      'globe',
      'Sandbox',
      'Sandbox enabled · Full network on',
      'Sandbox, full network on',
    ],
    [
      'in it with a network the machine cannot give',
      IN_WITH_NETWORK,
      false,
      'lock',
      'Sandbox',
      'Sandbox enabled · Full network unavailable',
      'Sandbox, full network unavailable',
    ],
    [
      'outside it',
      { enabled: false, capabilities: capabilitiesOf(true) },
      true,
      'triangle-alert',
      'Sandbox disabled',
      'Sandbox disabled · Commands run on your machine',
      'Sandbox disabled',
    ],
  ] as const)('says a chat is %s', async (_, sandbox, fullNetworkAvailable, icon, label, tooltip, name) => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={sandbox} sandboxState={sandboxStateOf({ fullNetworkAvailable })} />);
    expect(trigger()).toHaveTextContent(new RegExp(`^${label}$`));
    expect(trigger()).toHaveAccessibleName(name);
    const drawn = ['lock', 'globe', 'triangle-alert'].filter((i) => trigger().querySelector(`.lucide-${i}`));
    expect(drawn).toEqual([icon]);

    await user.hover(trigger());
    expect(await screen.findByText(tooltip)).toBeInTheDocument();
  });

  it('says neither side while a change is unconfirmed, and keeps the press in the switch', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={IN} pending />);
    expect(trigger()).toHaveAccessibleName('Sandbox, updating');
    expect(trigger().querySelector('.lucide-lock, .lucide-globe, .lucide-triangle-alert')).toBeNull();
    await user.click(trigger());
    expect(await chatSwitch()).toBeChecked();
  });

  it('colours the badge by what a command gets', () => {
    const view = render(<SandboxPopover {...props} sandbox={IN} />);
    expect(trigger().querySelector('.lucide-lock')).toHaveClass('text-success');
    view.rerender(<SandboxPopover {...props} sandbox={IN_WITH_NETWORK} />);
    expect(trigger().querySelector('.lucide-globe')).toHaveClass('text-info');
    view.rerender(<SandboxPopover {...props} sandbox={OUTSIDE} />);
    expect(trigger().querySelector('.lucide-triangle-alert')).toHaveClass('text-warning');
  });

  // The narrow settings row shows the icon alone, whose badge says the rest.
  it('hides its label where the row is narrow', () => {
    render(<SandboxPopover {...props} sandbox={IN} />);
    expect(screen.getByText('Sandbox')).toHaveClass('@max-[15rem]/settings:sr-only');
  });

  it('is disabled, with no badge and no tooltip, until the chat is known', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={undefined} />);
    expect(trigger()).toBeDisabled();
    expect(trigger()).toHaveAccessibleName('Sandbox');
    expect(trigger().querySelector('.lucide-container')).not.toBeNull();
    expect(trigger().querySelector('.lucide-lock, .lucide-globe, .lucide-triangle-alert')).toBeNull();
    await user.hover(trigger());
    expect(screen.queryByText(/^Sandbox (enabled|disabled) ·/)).toBeNull();
  });

  it('says what full network access reaches, on and off', async () => {
    const user = userEvent.setup();
    const { rerender } = render(<SandboxPopover {...props} sandbox={IN_WITH_NETWORK} />);
    await user.click(trigger());
    expect(row(await networkSwitch())).toHaveTextContent(
      `Full network accessCommands can reach any server on the internet or your local network, but not services on this computer. ${APPLIES}`,
    );
    rerender(<SandboxPopover {...props} sandbox={IN} />);
    expect(row(await networkSwitch())).toHaveTextContent(
      `Full network accessCommands can reach only your cluster and the cloud platforms you allow. ${APPLIES}`,
    );
  });

  it('draws the sandbox, then full network access, each under its line', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={IN} />);
    await user.click(trigger());
    expect(row(await chatSwitch())).toHaveTextContent(/^SandboxCommands run in an isolated sandbox\.$/);
    expect(row(await networkSwitch())).toHaveTextContent(/^Full network access/);
    expect(screen.getAllByRole('switch')).toEqual([await chatSwitch(), await networkSwitch()]);
  });

  it('says running work keeps its settings', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={IN} />);
    await user.click(trigger());
    expect(await screen.findByText('Work already running keeps the settings it started with.')).toBeInTheDocument();
  });

  // A replay can clear a new chat's default under an open popup: unknown is neither.
  it('says nothing of where commands run while the chat is unknown', async () => {
    const user = userEvent.setup();
    const view = render(<SandboxPopover {...props} sandbox={IN} />);
    await user.click(trigger());
    await chatSwitch();
    view.rerender(<SandboxPopover {...props} sandbox={undefined} />);
    expect(row(await chatSwitch())).toHaveTextContent(/^Sandbox$/);
    expect(row(await networkSwitch())).toHaveTextContent(/^Full network access$/);
  });

  // Leaving the sandbox goes through the switch's dialog, which the popup must not take down.
  it("switches the chat outside only through the switch's dialog", async () => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={IN} />);
    await user.click(trigger());
    await user.click(await chatSwitch());
    expect(onSwitch).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Run outside the sandbox' }));
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith({ enabled: false });
  });

  it("turns network on only through the switch's dialog, and off at once", async () => {
    const user = userEvent.setup();
    const view = render(<SandboxPopover {...props} sandbox={IN} />);
    await user.click(trigger());
    await user.click(await networkSwitch());
    expect(onSwitch).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Turn on full network access' }));
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith({ capabilities: { fullNetwork: true } });

    view.rerender(<SandboxPopover {...props} sandbox={IN_WITH_NETWORK} />);
    await user.click(await networkSwitch());
    expect(onSwitch).toHaveBeenLastCalledWith({ capabilities: { fullNetwork: false } });
  });

  // A capability sleeps outside the sandbox: its stored value shows, and coming back in asks nothing.
  it("holds the network's stored value while the chat is outside", async () => {
    const user = userEvent.setup();
    const view = render(<SandboxPopover {...props} sandbox={{ enabled: false, capabilities: capabilitiesOf(true) }} />);
    await user.click(trigger());
    expect(row(await chatSwitch())).toHaveTextContent(/^SandboxCommands run on your machine as you\.$/);
    expect(await networkSwitch()).toBeChecked();
    expect(await networkSwitch()).toHaveAttribute('aria-disabled', 'true');
    expect(row(await networkSwitch())).toHaveTextContent(/^Full network accessApplies when the sandbox is on\.$/);

    await user.click(await chatSwitch());
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith({ enabled: true });
    expect(screen.queryByRole('dialog', { name: /sandbox\?|access\?/ })).toBeNull();
    view.rerender(<SandboxPopover {...props} sandbox={IN_WITH_NETWORK} />);
    expect(await networkSwitch()).toBeChecked();
    expect(await networkSwitch()).not.toHaveAttribute('aria-disabled');
  });

  it('says why network is unavailable, which a stored on can still leave', async () => {
    const user = userEvent.setup();
    const unavailable = {
      ...props,
      sandboxState: sandboxStateOf({ fullNetworkAvailable: false, fullNetworkReason: 'pasta not found' }),
    };
    const view = render(<SandboxPopover {...unavailable} sandbox={IN} />);
    await user.click(trigger());
    expect(await networkSwitch()).toHaveAttribute('aria-disabled', 'true');
    expect(row(await networkSwitch())).toHaveTextContent(
      /^Full network accessFull network access is unavailable on this computer: pasta not found$/,
    );

    view.rerender(<SandboxPopover {...unavailable} sandbox={IN_WITH_NETWORK} />);
    await user.click(await networkSwitch());
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith({ capabilities: { fullNetwork: false } });
  });

  it('holds both switches while locked', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={IN_WITH_NETWORK} locked />);
    await user.click(trigger());
    expect(await chatSwitch()).toHaveAttribute('aria-disabled', 'true');
    expect(await networkSwitch()).toHaveAttribute('aria-disabled', 'true');
  });

  it('opens Settings › Sandbox, closing itself', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={IN} />);
    await user.click(trigger());
    await user.click(await screen.findByRole('button', { name: 'Open Settings › Sandbox' }));
    expect(onOpenSettings).toHaveBeenCalledOnce();
    await waitFor(() => expect(screen.queryByRole('switch')).toBeNull());
  });

  // Only the platforms the build has, network first.
  it("draws a row for each of the build's cloud platforms under network, and sets each at once", async () => {
    const user = userEvent.setup();
    const sandbox = { enabled: true, capabilities: capabilitiesOf(false, { gcp: false, aws: true }) };
    render(<SandboxPopover {...props} sandbox={sandbox} />);
    await user.click(trigger());
    expect(screen.getAllByRole('switch')).toEqual([
      await chatSwitch(),
      await networkSwitch(),
      await cloudSwitch('AWS'),
      await cloudSwitch('Google Cloud'),
    ]);
    expect(row(await cloudSwitch('AWS'))).toHaveTextContent(`AWS${cloudLine('AWS')}`);
    expect(await cloudSwitch('AWS')).toBeChecked();

    await user.click(await cloudSwitch('AWS'));
    expect(onSwitch).toHaveBeenLastCalledWith({ capabilities: { aws: false } });
    await user.click(await cloudSwitch('Google Cloud'));
    expect(onSwitch).toHaveBeenLastCalledWith({ capabilities: { gcp: true } });
    expect(screen.queryByRole('dialog', { name: /\?/ })).toBeNull();
  });

  it("shows and holds a platform's stored value outside the sandbox, until the chat is back in", async () => {
    const user = userEvent.setup();
    const capabilities = capabilitiesOf(false, { aws: true });
    const view = render(<SandboxPopover {...props} sandbox={{ enabled: false, capabilities }} />);
    await user.click(trigger());
    expect(await cloudSwitch('AWS')).toBeChecked();
    expect(await cloudSwitch('AWS')).toHaveAttribute('aria-disabled', 'true');
    expect(row(await cloudSwitch('AWS'))).toHaveTextContent(/^AWSApplies when the sandbox is on\.$/);

    view.rerender(<SandboxPopover {...props} sandbox={{ enabled: true, capabilities }} />);
    expect(await cloudSwitch('AWS')).not.toHaveAttribute('aria-disabled');
  });

  it('says a platform is off in Settings, which a stored on can still leave', async () => {
    const user = userEvent.setup();
    cloud.current = {
      platforms: [
        { target: 'AWS', enabled: false },
        { target: 'GCP', enabled: false },
      ],
      readFailed: false,
    };
    const sandbox = { enabled: true, capabilities: capabilitiesOf(false, { aws: false, gcp: true }) };
    const view = render(<SandboxPopover {...props} sandbox={sandbox} />);
    await user.click(trigger());
    expect(row(await cloudSwitch('AWS'))).toHaveTextContent(/^AWSOff in Settings › Sandbox$/);
    expect(await cloudSwitch('AWS')).toHaveAttribute('aria-disabled', 'true');
    await user.click(await cloudSwitch('Google Cloud'));
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith({ capabilities: { gcp: false } });

    // Another window turns it on, with the popup still open.
    cloud.current = { platforms: [{ target: 'AWS', enabled: true }], readFailed: false };
    view.rerender(<SandboxPopover {...props} sandbox={sandbox} />);
    expect(await cloudSwitch('AWS')).not.toHaveAttribute('aria-disabled');
  });

  // A reconnect blanks the switches: a stale one would offer a platform turned off.
  it.each([
    ['loading', false, 'Checking Settings › Sandbox…'],
    ['unreadable', true, "Couldn't load whether Settings › Sandbox allows it."],
  ])('offers no platform on while the switches are %s, and says so', async (_, readFailed, line) => {
    const user = userEvent.setup();
    cloud.current = { platforms: undefined, readFailed };
    const sandbox = { enabled: true, capabilities: capabilitiesOf(false, { aws: false, gcp: true }) };
    render(<SandboxPopover {...props} sandbox={sandbox} />);
    await user.click(trigger());
    expect(await cloudSwitch('AWS')).toHaveAttribute('aria-disabled', 'true');
    expect(row(await cloudSwitch('AWS'))).toHaveTextContent(`AWS${line}`);
    expect(row(await cloudSwitch('Google Cloud'))).toHaveTextContent(`Google Cloud${line}`);
  });

  // The window never scrolls, so a popup taller than it would put rows out of reach.
  it('scrolls its rows within the window', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={IN} />);
    await user.click(trigger());
    const rows = row(await chatSwitch()).parentElement!;
    expect(rows).toHaveClass('min-h-0', 'overflow-y-auto');
    expect(rows.parentElement).toHaveClass('max-h-(--available-height)');
  });

  it('holds a platform while locked', async () => {
    const user = userEvent.setup();
    const sandbox = { enabled: true, capabilities: capabilitiesOf(false, { aws: true }) };
    render(<SandboxPopover {...props} sandbox={sandbox} locked />);
    await user.click(trigger());
    expect(await cloudSwitch('AWS')).toHaveAttribute('aria-disabled', 'true');
  });

  describe('for a running task', () => {
    it('names the run, says once what a change reaches, and draws a chip', async () => {
      const user = userEvent.setup();
      render(
        <SandboxPopover
          {...props}
          sandbox={{ enabled: true, capabilities: capabilitiesOf(false, { aws: true }) }}
          scope={runScope('its turn')}
        />,
      );
      expect(trigger().querySelector('.lucide-chevron-down')).not.toBeNull();
      await user.click(trigger());
      expect(await screen.findByRole('switch', { name: 'Run its turn in the sandbox' })).toBeInTheDocument();
      expect(screen.getByRole('switch', { name: "Give its turn's commands full network access" })).toBeInTheDocument();
      expect(screen.getByRole('switch', { name: /^Let its turn's commands use / })).toBeInTheDocument();
      expect(
        screen.getByText('Commands can reach only your cluster and the cloud platforms you allow.'),
      ).toBeInTheDocument();
      expect(screen.getByText(/^Sandboxed commands can use .+ as you\.$/)).toBeInTheDocument();
      expect(
        screen.getByText(
          "Applies to its turn's next actions, and to the commands and agents it starts after. Commands already running keep the sandbox they started in. The chat and its other work keep their settings.",
        ),
      ).toBeInTheDocument();
    });
  });
});
