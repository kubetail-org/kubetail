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
};

const skip = () => screen.getByRole('button', { name: 'Skip for now' });
const getStarted = () => screen.getByRole('button', { name: 'Get started' });

beforeEach(() => {
  catalog.current = { models: [], snapshotComplete: true, live: true };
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
    expect(within(providers).getByText('Dashboard works without AI')).toBeInTheDocument();
    expect(within(providers).getByTestId('provider-tiles')).toBeInTheDocument();
    expect(screen.getByText('Change in Settings later')).toBeInTheDocument();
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
    expect(band).not.toContainElement(skip());
  });

  it('holds both finish buttons and says why while a finish waits', () => {
    render(<OnboardingScreen onFinish={vi.fn()} finishing />);
    expect(skip()).toBeDisabled();
    expect(getStarted()).toBeDisabled();
    expect(screen.getByText('Saving your clusters…')).toBeInTheDocument();
    expect(screen.queryByText('Change in Settings later')).not.toBeInTheDocument();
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

  it('finishes from Skip for now, just before Get started, while nothing is connected', () => {
    const onFinish = vi.fn();
    render(<OnboardingScreen onFinish={onFinish} />);
    expect(getStarted()).toBeDisabled();
    expect(skip().nextElementSibling).toBe(getStarted());
    fireEvent.click(skip());
    expect(onFinish).toHaveBeenCalledOnce();
  });

  it('enables Get started once the catalog serves a provider', () => {
    const onFinish = vi.fn();
    const { rerender } = render(<OnboardingScreen onFinish={onFinish} />);
    expect(getStarted()).toBeDisabled();

    catalog.current = { models: [ANTHROPIC], snapshotComplete: true, live: true };
    rerender(<OnboardingScreen onFinish={onFinish} />);
    expect(getStarted()).toBeEnabled();
    fireEvent.click(getStarted());
    expect(onFinish).toHaveBeenCalledOnce();
  });

  it('holds Get started while the catalog is held through a reconnect', () => {
    catalog.current = { models: [ANTHROPIC], snapshotComplete: true, live: false };
    const { rerender } = render(<OnboardingScreen onFinish={vi.fn()} />);
    expect(getStarted()).toBeDisabled();

    catalog.current = { models: [ANTHROPIC], snapshotComplete: true, live: true };
    rerender(<OnboardingScreen onFinish={vi.fn()} />);
    expect(getStarted()).toBeEnabled();
  });
});
