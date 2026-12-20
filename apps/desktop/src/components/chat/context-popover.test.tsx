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

import { ContextPopover } from './context-popover';

describe('ContextPopover', () => {
  it('opens the add-context popup from a link reading Add', async () => {
    render(<ContextPopover />);
    const add = screen.getByRole('button', { name: 'Add context' });
    expect(add).toHaveTextContent('Add');
    await userEvent.click(add);
    expect(await screen.findByText(/Attach files and folders with the plus button/)).toBeInTheDocument();
  });

  // Windows has no picker to point to.
  it('points to no plus button on Windows', async () => {
    vi.spyOn(window.navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (Windows NT 10.0)');
    render(<ContextPopover />);
    await userEvent.click(screen.getByRole('button', { name: 'Add context' }));
    expect(await screen.findByText('Context sources are coming soon.')).toBeInTheDocument();
    vi.restoreAllMocks();
  });
});
