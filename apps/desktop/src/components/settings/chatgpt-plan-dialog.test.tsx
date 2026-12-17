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
import { describe, expect, it, vi } from 'vitest';

const { ChatGPTPlanDialog } = await import('./chatgpt-plan-dialog');

const dialog = () => screen.queryByRole('dialog', { name: "You're using your ChatGPT plan" });

describe('ChatGPTPlanDialog', () => {
  it('says requests use the plan, and is dismissed by Got it', async () => {
    const onDismiss = vi.fn();
    render(<ChatGPTPlanDialog open onDismiss={onDismiss} />);

    expect(await screen.findByRole('dialog', { name: "You're using your ChatGPT plan" })).toHaveTextContent(
      'Requests Kubetail sends on ChatGPT models use your plan.',
    );
    await userEvent.setup().click(screen.getByRole('button', { name: 'Got it' }));
    expect(onDismiss).toHaveBeenCalledOnce();
  });

  it('is dismissed by Escape as by Got it', async () => {
    const onDismiss = vi.fn();
    render(<ChatGPTPlanDialog open onDismiss={onDismiss} />);
    await screen.findByRole('dialog');

    await userEvent.setup().keyboard('{Escape}');
    expect(onDismiss).toHaveBeenCalledOnce();
  });

  it('draws nothing while closed', async () => {
    render(<ChatGPTPlanDialog open={false} onDismiss={vi.fn()} />);
    await waitFor(() => expect(dialog()).toBeNull());
  });
});
