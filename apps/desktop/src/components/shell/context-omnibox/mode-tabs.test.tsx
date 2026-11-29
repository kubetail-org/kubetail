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

import { createRootRoute, createRoute, Outlet } from '@tanstack/react-router';
import { act, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { renderWithRouter } from '@/test-utils';

import { ModeTabs } from './mode-tabs';

// A minimal tree: the tabs plus two destination pages, so navigation can be
// observed by which page renders.
function buildTree() {
  const root = createRootRoute({
    component: () => (
      <>
        <ModeTabs />
        <Outlet />
      </>
    ),
  });
  const chat = createRoute({
    getParentRoute: () => root,
    path: '/chat',
    component: () => <div>chat-page</div>,
  });
  const dashboard = createRoute({
    getParentRoute: () => root,
    path: '/dashboard',
    component: () => <div>dashboard-page</div>,
  });
  return root.addChildren([chat, dashboard]);
}

describe('ModeTabs', () => {
  it('links to the chat and dashboard routes', async () => {
    await renderWithRouter(buildTree(), '/chat');
    expect(screen.getByRole('link', { name: 'Chat' })).toHaveAttribute('href', '/chat');
    expect(screen.getByRole('link', { name: 'Dashboard' })).toHaveAttribute('href', '/dashboard');
  });

  it('draws each mode as its icon alone, named by its label', async () => {
    await renderWithRouter(buildTree(), '/chat');
    ['Chat', 'Dashboard'].forEach((name) => {
      const link = screen.getByRole('link', { name });
      expect(link).toHaveAttribute('aria-label', name);
      expect(link.textContent).toBe('');
      expect(link.querySelector('svg')).toHaveAttribute('aria-hidden', 'true');
      expect(link).toHaveClass('size-7', 'rounded-full');
      expect(link).not.toHaveClass('flex-1');
    });
  });

  it('widens the active tab into a pill and fades the inactive one', async () => {
    await renderWithRouter(buildTree(), '/chat');
    const chat = screen.getByRole('link', { name: 'Chat' });
    const dashboard = screen.getByRole('link', { name: 'Dashboard' });
    expect(chat).toHaveAttribute('data-status', 'active');
    expect(dashboard).not.toHaveAttribute('data-status', 'active');
    [chat, dashboard].forEach((link) => {
      expect(link).toHaveClass('data-[status=active]:w-10', 'text-foreground/50');
    });
    // Flush: the track sets no gap between them.
    expect(screen.getByRole('navigation', { name: 'View' }).className).not.toMatch(/\bgap-/);
  });

  it('sits in a nav named for the view', async () => {
    await renderWithRouter(buildTree(), '/chat');
    const nav = screen.getByRole('navigation', { name: 'View' });
    expect(nav.contains(screen.getByRole('link', { name: 'Chat' }))).toBe(true);
    expect(nav.contains(screen.getByRole('link', { name: 'Dashboard' }))).toBe(true);
  });

  it('is a 32px muted track', async () => {
    await renderWithRouter(buildTree(), '/chat');
    expect(screen.getByRole('navigation', { name: 'View' })).toHaveClass('h-8', 'rounded-full', 'bg-muted', 'p-0.5');
  });

  it('names a mode in a tooltip on hover', async () => {
    await renderWithRouter(buildTree(), '/chat');
    await userEvent.hover(screen.getByRole('link', { name: 'Dashboard' }));
    await waitFor(() => expect(document.querySelector('[data-slot=tooltip-content]')).toHaveTextContent('Dashboard'));
  });

  it('marks only the current route active, white on the track', async () => {
    await renderWithRouter(buildTree(), '/chat');
    expect(screen.getByRole('link', { name: 'Chat' })).toHaveAttribute('aria-current', 'page');
    expect(screen.getByRole('link', { name: 'Chat' })).toHaveAttribute('data-status', 'active');
    expect(screen.getByRole('link', { name: 'Chat' })).toHaveClass(
      'data-[status=active]:bg-app-bar-tab-active',
      'data-[status=active]:text-foreground',
      'data-[status=active]:shadow-pill',
    );
    expect(screen.getByRole('link', { name: 'Dashboard' })).not.toHaveAttribute('data-status', 'active');
    expect(screen.getByRole('link', { name: 'Dashboard' })).not.toHaveAttribute('aria-current');
  });

  it('navigates to the dashboard when its link is clicked', async () => {
    await renderWithRouter(buildTree(), '/chat');
    expect(screen.getByText('chat-page')).toBeInTheDocument();

    act(() => {
      screen.getByRole('link', { name: 'Dashboard' }).click();
    });

    await waitFor(() => expect(screen.getByText('dashboard-page')).toBeInTheDocument());
    expect(screen.getByRole('link', { name: 'Dashboard' })).toHaveAttribute('aria-current', 'page');
    expect(screen.getByRole('link', { name: 'Chat' })).not.toHaveAttribute('aria-current');
  });
});
