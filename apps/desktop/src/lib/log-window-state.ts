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

// What a call's log window draws, from the three watches it reads. Each question is
// answered from its own watch, and `callWindowState` joins the answers once.
import type { Chat, ChatMessage } from '@/lib/chats';
import type { Cluster } from '@/lib/clusters';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import { viewOfCall } from '@/lib/logs-view';
import type { LogsView, LogsViewAction } from '@/lib/logs-view';

// A watch with nothing to say yet is pending, `failed` when its replay was refused.
type Unknown = { kind: 'pending' } | { kind: 'failed' };

const unknown = (phase: SubscriptionPhase): Unknown => (phase === 'failed' ? { kind: 'failed' } : { kind: 'pending' });

/**
 * The chat, from the chats watch alone. Absence is a live list's to say: one still listing,
 * or held through a replay, lacks a chat it has yet to reach. An unresolved chat exists,
 * and is present while the list holds its last row.
 */
export type ChatStatus = { kind: 'present'; chat: Chat } | { kind: 'deleted' } | { kind: 'unresolved' } | Unknown;

export function chatStatus(
  chats: readonly Chat[],
  unresolved: ReadonlySet<string>,
  phase: SubscriptionPhase,
  chatId: string,
): ChatStatus {
  const chat = chats.find((c) => c.id === chatId);
  if (chat) return { kind: 'present', chat };
  if (unresolved.has(chatId)) return { kind: 'unresolved' };
  if (phase === 'live') return { kind: 'deleted' };
  return unknown(phase);
}

/**
 * The call's view, from the messages watch alone. A held transcript can lack the call, or
 * predate the view a task names later, so only a live one says it is absent.
 */
export type CallStatus = { kind: 'found'; callId: string; action: LogsViewAction } | { kind: 'absent' } | Unknown;

export function callStatus(messages: readonly ChatMessage[], phase: SubscriptionPhase, callId: string): CallStatus {
  const call = messages.flatMap((m) => m.toolCalls).find((c) => c.id === callId);
  const action = call && viewOfCall(call);
  if (action) return { kind: 'found', callId, action };
  if (phase === 'live') return { kind: 'absent' };
  return unknown(phase);
}

/** The clusters, from the clusters watch alone. A list that lacks the cluster still names none. */
export type ClusterStatus = { kind: 'found'; clusters: readonly Cluster[] } | Unknown;

export function clusterStatus(clusters: readonly Cluster[] | null, phase: SubscriptionPhase): ClusterStatus {
  return clusters ? { kind: 'found', clusters } : unknown(phase);
}

/**
 * What the window draws. `chatLink` is the footer's link: the chat's title, null for the
 * chat before its title is known, undefined for none. `cluster` is the bar's.
 */
export type CallWindowState = { chatLink: string | null | undefined; cluster: Cluster | undefined } & (
  | { kind: 'view'; view: LogsView; chatTitle: string }
  | { kind: 'loading' | 'failed' | 'deleted' | 'unresolved' | 'unavailable' }
);

/**
 * Joins the three answers. A settled answer beats an unsettled one: a deleted or unresolved
 * chat, then a call its live transcript lacks, each says all there is to say whatever the
 * other watches hold. Then a failure beats pending, since a refused replay will not settle.
 */
export function callWindowState(chat: ChatStatus, call: CallStatus, clusters: ClusterStatus): CallWindowState {
  if (chat.kind === 'deleted') return { kind: 'deleted', chatLink: undefined, cluster: undefined };
  // The host's answer names the chat, so it is linked until a live list says it is gone.
  if (chat.kind !== 'present') {
    if (chat.kind === 'unresolved') return { kind: 'unresolved', chatLink: null, cluster: undefined };
    const kind = chat.kind === 'failed' || call.kind === 'failed' || clusters.kind === 'failed' ? 'failed' : 'loading';
    return { kind, chatLink: null, cluster: undefined };
  }

  const { id, title, clusterID } = chat.chat;
  const cluster = clusters.kind === 'found' ? clusters.clusters.find((c) => c.id === clusterID) : undefined;
  const shared = { chatLink: title, cluster };
  if (call.kind === 'absent') return { kind: 'unavailable', ...shared };
  if (call.kind === 'failed' || clusters.kind === 'failed') return { kind: 'failed', ...shared };
  if (call.kind === 'pending' || clusters.kind === 'pending') return { kind: 'loading', ...shared };
  return {
    kind: 'view',
    view: { clusterId: clusterID, chatId: id, callId: call.callId, action: call.action },
    chatTitle: title,
    ...shared,
  };
}
