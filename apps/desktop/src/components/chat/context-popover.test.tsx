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
import { describe, expect, it } from 'vitest';

import { ContextPopover } from './context-popover';

describe('ContextPopover', () => {
  it('opens the add-context popup', async () => {
    render(<ContextPopover />);
    await userEvent.click(screen.getByRole('button', { name: 'Add context' }));
    expect(await screen.findByText('Context sources are coming soon.')).toBeInTheDocument();
  });

  it('opens the same popup from a link reading Add', async () => {
    render(<ContextPopover trigger="link" />);
    const add = screen.getByRole('button', { name: 'Add context' });
    expect(add).toHaveTextContent('Add');
    await userEvent.click(add);
    expect(await screen.findByText('Context sources are coming soon.')).toBeInTheDocument();
  });
});
