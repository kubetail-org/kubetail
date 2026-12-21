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
import { incidentRecord, notificationRecord } from '@/test-utils';

const { sendMock } = vi.hoisted(() => ({ sendMock: vi.fn() }));
vi.mock('urql', () => ({ useMutation: () => [{}, sendMock] }));

const { navigate } = vi.hoisted(() => ({ navigate: vi.fn() }));
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }));
// The window is on dev; 1 and 2 are clusters it can switch to, and 'off' one it cannot.
vi.mock('@/lib/active-cluster', () => ({ useActiveCluster: () => ({ clusterID: 'dev' }) }));
// The provider leaves 'off' out of the switchable contexts.
const { kubePhase } = vi.hoisted(() => ({ kubePhase: { current: 'live' } }));
vi.mock('@/lib/kube-config', () => ({
  useKubeConfig: () => ({
    canSwitchTo: (id: string) => kubePhase.current === 'live' && ['dev', '1', '2'].includes(id),
  }),
}));
// The focused log view, which a switch of cluster clears.
const { clearView } = vi.hoisted(() => ({ clearView: vi.fn() }));
vi.mock('@/lib/logs-view', () => ({ useLogsView: () => ({ clear: clearView }) }));

const { investigationDraft, useInvestigateInChat } = await import('./investigate');

const wrapper = ({ children }: { children: ReactNode }) => <ChatOutboxProvider>{children}</ChatOutboxProvider>;
// The hook and the new chat's composer, on cluster 1, over the one outbox.
const seed = { model: { providerID: 'fake', id: 'fake' }, effort: 'high' };
const OFF = {
  sandboxDisabled: false,
  networkEnabled: false,
  permissionMode: null,
  permissionModeInEffect: 'Manual' as const,
};
const renderInvestigate = (clusterID = '1') =>
  renderHook(() => ({ ...useInvestigateInChat(clusterID), newChat: useChatOutbox('chat', null, clusterID, seed) }), {
    wrapper,
  });
// What the press wrote into the URL, over a window on `prev`.
const searchFrom = (prev: Record<string, string>) => navigate.mock.lastCall![0].search(prev);

beforeEach(() => {
  vi.clearAllMocks();
  kubePhase.current = 'live';
});

describe('investigationDraft', () => {
  it('names the notification, then its body, cluster, resource and start, a line each', () => {
    const draft = investigationDraft(notificationRecord(), 'prod', incidentRecord({ subjectLabel: 'Node node-3' }));
    expect(draft).toBe(
      [
        'Investigate this notification: Crash loop',
        'Deployment default/web on prod',
        'Cluster: prod',
        'Resource: Node node-3',
        'Started: 2026-11-01T00:00:00Z',
      ].join('\n'),
    );
  });

  it('spells out an invisible or reordering character in the cluster’s words', () => {
    const draft = investigationDraft(
      notificationRecord({ title: 'web\u202E', body: 'on\u{E0041}prod\nnext line' }),
      'prod\u200B',
      incidentRecord({ subjectLabel: 'Node\u2066' }),
    );
    expect(draft).toBe(
      [
        'Investigate this notification: web\\u{202E}',
        'on\\u{E0041}prod',
        'next line',
        'Cluster: prod\\u{200B}',
        'Resource: Node\\u{2066}',
        'Started: 2026-11-01T00:00:00Z',
      ].join('\n'),
    );
  });

  it('spells out a start it cannot read as a time', () => {
    const draft = investigationDraft(notificationRecord({ occurredAt: 'soon\u202e' }), undefined, null);
    expect(draft.split('\n').at(-1)).toBe('Started: soon\\u{202E}');
  });

  it('leaves out a cluster and a resource it lacks', () => {
    for (const incident of [undefined, null]) {
      expect(investigationDraft(notificationRecord(), undefined, incident)).toBe(
        'Investigate this notification: Crash loop\nDeployment default/web on prod\nStarted: 2026-11-01T00:00:00Z',
      );
    }
  });
});

