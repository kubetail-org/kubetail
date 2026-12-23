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

import { createRoute } from '@tanstack/react-router';
import { act, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { renderWithRouter } from '@/test-utils';

// The layout route owns the `chat` param, so the real one is what the panel writes
// to; only the shell around it stands in.
vi.mock('@/routes/__root', async () => {
  const { createRootRoute, Outlet } = await import('@tanstack/react-router');
  return { Route: createRootRoute({ component: () => <Outlet /> }) };
});
vi.mock('@/layouts/app-layout', async () => {
  const { Outlet } = await import('@tanstack/react-router');
  return { AppLayout: () => <Outlet /> };
});
vi.mock('@/components/shell/onboarding', () => ({
  OnboardingGate: ({ children }: { children: React.ReactNode }) => children,
}));

// The panes and the strip have suites of their own; here they report what they were handed.
const { paneProps, tabsState, activeCluster } = vi.hoisted(() => ({
  paneProps: { current: null as Record<string, unknown> | null },
  tabsState: { active: undefined as string | undefined, markDeleted: vi.fn(), newChat: vi.fn() },
  activeCluster: { current: undefined } as { current: unknown },
}));
vi.mock('@/components/chat/chat-pane', () => ({
  ChatPane: (props: Record<string, unknown>) => {
    paneProps.current = props;
    return <div data-testid="pane" />;
  },
  NewChatPane: (props: Record<string, unknown>) => {
    paneProps.current = props;
    const { empty } = props;
    return <div data-testid="pane">{empty as React.ReactNode}</div>;
  },
}));
vi.mock('./chat-tabs', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./chat-tabs')>()),
  ChatTabs: () => <div data-testid="chat-tabs" />,
}));
vi.mock('@/lib/dashboard-chat-tabs', () => ({ useDashboardChatTabs: () => tabsState }));
vi.mock('@/lib/active-cluster', () => ({ useActiveCluster: () => ({ cluster: activeCluster.current }) }));
// The providers of what a new chat starts with subscribe; each has a suite of its own.
vi.mock('@/lib/models', () => ({
  ModelsProvider: ({ children }: { children: React.ReactNode }) => children,
}));
vi.mock('@/lib/permission-settings', () => ({
  PermissionModesProvider: ({ children }: { children: React.ReactNode }) => children,
}));
vi.mock('@/lib/sandbox-defaults', () => ({
  SandboxDefaultsProvider: ({ children }: { children: React.ReactNode }) => children,
}));

const { Route: rootRoute } = (await import('@/routes/__root')) as unknown as {
  Route: import('@tanstack/react-router').AnyRoute;
};
const { Route: appRoute } = await import('@/routes/_app');
const { DashboardChat } = await import('./dashboard-chat');
const { PANEL_ID, SELECTED_TAB_ID } = await import('./chat-tabs');

function render(path = '/dashboard') {
  const dashboard = createRoute({
    getParentRoute: () => appRoute,
    path: '/dashboard',
    component: () => <DashboardChat />,
  });
  return renderWithRouter(rootRoute.addChildren([appRoute.addChildren([dashboard])]), path);
}

const search = (router: { state: { location: { search: Record<string, unknown> } } }) => router.state.location.search;

const cluster = (name: string) => ({ id: 'cl1', spec: { name, source: { kubeconfig: null } } });

beforeEach(() => {
  paneProps.current = null;
  tabsState.active = undefined;
  activeCluster.current = cluster('kind-kubetail');
  vi.clearAllMocks();
});

describe('DashboardChat', () => {
  it('draws the tab strip over the pane', async () => {
    await render();
    expect(screen.getByTestId('chat-tabs')).toBeInTheDocument();
    expect(screen.getByTestId('pane')).toBeInTheDocument();
  });

  it('draws the pane as the selected tab’s panel', async () => {
    await render();
    const panel = screen.getByRole('tabpanel');
    expect(panel).toHaveAttribute('id', PANEL_ID);
    expect(panel).toHaveAttribute('aria-labelledby', SELECTED_TAB_ID);
    expect(panel).toContainElement(screen.getByTestId('pane'));
  });

  it('starts a chat in a one-line box with its own prompt while no tab is active', async () => {
    await render();

    expect(paneProps.current).toMatchObject({ mode: 'dashboard', oneLine: true });
    expect(paneProps.current).not.toHaveProperty('chatID');
    expect(screen.getByRole('heading')).toHaveTextContent('Ask about kind-kubetail');
    expect(screen.getByText('To ask about a pod, node or event, pick Ask about in its menu.')).toBeInTheDocument();
  });

  it('asks about your cluster while the window has none', async () => {
    activeCluster.current = undefined;
    await render();
    expect(screen.getByRole('heading')).toHaveTextContent('Ask about your cluster');
  });

  // The cluster's name is the cluster's text: an invisible character in it is spelled.
  it('draws the cluster’s name through VisibleText, truncated on its line', async () => {
    activeCluster.current = cluster('prod\u200b');
    await render();
    const name = screen.getByTitle('An invisible character').parentElement!;
    expect(name).toHaveClass('truncate');
    expect(screen.getByText('Ask about')).toHaveClass('shrink-0');
  });

  it('opens the active tab’s chat, whose composer says Reply', async () => {
    tabsState.active = 'c1';
    await render('/dashboard?chat=c1');

    expect(paneProps.current).toMatchObject({ chatID: 'c1', mode: 'dashboard' });
    expect(screen.queryByRole('heading')).not.toBeInTheDocument();
  });

  it('starts a new chat when the open chat turns out to be gone', async () => {
    tabsState.active = 'c1';
    await render('/dashboard?chat=c1');
    (paneProps.current!.onGone as () => void)();
    expect(tabsState.newChat).toHaveBeenCalled();
  });

  it('selects the chat the first send created, keeping the window’s scope and leaving Back where it was', async () => {
    const { router } = await render('/dashboard?resource=pods');
    await act(async () => {
      (paneProps.current!.onCreated as (id: string) => void)('c9');
    });

    expect(search(router)).toMatchObject({ chat: 'c9', resource: 'pods' });
    expect(router.history.length).toBe(1);
  });

  it('tells the tabs when the open chat turns out to be deleted', async () => {
    tabsState.active = 'c1';
    await render('/dashboard?chat=c1');
    (paneProps.current!.onDeleted as () => void)();
    expect(tabsState.markDeleted).toHaveBeenCalledWith('c1');
  });
});
