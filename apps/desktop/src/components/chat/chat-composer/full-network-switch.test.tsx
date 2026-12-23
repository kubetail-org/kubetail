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

import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { FullNetworkSwitch } from './full-network-switch';

const networkSwitch = () => screen.getByRole('switch', { name: "Give this chat's commands full network access" });
const DIALOG = "Give this chat's commands full network access?";
const onSwitch = vi.fn();
const props = { available: true, disabled: false, onSwitch };

beforeEach(() => {
  vi.clearAllMocks();
});

describe('FullNetworkSwitch', () => {
  it("draws the chat's network, off until the chat is known", () => {
    const view = render(<FullNetworkSwitch fullNetwork {...props} />);
    expect(networkSwitch()).toBeChecked();
    view.rerender(<FullNetworkSwitch fullNetwork={false} {...props} />);
    expect(networkSwitch()).not.toBeChecked();
    expect(networkSwitch()).not.toHaveAttribute('aria-disabled');
    view.rerender(<FullNetworkSwitch fullNetwork={undefined} {...props} />);
    expect(networkSwitch()).not.toBeChecked();
    expect(networkSwitch()).toHaveAttribute('aria-disabled', 'true');
  });

  // Widening what a command can reach is said before it is done.
  it('turns network on only once the dialog is confirmed, which says how far it reaches', async () => {
    const user = userEvent.setup();
    render(<FullNetworkSwitch fullNetwork={false} {...props} />);

    await user.click(networkSwitch());
    expect(screen.getByText(DIALOG)).toBeInTheDocument();
    expect(
      screen.getByText(
        'Commands in this chat can reach any server on the internet or your local network, but not services on this computer. They can send a server what they read: ' +
          'cluster data, your workspace and any folder you have granted. ' +
          'They still hold no credential and cannot read your other private files. ' +
          'This chat remembers this setting. If you turn the sandbox off and on again, full network access comes back on by itself. ' +
          'This applies from your next message, or sooner if background work finishes and the agent replies. ' +
          'Work already running keeps the settings it started with.',
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(onSwitch).not.toHaveBeenCalled();

    await user.click(networkSwitch());
    await user.click(screen.getByRole('button', { name: 'Turn on full network access' }));
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith(true);
  });

  it('leaves network off when the dialog is dismissed', async () => {
    const user = userEvent.setup();
    render(<FullNetworkSwitch fullNetwork={false} {...props} />);

    await user.click(networkSwitch());
    await user.keyboard('{Escape}');
    expect(screen.queryByText(DIALOG)).not.toBeInTheDocument();
    expect(onSwitch).not.toHaveBeenCalled();
  });

  // Narrowing needs no warning.
  it('turns network off at once', async () => {
    const user = userEvent.setup();
    render(<FullNetworkSwitch fullNetwork {...props} />);

    await user.click(networkSwitch());
    expect(onSwitch).toHaveBeenCalledExactlyOnceWith(false);
    expect(screen.queryByText(DIALOG)).toBeNull();
  });

  it('is held where its caller holds it, with its value', () => {
    render(<FullNetworkSwitch fullNetwork {...props} disabled />);
    expect(networkSwitch()).toBeChecked();
    expect(networkSwitch()).toHaveAttribute('aria-disabled', 'true');
  });

  // A switch left on can still be turned off.
  it.each([false, undefined])('cannot be turned on where network available is %s', (available) => {
    const view = render(<FullNetworkSwitch fullNetwork={false} {...props} available={available} />);
    expect(networkSwitch()).toHaveAttribute('aria-disabled', 'true');
    view.rerender(<FullNetworkSwitch fullNetwork {...props} available={available} />);
    expect(networkSwitch()).not.toHaveAttribute('aria-disabled');
  });
});
