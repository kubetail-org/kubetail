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

import { SandboxPopover } from './sandbox-popover';

// The popover's trigger, the first button drawn.
const trigger = () => screen.getAllByRole('button')[0];
const chatSwitch = () => screen.findByRole('switch', { name: 'Run this chat in the sandbox' });
const onSwitch = vi.fn();
const onOpenSettings = vi.fn();
const props = { switching: false, onSwitch, onOpenSettings };

beforeEach(() => {
  vi.clearAllMocks();
});

describe('SandboxPopover', () => {
  it('names where the chat runs', () => {
    const view = render(<SandboxPopover sandboxDisabled={false} {...props} />);
    expect(trigger()).toHaveTextContent('Sandbox');
    expect(trigger()).toBeEnabled();
    view.rerender(<SandboxPopover sandboxDisabled {...props} />);
    expect(trigger()).toHaveTextContent('Sandbox disabled');
  });

  // The narrow settings row shows the icon alone, so the label must still name the button.
  it('keeps its label as its name where the row hides it', () => {
    render(<SandboxPopover sandboxDisabled={false} {...props} />);
    expect(screen.getByText('Sandbox')).toHaveClass('@max-[15rem]/settings:sr-only');
    expect(trigger()).toHaveAccessibleName('Sandbox');
  });

  it('draws a sealed container inside the sandbox and a warning outside', () => {
    const container = () => trigger().querySelector('.lucide-container');
    const check = () => trigger().querySelector('.lucide-badge-check');
    const warning = () => trigger().querySelector('.lucide-triangle-alert');
    const view = render(<SandboxPopover sandboxDisabled={false} {...props} />);
    expect(container()).not.toBeNull();
    expect(check()).toHaveClass('fill-success');
    expect(warning()).toBeNull();
    view.rerender(<SandboxPopover sandboxDisabled {...props} />);
    expect(container()).toBeNull();
    expect(check()).toBeNull();
    expect(warning()).toHaveClass('text-warning');
  });

  it('is disabled, and unbadged, until the value it names is known', () => {
    render(<SandboxPopover sandboxDisabled={undefined} {...props} />);
    expect(trigger()).toBeDisabled();
    expect(trigger().querySelector('.lucide-badge-check')).toBeNull();
    expect(trigger().querySelector('.lucide-triangle-alert')).toBeNull();
  });

  it('heads the popup with its switch and says what the sandbox is', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover sandboxDisabled={false} {...props} />);

    await user.click(trigger());
    const header = (await chatSwitch()).parentElement!;
    expect(header).toHaveTextContent(/^Sandbox$/);
    expect(header.nextElementSibling).toHaveTextContent(/^Commands run in an isolated sandbox\.$/);
  });

  // A replay can clear a new chat's default under an open popup: unknown is neither.
  it('says nothing of where commands run while the switch is unknown', async () => {
    const user = userEvent.setup();
    const view = render(<SandboxPopover sandboxDisabled={false} {...props} />);
    await user.click(trigger());
    await chatSwitch();
    view.rerender(<SandboxPopover sandboxDisabled={undefined} {...props} />);
    expect(screen.queryByText(/^Commands run/)).not.toBeInTheDocument();
  });

  it('says commands run as the user outside the sandbox', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover sandboxDisabled {...props} />);
    await user.click(trigger());
    const header = (await chatSwitch()).parentElement!;
    expect(header.nextElementSibling).toHaveTextContent(/^Commands run on your machine as you\.$/);
  });

  // Leaving the sandbox goes through the switch's dialog, which the popup must not take down.
  it("switches the chat outside only through the switch's dialog", async () => {
    const user = userEvent.setup();
    render(<SandboxPopover sandboxDisabled={false} {...props} />);

    await user.click(trigger());
    await user.click(await chatSwitch());
    expect(onSwitch).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Run outside the sandbox' }));
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith(true);
  });

  // The chat's switch is the only one: there is no toggle for one message.
  it('draws one switch, whether or not the chat runs in the sandbox', async () => {
    const user = userEvent.setup();
    const view = render(<SandboxPopover sandboxDisabled={false} {...props} />);
    await user.click(trigger());
    expect(await chatSwitch()).toBeChecked();
    expect(screen.getAllByRole('switch')).toHaveLength(1);

    view.rerender(<SandboxPopover sandboxDisabled {...props} />);
    expect(await chatSwitch()).not.toBeChecked();
    expect(screen.getAllByRole('switch')).toHaveLength(1);
  });

  it('holds the switch while a change is in flight', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover sandboxDisabled={false} {...props} switching />);
    await user.click(trigger());
    expect(await chatSwitch()).toHaveAttribute('aria-disabled', 'true');
  });

  // Retry resends a held send as it left, so nothing here changes it.
  it('fixes the switch under a held send', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover sandboxDisabled {...props} held />);
    await user.click(trigger());
    expect(await chatSwitch()).toHaveAttribute('aria-disabled', 'true');
    expect(await chatSwitch()).not.toBeChecked();
  });

  it('opens Settings › Sandbox, closing itself', async () => {
    const user = userEvent.setup();
    render(<SandboxPopover sandboxDisabled={false} {...props} />);
    await user.click(trigger());
    await user.click(await screen.findByRole('button', { name: 'Open Settings › Sandbox' }));
    expect(onOpenSettings).toHaveBeenCalledOnce();
    await waitFor(() => expect(screen.queryByRole('switch')).toBeNull());
  });
});
