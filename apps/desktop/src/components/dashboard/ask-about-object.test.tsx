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

import { act, renderHook } from '@testing-library/react';
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ChatOutboxProvider, useChatOutbox } from '@/lib/chat-outbox';
import { RightSidebarProvider, useRightSidebar } from '@/lib/right-sidebar';

const { sendMock } = vi.hoisted(() => ({ sendMock: vi.fn() }));
vi.mock('urql', () => ({ useMutation: () => [{}, sendMock] }));
vi.mock('@/gql', () => ({ graphql: () => ({}) }));

const { navigate } = vi.hoisted(() => ({ navigate: vi.fn() }));
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }));

// The window's cluster, which a test moves as a switch would before rendering again.
const { active } = vi.hoisted(() => {
  const state: { clusterID: string | undefined; ready: boolean } = { clusterID: 'c1', ready: true };
  return { active: state };
});
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => ({ clusterID: active.clusterID, ready: active.ready }),
}));

const { askDraft, useAskAboutObject, whyDraft } = await import('./ask-about-object');

const POD = { apiVersion: 'v1', resource: 'pods', kind: 'Pod', uid: 'u1', namespace: 'shop', name: 'web-1' };
const NODE = { apiVersion: 'v1', resource: 'nodes', kind: 'Node', uid: 'n1', namespace: '', name: 'node-3' };
const DEPLOYMENT = { ...POD, apiVersion: 'apps/v1', resource: 'deployments', kind: 'Deployment', name: 'web' };
const WIDGET = { ...POD, apiVersion: 'example.com/v1', resource: 'widgets', kind: 'Widget', name: 'web' };

const PICK = { model: { providerID: 'fake', id: 'fake' }, effort: 'high' };

const wrapper = ({ children }: { children: ReactNode }) => (
  <RightSidebarProvider mode="dashboard">
    <ChatOutboxProvider>{children}</ChatOutboxProvider>
  </RightSidebarProvider>
);
// The hook, the sidebar and the new dashboard chat's composer over the one set of providers.
const renderAsk = () =>
  renderHook(
    () => ({
      ...useAskAboutObject(),
      sidebar: useRightSidebar(),
      newChat: useChatOutbox('dashboard', null, active.clusterID, PICK),
    }),
    { wrapper },
  );

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  active.clusterID = 'c1';
  active.ready = true;
});

describe('askDraft', () => {
  it('names a namespaced object by its namespace and name, a cluster-scoped one by its name', () => {
    expect(askDraft(POD)).toBe('About Pod shop/web-1: ');
    expect(askDraft(NODE)).toBe('About Node node-3: ');
    expect(askDraft(DEPLOYMENT)).toBe('About Deployment shop/web: ');
  });

  // Two groups can each define a Widget, and the line is all the model reads of the object.
  it('names a dotted group’s kind with its resource and group', () => {
    expect(askDraft(WIDGET)).toBe('About Widget (widgets.example.com) shop/web: ');
    expect(askDraft({ ...WIDGET, apiVersion: 'other.io/v1' })).toBe('About Widget (widgets.other.io) shop/web: ');
  });

  it('spells out an invisible or reordering character in the cluster’s words', () => {
    expect(askDraft({ ...POD, kind: 'Wid​get', name: 'web‮' })).toBe('About Wid\\u{200B}get shop/web\\u{202E}: ');
    expect(askDraft({ ...WIDGET, apiVersion: 'exa​mple.com/v1' })).toBe(
      'About Widget (widgets.exa\\u{200B}mple.com) shop/web: ',
    );
  });
});

describe('whyDraft', () => {
  const pod = { name: 'web-1', namespace: 'shop', status: { label: 'CrashLoopBackOff', verdict: 'failing' as const } };

  it('asks why the pod is in its state', () => {
    expect(whyDraft(pod)).toBe('Why is pod web-1 in shop CrashLoopBackOff?');
  });

  it('spells out an invisible or reordering character in the cluster’s words', () => {
    expect(whyDraft({ ...pod, name: 'web\u202e', status: { ...pod.status, label: 'Err\u200bor' } })).toBe(
      'Why is pod web\\u{202E} in shop Err\\u{200B}or?',
    );
  });
});

describe('useAskAboutObject', () => {
  it('opens the sidebar on a new dashboard chat whose draft names the object, and sends nothing', () => {
    const { result } = renderAsk();
    expect(result.current.canAsk).toBe(true);
    act(() => result.current.ask(POD));

    expect(result.current.sidebar.open).toBe(true);
    expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ to: '.' }));
    expect(navigate.mock.lastCall![0].search({ resource: 'pods', chat: 'c1' })).toEqual({
      resource: 'pods',
      chat: undefined,
    });
    expect(result.current.newChat.draft).toBe('About Pod shop/web-1: ');
    expect(result.current.newChat.focusRequested).toBe(true);
    expect(result.current.newChat.send).toEqual({ status: 'idle' });
  });

  it('joins the line onto what the new chat already has', () => {
    const { result } = renderAsk();
    act(() => result.current.newChat.setDraft('typed'));
    act(() => result.current.ask(NODE));
    expect(result.current.newChat.draft).toBe('typed\n\nAbout Node node-3: ');
  });

  // The line names no cluster, so it waits on the cluster Ask ran on.
  it('leaves the line on its cluster’s new chat', () => {
    const { result, rerender } = renderAsk();
    act(() => result.current.ask(POD));
    active.clusterID = 'c2';
    rerender();
    expect(result.current.newChat.draft).toBe('');
    expect(result.current.canAsk).toBe(true);
    act(() => result.current.ask(NODE));
    expect(result.current.newChat.draft).toBe('About Node node-3: ');

    active.clusterID = 'c1';
    rerender();
    expect(result.current.newChat.draft).toBe('About Pod shop/web-1: ');
  });

  // The box is read-only while a send holds it.
  it('asks nothing while the new chat’s send is held', async () => {
    sendMock.mockResolvedValue({ error: { networkError: new Error('unreachable'), graphQLErrors: [] } });
    const { result } = renderAsk();
    act(() => result.current.newChat.setDraft('hello'));
    await act(async () => {
      await result.current.newChat.submit({
        sandboxDisabled: false,
        networkEnabled: false,
        permissionMode: null,
        permissionModeInEffect: 'Manual',
      });
    });
    expect(result.current.newChat.send).toMatchObject({ status: 'held' });
    expect(result.current.canAsk).toBe(false);
    act(() => result.current.ask(POD));
    expect(result.current.newChat.draft).toBe('hello');

    act(() => result.current.newChat.discard());
    expect(result.current.canAsk).toBe(true);
  });

  // A held record can be deleted by the replay, stranding the draft under it.
  it('asks nothing until the window’s cluster is ready on a live list', () => {
    active.ready = false;
    const { result } = renderAsk();
    expect(result.current.canAsk).toBe(false);
    act(() => result.current.ask(POD));
    expect(result.current.newChat.draft).toBe('');
  });

  it('asks nothing with no cluster', () => {
    active.clusterID = undefined;
    active.ready = false;
    const { result } = renderAsk();
    expect(result.current.canAsk).toBe(false);
    act(() => result.current.ask(POD));
    expect(result.current.newChat.draft).toBe('');
    expect(result.current.sidebar.open).toBe(false);
  });
});
