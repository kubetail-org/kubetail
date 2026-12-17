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

import { mockTauriCore } from '@/test-utils';

const { invokeMock, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

const { ThemeProvider } = await import('@/lib/theme');
const { ColorSchemeMenu } = await import('./color-scheme-menu');

const isDark = () => document.documentElement.classList.contains('dark');
const trigger = () => screen.getByRole('button', { name: 'Color scheme' });

beforeEach(() => {
  document.documentElement.classList.remove('dark');
  invokeMock.mockReset();
  invokeMock.mockResolvedValue(undefined);
  render(
    <ThemeProvider>
      <ColorSchemeMenu />
    </ThemeProvider>,
  );
});

describe('ColorSchemeMenu', () => {
  it('offers the three schemes, System picked by default', async () => {
    const user = userEvent.setup();
    expect(trigger()).toHaveClass('text-muted-foreground');
    expect(trigger().querySelector('.lucide-monitor')).toHaveClass('size-5');
    await user.click(trigger());
    const items = await screen.findAllByRole('menuitemradio');
    expect(items.map((i) => i.textContent)).toEqual(['System', 'Light', 'Dark']);
    expect(screen.getByRole('menuitemradio', { name: 'System' })).toHaveAttribute('aria-checked', 'true');
  });

  // A modal menu covers the window with a backdrop, which would take the press of a
  // drag from the band and keep it from Tauri's drag hit test.
  it('opens with no backdrop over the window', async () => {
    const user = userEvent.setup();
    await user.click(trigger());
    await screen.findAllByRole('menuitemradio');
    expect(document.querySelector('[role="presentation"][data-base-ui-inert]')).toBeNull();
    expect(document.body).not.toHaveStyle({ overflow: 'hidden' });
  });

  it('applies and persists the scheme picked, and shows its icon', async () => {
    const user = userEvent.setup();
    await user.click(trigger());
    await user.click(await screen.findByRole('menuitemradio', { name: 'Dark' }));
    expect(isDark()).toBe(true);
    expect(trigger().querySelector('.lucide-moon')).not.toBeNull();
    await waitFor(() =>
      expect(invokeMock).toHaveBeenCalledWith('update_desktop_settings', { patch: { colorSchemePreference: 'dark' } }),
    );
  });
});
