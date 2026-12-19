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

import { fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type { Catalog, Model } from '@/lib/models';
import { MAC_USER_AGENT, NON_MAC_USER_AGENT, mockTauriWindow, restoreUserAgent, setUserAgent } from '@/test-utils';

const { catalog, useAppShortcuts } = vi.hoisted(() => ({
  catalog: { current: undefined as unknown as Catalog },
  useAppShortcuts: vi.fn(),
}));
vi.mock('@/lib/app-shortcuts', () => ({ useAppShortcuts }));
vi.mock('@/lib/models', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/models')>()),
  useModels: () => catalog.current,
}));
// The tiles read the credentials; their own suite covers them.
vi.mock('./provider-tiles', () => ({ ProviderTiles: () => <div data-testid="provider-tiles" /> }));
// The menu reads the theme; its own suite covers it.
vi.mock('./color-scheme-menu', () => ({ ColorSchemeMenu: () => <div data-testid="color-scheme-menu" /> }));
// The pill reads the clusters; its own suite covers it.
vi.mock('./clusters-review', () => ({ ClustersReview: () => <div data-testid="clusters-pill" /> }));
// `WindowControls` (drawn off macOS) drives the native window.
const { factory } = mockTauriWindow();
vi.mock('@tauri-apps/api/window', () => factory());

const { OnboardingScreen } = await import('./screen');

const ANTHROPIC: Model = {
  provider: { id: 'anthropic', label: 'Anthropic' },
  id: 'claude-opus-5-5',
  label: 'Claude Opus 5.5',
  efforts: [],
  defaultEffort: '',
  isDefault: false,
};

const setUpLater = () => screen.getByRole('button', { name: 'Set up later' });
const done = () => screen.getByRole('button', { name: 'Done' });

beforeEach(() => {
  catalog.current = { models: [], snapshotComplete: true, live: true, phase: 'live' };
  setUserAgent(MAC_USER_AGENT);
});

afterEach(() => {
  restoreUserAgent();
});

describe('OnboardingScreen', () => {
  it('welcomes the user over the provider tiles', () => {
    render(<OnboardingScreen onFinish={vi.fn()} />);
    expect(screen.getByRole('heading', { level: 1, name: 'Welcome to Kubetail' })).toBeInTheDocument();
    expect(screen.getByTestId('app-mark')).toHaveClass('size-13');
    const providers = screen.getByRole('region', { name: 'Configure model providers' });
    expect(within(providers).getByText('Optional for browsing the dashboard')).toBeInTheDocument();
    expect(within(providers).getByTestId('provider-tiles')).toBeInTheDocument();
  });

  it('draws the clusters pill under the provider tiles', () => {
    render(<OnboardingScreen onFinish={vi.fn()} />);
    const providers = screen.getByRole('region', { name: 'Configure model providers' });
    const pill = screen.getByTestId('clusters-pill');
    expect(providers).not.toContainElement(pill);
    expect(providers.compareDocumentPosition(pill) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('fills the window', () => {
    const { container } = render(<OnboardingScreen onFinish={vi.fn()} />);
    expect(container.firstElementChild).toHaveClass('h-(--app-min-h)');
  });

  // Centred by its own auto margins, not the scroller's `justify-center`, so a
  // column taller than a short window scrolls from its top instead of losing it.
  it('centres the column so a short window still scrolls to its top', () => {
    render(<OnboardingScreen onFinish={vi.fn()} />);
    const column = screen.getByTestId('onboarding-column');
    expect(column).toHaveClass('my-auto');
    expect(column.parentElement).toHaveClass('overflow-auto');
    expect(column.parentElement).not.toHaveClass('justify-center');
  });

  it('drags the window by its top band, with the color scheme inside it', () => {
    render(<OnboardingScreen onFinish={vi.fn()} />);
    const band = screen.getByTestId('onboarding-band');
    expect(band).toHaveAttribute('data-tauri-drag-region', 'deep');
    expect(band).toHaveClass('h-14');
    // A drag from the band closes an open list: the press is clicked through.
    const pressed = vi.fn();
    band.addEventListener('click', pressed);
    fireEvent.pointerDown(band, { button: 0 });
    expect(pressed).toHaveBeenCalledOnce();
    expect(band).toContainElement(screen.getByTestId('color-scheme-menu'));
    expect(band).not.toContainElement(setUpLater());
  });

  it('reserves the traffic lights on macOS and draws no caption buttons', () => {
    render(<OnboardingScreen onFinish={vi.fn()} />);
    expect(screen.getByTestId('traffic-light-gutter')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Close' })).not.toBeInTheDocument();
  });

  it('draws the caption buttons off macOS, after the color scheme', () => {
    setUserAgent(NON_MAC_USER_AGENT);
    render(<OnboardingScreen onFinish={vi.fn()} />);
    expect(screen.queryByTestId('traffic-light-gutter')).not.toBeInTheDocument();
    const band = screen.getByTestId('onboarding-band');
    for (const name of ['Minimize', 'Maximize', 'Close']) {
      const button = within(band).getByRole('button', { name });
      expect(
        screen.getByTestId('color-scheme-menu').compareDocumentPosition(button) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    }
  });

  it('registers the app shortcuts off macOS alone, where no native menu does', () => {
    const { unmount } = render(<OnboardingScreen onFinish={vi.fn()} />);
    expect(useAppShortcuts).toHaveBeenLastCalledWith(false);
    unmount();
    setUserAgent(NON_MAC_USER_AGENT);
    render(<OnboardingScreen onFinish={vi.fn()} />);
    expect(useAppShortcuts).toHaveBeenLastCalledWith(true);
  });

  it('finishes from Set up later, just before Done, while nothing is connected', () => {
    const onFinish = vi.fn();
    render(<OnboardingScreen onFinish={onFinish} />);
    expect(done()).toBeDisabled();
    expect(setUpLater().nextElementSibling).toBe(done());
    fireEvent.click(setUpLater());
    expect(onFinish).toHaveBeenCalledOnce();
  });

  it('enables Done once the catalog serves a provider', () => {
    const onFinish = vi.fn();
    const { rerender } = render(<OnboardingScreen onFinish={onFinish} />);
    expect(done()).toBeDisabled();

    catalog.current = { models: [ANTHROPIC], snapshotComplete: true, live: true, phase: 'live' };
    rerender(<OnboardingScreen onFinish={onFinish} />);
    expect(done()).toBeEnabled();
    fireEvent.click(done());
    expect(onFinish).toHaveBeenCalledOnce();
  });

  it('holds Done while the catalog is held through a reconnect', () => {
    catalog.current = { models: [ANTHROPIC], snapshotComplete: true, live: false, phase: 'reconnecting' };
    const { rerender } = render(<OnboardingScreen onFinish={vi.fn()} />);
    expect(done()).toBeDisabled();

    catalog.current = { models: [ANTHROPIC], snapshotComplete: true, live: true, phase: 'live' };
    rerender(<OnboardingScreen onFinish={vi.fn()} />);
    expect(done()).toBeEnabled();
  });
});
