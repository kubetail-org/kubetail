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
import { describe, expect, it } from 'vitest';

import type { Chat, ChatMessage, ChatToolCall } from '@/lib/chats';
import type { LogsViewAction } from '@/lib/logs-view';
import { clusterRecord } from '@/test-utils';

import { callStatus, callWindowState, chatStatus, clusterStatus } from './log-window-state';
import type { CallStatus, CallWindowState, ChatStatus, ClusterStatus } from './log-window-state';

const TITLE = 'Why is web down';
const prod = clusterRecord({ context: 'prod' });
const chat = { id: 'chat-1', title: TITLE, clusterID: prod.id } as unknown as Chat;
const action = { grep: 'error' } as unknown as LogsViewAction;

const call = (id: string, logsView: LogsViewAction | null) =>
  ({ id, action: { logsView, logsRead: null, logsWatch: null }, background: null }) as unknown as ChatToolCall;
const transcript = (...calls: ChatToolCall[]) => [{ id: 'm1', toolCalls: calls } as unknown as ChatMessage];

describe('chatStatus', () => {
  it.each([
    ['live', [chat], [], 'present'],
    ['reconnecting', [chat], [], 'present'],
    ['live', [], ['chat-1'], 'unresolved'],
    ['reconnecting', [], ['chat-1'], 'unresolved'],
    ['live', [], [], 'deleted'],
    ['reconnecting', [], [], 'pending'],
    ['connecting', [], [], 'pending'],
    ['failed', [], [], 'failed'],
  ] as const)('a %s list holding %j and naming %j unresolved says %s', (phase, chats, unresolved, kind) => {
    expect(chatStatus(chats, new Set(unresolved), phase, 'chat-1').kind).toBe(kind);
  });
});

describe('callStatus', () => {
  it.each([
    ['live', transcript(call('call-1', action)), 'found'],
    ['reconnecting', transcript(call('call-1', action)), 'found'],
    ['live', transcript(call('call-2', action)), 'absent'],
    ['live', transcript(call('call-1', null)), 'absent'],
    ['reconnecting', transcript(call('call-2', action)), 'pending'],
    ['reconnecting', transcript(call('call-1', null)), 'pending'],
    ['connecting', [], 'pending'],
    ['failed', [], 'failed'],
  ] as const)('a %s transcript says %s', (phase, messages, kind) => {
    expect(callStatus(messages, phase, 'call-1').kind).toBe(kind);
  });

  it('carries the call and its action', () => {
    expect(callStatus(transcript(call('call-1', action)), 'live', 'call-1')).toEqual({
      kind: 'found',
      callId: 'call-1',
      action,
    });
  });
});

describe('clusterStatus', () => {
  it.each([
    [[prod], 'live', 'found'],
    [[], 'reconnecting', 'found'],
    [null, 'connecting', 'pending'],
    [null, 'failed', 'failed'],
  ] as const)('%j in a %s watch says %s', (clusters, phase, kind) => {
    expect(clusterStatus(clusters, phase).kind).toBe(kind);
  });
});

