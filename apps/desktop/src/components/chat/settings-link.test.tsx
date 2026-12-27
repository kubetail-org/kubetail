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

import { SettingsLink } from './settings-link';

describe('SettingsLink', () => {
  it('names its pane and hands a press to its caller', async () => {
    const onClick = vi.fn();
    render(<SettingsLink pane="Sandbox" onClick={onClick} />);
    await userEvent.setup().click(screen.getByRole('button', { name: 'Open Settings › Sandbox' }));
    expect(onClick).toHaveBeenCalledOnce();
  });
});
