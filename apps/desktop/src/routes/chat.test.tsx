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

import { act, render as draw, fireEvent, screen } from '@testing-library/react';
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { storageKey } from '@/lib/storage-key';
import { renderWithRouter } from '@/test-utils';

// Stands in for the layout route, so the chat route mounts without the provider
// stack `__root` builds.
// Its outbox is the real one, with a box standing in for the new chat's composer.
vi.mock('@/routes/_app', async () => {
  const { createRootRoute, createRoute, Outlet } = await import('@tanstack/react-router');
  const { NotFound } = await import('@/routes/__root');
  const { ChatOutboxProvider, useChatOutbox } = await import('@/lib/chat-outbox');
  const { RightSidebarProvider } = await import('@/lib/right-sidebar');
  // The draft of the new chat on the window's cluster, `c1`. Send starts a send that
  // stays in flight: the mutation never answers.
  function NewChatBox() {
    const { draft, setDraft, focusRequested, pick, submit } = useChatOutbox('chat', null, 'c1', {
      model: { providerID: 'p', id: 'm' },
      effort: 'medium',
    });
    return (
      <>
        <textarea
          aria-label="New chat draft"
          data-focus-requested={focusRequested}
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
        />
        <button type="button" onClick={() => void submit(pick)}>
          Send
        </button>
      </>
    );
  }
  const testRoot = createRootRoute({ notFoundComponent: NotFound });
  return {
    testRoot,
    Route: createRoute({
      getParentRoute: () => testRoot,
      id: 'app',
      component: () => (
        <RightSidebarProvider mode="chat">
          <ChatOutboxProvider>
            <NewChatBox />
            <Outlet />
          </ChatOutboxProvider>
        </RightSidebarProvider>
      ),
    }),
  };
});
vi.mock('urql', async (importOriginal) => ({
  ...(await importOriginal<typeof import('urql')>()),
  useMutation: () => [{}, () => new Promise(() => {})],
}));

const { activeCluster } = vi.hoisted(() => ({
  activeCluster: { clusterID: undefined as string | undefined, ready: true },
}));
vi.mock('@/lib/active-cluster', () => ({ useActiveCluster: () => activeCluster }));

// The pane has its own suite; here it only has to say what it was given.
const { paneProps } = vi.hoisted(() => ({ paneProps: { current: null as Record<string, unknown> | null } }));
vi.mock('@/components/chat/chat-pane', () => ({
  NewChatPane: (props: Record<string, unknown>) => {
    paneProps.current = props;
    return <div data-testid="pane" />;
  },
}));

// The glance has its own suite too; here it only has to hand over its question.
const { glance } = vi.hoisted(() => ({
  glance: { onAsk: null as ((draft: string) => void) | null, canAsk: null as boolean | null },
}));
vi.mock('@/components/dashboard/overview', () => ({
  OverviewGlance: ({ onAsk, canAsk }: { onAsk: (draft: string) => void; canAsk: boolean }) => {
    glance.onAsk = onAsk;
    glance.canAsk = canAsk;
    return <div data-testid="glance" />;
  },
}));

const { testRoot, Route: appRoute } = (await import('@/routes/_app')) as unknown as {
  testRoot: import('@tanstack/react-router').AnyRoute;
  Route: import('@tanstack/react-router').AnyRoute;
};
const { Route: chatRoute } = await import('./chat');

const render = () => renderWithRouter(testRoot.addChildren([appRoute.addChildren([chatRoute])]), '/chat');

beforeEach(() => {
  paneProps.current = null;
  glance.onAsk = null;
  glance.canAsk = null;
  activeCluster.clusterID = 'c1';
  activeCluster.ready = true;
  localStorage.clear();
});

const SIDEBAR_OPEN = storageKey('right-sidebar-open:chat');

describe('chat route', () => {
  it('opens a chat that has not started, so a stray visit writes nothing', async () => {
    await render();
    expect(screen.getByTestId('pane')).toBeInTheDocument();
    expect(paneProps.current).toMatchObject({ mode: 'chat' });
  });

  it('stacks the headline, the composer and the glance', async () => {
    await render();
    expect(paneProps.current).toMatchObject({ stacked: true });
    draw(paneProps.current!.empty as ReactNode);
    expect(screen.getByRole('heading', { name: 'Ask your cluster anything.' })).toBeInTheDocument();
  });

  it('joins the glance’s question onto the typed draft of the window’s cluster and asks for its box, sending nothing', async () => {
    await render();
    const box = screen.getByRole('textbox', { name: 'New chat draft' });
    fireEvent.change(box, { target: { value: 'Typed first' } });
    draw(paneProps.current!.below as ReactNode);

    act(() => glance.onAsk!('Why is pod web-1 in shop CrashLoopBackOff?'));
    expect(box).toHaveValue('Typed first\n\nWhy is pod web-1 in shop CrashLoopBackOff?');
    expect(box).toHaveAttribute('data-focus-requested', 'true');
  });

  it('offers Ask only while the new chat on the window’s cluster has no send in flight', async () => {
    await render();
    fireEvent.change(screen.getByRole('textbox', { name: 'New chat draft' }), { target: { value: 'hello' } });
    draw(paneProps.current!.below as ReactNode);
    expect(glance.canAsk).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    draw(paneProps.current!.below as ReactNode);
    expect(glance.canAsk).toBe(false);
  });

  // The URL names the cluster before its record arrives; a turn waits for it.
  it('offers no Ask until the window’s cluster is ready', async () => {
    activeCluster.ready = false;
    await render();
    draw(paneProps.current!.below as ReactNode);
    expect(glance.canAsk).toBe(false);
  });

  it('offers no Ask without a cluster', async () => {
    activeCluster.clusterID = undefined;
    activeCluster.ready = false;
    await render();
    draw(paneProps.current!.below as ReactNode);
    expect(glance.canAsk).toBe(false);
    act(() => glance.onAsk!('Why is pod web-1 in shop CrashLoopBackOff?'));
    expect(screen.getByRole('textbox', { name: 'New chat draft' })).toHaveValue('');
  });

  it('moves to the chat the first send created, leaving Back where it was', async () => {
    const { router } = await render();
    await act(async () => {
      (paneProps.current!.onCreated as (id: string) => void)('c9');
    });

    expect(router.state.location.pathname).toBe('/chat/c9');
  });

  it('opens the right sidebar as the first chat is created', async () => {
    await render();
    await act(async () => {
      (paneProps.current!.onCreated as (id: string) => void)('c9');
    });
    expect(localStorage.getItem(SIDEBAR_OPEN)).toBe('true');
  });

  it('leaves the right sidebar closed once the user has closed it', async () => {
    localStorage.setItem(SIDEBAR_OPEN, 'false');
    await render();
    await act(async () => {
      (paneProps.current!.onCreated as (id: string) => void)('c9');
    });
    expect(localStorage.getItem(SIDEBAR_OPEN)).toBe('false');
  });
});
