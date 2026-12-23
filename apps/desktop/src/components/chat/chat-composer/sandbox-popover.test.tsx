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

import { capabilitiesOf } from '@/test-utils';

import { SandboxPopover } from './sandbox-popover';

// The popover's trigger, the first button drawn.
const trigger = () => screen.getAllByRole('button')[0];
const chatSwitch = () => screen.findByRole('switch', { name: 'Run this chat in the sandbox' });
const networkSwitch = () => screen.findByRole('switch', { name: "Give this chat's commands the internet" });
const row = (control: HTMLElement) => control.parentElement!.parentElement!;
const onSwitch = vi.fn();
const onOpenSettings = vi.fn();
const props = { networkAvailable: true, networkReason: '', locked: false, onSwitch, onOpenSettings };

const IN = { enabled: true, capabilities: capabilitiesOf(false) };
const IN_WITH_NETWORK = { enabled: true, capabilities: capabilitiesOf(true) };
const OUTSIDE = { enabled: false, capabilities: capabilitiesOf(false) };

const NETWORK_LINE =
  'Sandboxed commands can reach the internet. Applies from your next message, or sooner if background work finishes and the agent replies.';

beforeEach(() => {
  vi.clearAllMocks();
});

describe('SandboxPopover', () => {
  it.each([
    ['in it with no network', IN, true, 'lock', 'Sandbox', 'Sandbox enabled · Network off', 'Sandbox, no network'],
    [
      'in it with network',
      IN_WITH_NETWORK,
      true,
      'globe',
      'Sandbox',
      'Sandbox enabled · Network on',
      'Sandbox, network on',
    ],
    [
      'in it with a network the machine cannot give',
      IN_WITH_NETWORK,
      false,
      'lock',
      'Sandbox',
      'Sandbox enabled · Network unavailable',
      'Sandbox, network unavailable',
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
  ] as const)('says a chat is %s', async (_, sandbox, networkAvailable, icon, label, tooltip, name) => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={sandbox} networkAvailable={networkAvailable} />);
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

  it('draws the sandbox, then its network, each under its line', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover {...props} sandbox={IN} />);
    await user.click(trigger());
    expect(row(await chatSwitch())).toHaveTextContent(/^SandboxCommands run in an isolated sandbox\.$/);
    expect(row(await networkSwitch())).toHaveTextContent(`Network${NETWORK_LINE}`);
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
    expect(row(await networkSwitch())).toHaveTextContent(/^Network$/);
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
    await user.click(screen.getByRole('button', { name: 'Turn network on' }));
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith({ capabilities: { network: true } });

    view.rerender(<SandboxPopover {...props} sandbox={IN_WITH_NETWORK} />);
    await user.click(await networkSwitch());
    expect(onSwitch).toHaveBeenLastCalledWith({ capabilities: { network: false } });
  });

  // A capability sleeps outside the sandbox: its stored value shows, and coming back in asks nothing.
  it("holds the network's stored value while the chat is outside", async () => {
    const user = userEvent.setup();
    const view = render(<SandboxPopover {...props} sandbox={{ enabled: false, capabilities: capabilitiesOf(true) }} />);
    await user.click(trigger());
    expect(row(await chatSwitch())).toHaveTextContent(/^SandboxCommands run on your machine as you\.$/);
    expect(await networkSwitch()).toBeChecked();
    expect(await networkSwitch()).toHaveAttribute('aria-disabled', 'true');
    expect(row(await networkSwitch())).toHaveTextContent(/^NetworkApplies when the sandbox is on\.$/);

    await user.click(await chatSwitch());
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith({ enabled: true });
    expect(screen.queryByRole('dialog', { name: /sandbox\?|internet\?/ })).toBeNull();
    view.rerender(<SandboxPopover {...props} sandbox={IN_WITH_NETWORK} />);
    expect(await networkSwitch()).toBeChecked();
    expect(await networkSwitch()).not.toHaveAttribute('aria-disabled');
  });

  it('says why network is unavailable, which a stored on can still leave', async () => {
    const user = userEvent.setup();
    const unavailable = { ...props, networkAvailable: false, networkReason: 'pasta not found' };
    const view = render(<SandboxPopover {...unavailable} sandbox={IN} />);
    await user.click(trigger());
    expect(await networkSwitch()).toHaveAttribute('aria-disabled', 'true');
    expect(row(await networkSwitch())).toHaveTextContent(/^NetworkNo network on this machine: pasta not found$/);

    view.rerender(<SandboxPopover {...unavailable} sandbox={IN_WITH_NETWORK} />);
    await user.click(await networkSwitch());
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith({ capabilities: { network: false } });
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
});