describe('useInvestigateInChat', () => {
  // The window is on cluster 1 until the navigation lands, and Send there would ask it of cluster 1.
  it('lands the draft in the new chat on the notification’s cluster, never the one the window is on', () => {
    const { result } = renderHook(
      () => ({
        ...useInvestigateInChat('2'),
        here: useChatOutbox('chat', null, '1', seed),
        there: useChatOutbox('chat', null, '2', seed),
      }),
      { wrapper },
    );
    act(() => result.current.investigate('Investigate this'));
    expect(result.current.here.draft).toBe('');
    expect(result.current.there.draft).toBe('Investigate this');
  });

  it.each([
    { clusterID: '1', reachable: true },
    { clusterID: 'off', reachable: false },
    { clusterID: 'gone', reachable: false },
  ])('reaches only a current cluster the window can switch to: $clusterID', ({ clusterID, reachable }) => {
    expect(renderInvestigate(clusterID).result.current.reachable).toBe(reachable);
  });

  // A replay can delete the held row, stranding the draft under it.
  it('reaches no cluster while the clusters list reconnects', () => {
    kubePhase.current = 'reconnecting';
    expect(renderInvestigate('1').result.current.reachable).toBe(false);
  });

  it('holds the new chat busy while its send is in flight or held, until a Discard', async () => {
    let answer!: (result: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    const { result } = renderInvestigate();
    expect(result.current.newChatIdle).toBe(true);
    act(() => result.current.newChat.setDraft('typed'));
    let sent!: Promise<unknown>;
    act(() => {
      sent = result.current.newChat.submit(OFF);
    });
    expect(result.current.newChatIdle).toBe(false);

    await act(async () => {
      answer({ error: { networkError: new Error('unreachable'), graphQLErrors: [] } });
      await sent;
    });
    expect(result.current.newChat.send.status).toBe('held');
    expect(result.current.newChatIdle).toBe(false);

    act(() => result.current.newChat.discard());
    expect(result.current.newChatIdle).toBe(true);
  });

  it('frees the new chat once its send is accepted', async () => {
    sendMock.mockResolvedValue({
      data: { chatSend: { id: 'm1', chatID: 'c1', seq: 1, commitRevision: 1, status: 'Streaming' } },
    });
    const { result } = renderInvestigate();
    act(() => result.current.newChat.setDraft('typed'));
    await act(async () => {
      await result.current.newChat.submit(OFF);
    });
    expect(result.current.newChatIdle).toBe(true);
  });

  it('lands the draft unsent in the new chat on the cluster, leaving its namespace and focused view', () => {
    const { result } = renderInvestigate();
    act(() => result.current.investigate('Investigate this'));
    expect(result.current.newChat.draft).toBe('Investigate this');
    expect(result.current.newChat.send).toEqual({ status: 'idle' });
    expect(clearView).toHaveBeenCalledTimes(1);

    expect(navigate).toHaveBeenCalledTimes(1);
    expect(navigate.mock.lastCall![0].to).toBe('/chat');
    expect(searchFrom({ cluster: 'dev', namespace: 'web', chat: 'c1', resource: 'pods' })).toEqual({
      cluster: '1',
      namespace: undefined,
      chat: undefined,
      resource: 'pods',
    });
  });

  it('keeps the namespace and focused view on the cluster the window is on, and joins onto a waiting draft', () => {
    const { result } = renderInvestigate('dev');
    act(() => result.current.newChat.setDraft('typed'));
    act(() => result.current.investigate('Investigate this'));
    expect(result.current.newChat.draft).toBe('typed\n\nInvestigate this');
    expect(clearView).not.toHaveBeenCalled();
    expect(searchFrom({ cluster: 'dev', namespace: 'web', chat: 'c1' })).toEqual({
      cluster: 'dev',
      namespace: 'web',
      chat: undefined,
    });
  });
});