describe('callWindowState', () => {
  const chats: Record<ChatStatus['kind'], ChatStatus> = {
    present: { kind: 'present', chat },
    deleted: { kind: 'deleted' },
    unresolved: { kind: 'unresolved' },
    pending: { kind: 'pending' },
    failed: { kind: 'failed' },
  };
  const calls: Record<CallStatus['kind'], CallStatus> = {
    found: { kind: 'found', callId: 'call-1', action },
    absent: { kind: 'absent' },
    pending: { kind: 'pending' },
    failed: { kind: 'failed' },
  };
  const clusters: Record<ClusterStatus['kind'], ClusterStatus> = {
    found: { kind: 'found', clusters: [prod] },
    pending: { kind: 'pending' },
    failed: { kind: 'failed' },
  };

  // Every combination: the chat, the call and the clusters, then what the body draws and
  // what the footer links (the chat's title, null for the chat untitled, undefined for none).
  it.each([
    ['present', 'found', 'found', 'view', TITLE],
    ['present', 'found', 'pending', 'loading', TITLE],
    ['present', 'found', 'failed', 'failed', TITLE],
    ['present', 'absent', 'found', 'unavailable', TITLE],
    ['present', 'absent', 'pending', 'unavailable', TITLE],
    ['present', 'absent', 'failed', 'unavailable', TITLE],
    ['present', 'pending', 'found', 'loading', TITLE],
    ['present', 'pending', 'pending', 'loading', TITLE],
    ['present', 'pending', 'failed', 'failed', TITLE],
    ['present', 'failed', 'found', 'failed', TITLE],
    ['present', 'failed', 'pending', 'failed', TITLE],
    ['present', 'failed', 'failed', 'failed', TITLE],
    ['deleted', 'found', 'found', 'deleted', undefined],
    ['deleted', 'found', 'pending', 'deleted', undefined],
    ['deleted', 'found', 'failed', 'deleted', undefined],
    ['deleted', 'absent', 'found', 'deleted', undefined],
    ['deleted', 'absent', 'pending', 'deleted', undefined],
    ['deleted', 'absent', 'failed', 'deleted', undefined],
    ['deleted', 'pending', 'found', 'deleted', undefined],
    ['deleted', 'pending', 'pending', 'deleted', undefined],
    ['deleted', 'pending', 'failed', 'deleted', undefined],
    ['deleted', 'failed', 'found', 'deleted', undefined],
    ['deleted', 'failed', 'pending', 'deleted', undefined],
    ['deleted', 'failed', 'failed', 'deleted', undefined],
    ['unresolved', 'found', 'found', 'unresolved', null],
    ['unresolved', 'found', 'pending', 'unresolved', null],
    ['unresolved', 'found', 'failed', 'unresolved', null],
    ['unresolved', 'absent', 'found', 'unresolved', null],
    ['unresolved', 'absent', 'pending', 'unresolved', null],
    ['unresolved', 'absent', 'failed', 'unresolved', null],
    ['unresolved', 'pending', 'found', 'unresolved', null],
    ['unresolved', 'pending', 'pending', 'unresolved', null],
    ['unresolved', 'pending', 'failed', 'unresolved', null],
    ['unresolved', 'failed', 'found', 'unresolved', null],
    ['unresolved', 'failed', 'pending', 'unresolved', null],
    ['unresolved', 'failed', 'failed', 'unresolved', null],
    ['pending', 'found', 'found', 'loading', null],
    ['pending', 'found', 'pending', 'loading', null],
    ['pending', 'found', 'failed', 'failed', null],
    ['pending', 'absent', 'found', 'loading', null],
    ['pending', 'absent', 'pending', 'loading', null],
    ['pending', 'absent', 'failed', 'failed', null],
    ['pending', 'pending', 'found', 'loading', null],
    ['pending', 'pending', 'pending', 'loading', null],
    ['pending', 'pending', 'failed', 'failed', null],
    ['pending', 'failed', 'found', 'failed', null],
    ['pending', 'failed', 'pending', 'failed', null],
    ['pending', 'failed', 'failed', 'failed', null],
    ['failed', 'found', 'found', 'failed', null],
    ['failed', 'found', 'pending', 'failed', null],
    ['failed', 'found', 'failed', 'failed', null],
    ['failed', 'absent', 'found', 'failed', null],
    ['failed', 'absent', 'pending', 'failed', null],
    ['failed', 'absent', 'failed', 'failed', null],
    ['failed', 'pending', 'found', 'failed', null],
    ['failed', 'pending', 'pending', 'failed', null],
    ['failed', 'pending', 'failed', 'failed', null],
    ['failed', 'failed', 'found', 'failed', null],
    ['failed', 'failed', 'pending', 'failed', null],
    ['failed', 'failed', 'failed', 'failed', null],
  ] satisfies [
    ChatStatus['kind'],
    CallStatus['kind'],
    ClusterStatus['kind'],
    CallWindowState['kind'],
    string | null | undefined,
  ][])('chat %s, call %s, clusters %s: %s, linking %s', (chatKind, callKind, clusterKind, kind, chatLink) => {
    const state = callWindowState(chats[chatKind], calls[callKind], clusters[clusterKind]);
    expect(state.kind).toBe(kind);
    expect(state.chatLink).toBe(chatLink);
  });

  it("draws the call's view on the chat's cluster, and names that cluster in the bar", () => {
    expect(callWindowState(chats.present, calls.found, clusters.found)).toEqual({
      kind: 'view',
      view: { clusterId: prod.id, chatId: 'chat-1', callId: 'call-1', action },
      chatTitle: TITLE,
      chatLink: TITLE,
      cluster: prod,
    });
  });

  it('names no cluster the list lacks, or before the chat is known', () => {
    expect(callWindowState(chats.present, calls.found, { kind: 'found', clusters: [] }).cluster).toBeUndefined();
    expect(callWindowState(chats.pending, calls.found, clusters.found).cluster).toBeUndefined();
  });
});
