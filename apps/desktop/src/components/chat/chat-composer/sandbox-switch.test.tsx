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

import { SandboxSwitch } from './sandbox-switch';

const sandboxSwitch = () => screen.getByRole('switch', { name: 'Run this chat in the sandbox' });
const onSwitch = vi.fn();

beforeEach(() => {
  vi.clearAllMocks();
});

describe('SandboxSwitch', () => {
  it("draws the chat's switch", () => {
    const view = render(<SandboxSwitch enabled disabled={false} onSwitch={onSwitch} />);
    expect(sandboxSwitch()).toBeChecked();
    expect(sandboxSwitch()).not.toHaveAttribute('aria-disabled');
    view.rerender(<SandboxSwitch enabled={false} disabled={false} onSwitch={onSwitch} />);
    expect(sandboxSwitch()).not.toBeChecked();
  });

  // Before the list watch delivers the chat, it reads as a chat starts: sandboxed.
  it('is drawn disabled and on before the chat arrives', () => {
    render(<SandboxSwitch enabled={undefined} disabled={false} onSwitch={onSwitch} />);
    expect(sandboxSwitch()).toBeChecked();
    expect(sandboxSwitch()).toHaveAttribute('aria-disabled', 'true');
  });

  // Widening what a command can reach is said before it is done.
  it('switches outside only once the dialog is confirmed', async () => {
    const user = userEvent.setup();
    render(<SandboxSwitch enabled disabled={false} onSwitch={onSwitch} />);

    await user.click(sandboxSwitch());
    expect(screen.getByText("Run this chat's commands outside the sandbox?")).toBeInTheDocument();
    expect(
      screen.getByText(
        'Every command will run as you, with your files, your credentials and the network, after you approve it. ' +
          "Kubetail's sandbox will not confine it. This applies from your next message, or sooner if background work finishes and the agent replies. " +
          'Work already running keeps the settings it started with.',
      ),
    ).toBeInTheDocument();
    expect(onSwitch).not.toHaveBeenCalled();

    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(onSwitch).not.toHaveBeenCalled();

    await user.click(sandboxSwitch());
    await user.click(screen.getByRole('button', { name: 'Run outside the sandbox' }));
    expect(onSwitch).toHaveBeenCalledWith(false);
  });

  it('stays sandboxed when the dialog is dismissed', async () => {
    const user = userEvent.setup();
    render(<SandboxSwitch enabled disabled={false} onSwitch={onSwitch} />);

    await user.click(sandboxSwitch());
    await user.keyboard('{Escape}');
    expect(screen.queryByText("Run this chat's commands outside the sandbox?")).not.toBeInTheDocument();
    expect(onSwitch).not.toHaveBeenCalled();
  });

  // Narrowing needs no warning.
  it('switches back at once', async () => {
    const user = userEvent.setup();
    render(<SandboxSwitch enabled={false} disabled={false} onSwitch={onSwitch} />);

    await user.click(sandboxSwitch());
    expect(onSwitch).toHaveBeenCalledWith(true);
    expect(screen.queryByText("Run this chat's commands outside the sandbox?")).toBeNull();
  });

  it('is held where its caller holds it', () => {
    render(<SandboxSwitch enabled={false} disabled onSwitch={onSwitch} />);
    expect(sandboxSwitch()).toHaveAttribute('aria-disabled', 'true');
  });
});
