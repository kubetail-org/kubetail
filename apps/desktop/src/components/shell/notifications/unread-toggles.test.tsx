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
import { describe, expect, it, vi } from 'vitest';

import { UnreadToggles } from './unread-toggles';

const toggle = (name: string) => screen.getByRole('button', { name });

describe('UnreadToggles', () => {
  it('presses All or Unread as told, and reports a press on either', async () => {
    const onChange = vi.fn();
    const { rerender } = render(<UnreadToggles unreadOnly={false} onChange={onChange} />);
    expect(toggle('All')).toHaveAttribute('aria-pressed', 'true');
    expect(toggle('Unread')).toHaveAttribute('aria-pressed', 'false');
    await userEvent.click(toggle('Unread'));
    expect(onChange).toHaveBeenLastCalledWith(true);

    rerender(<UnreadToggles unreadOnly onChange={onChange} />);
    expect(toggle('Unread')).toHaveAttribute('aria-pressed', 'true');
    await userEvent.click(toggle('All'));
    expect(onChange).toHaveBeenLastCalledWith(false);
  });

  it('says the Unread label it is given', () => {
    render(<UnreadToggles unreadOnly={false} onChange={vi.fn()} unreadLabel="Unread · 2" className="px-3" />);
    expect(toggle('Unread · 2')).toBeInTheDocument();
    expect(screen.getByRole('group', { name: 'Show' })).toHaveClass('px-3');
  });
});
