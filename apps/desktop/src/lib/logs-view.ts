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
// A log view: what a log window or a transcript card reads, as the action Local-Server
// resolved for a chat's call, or one built here for an object.
import type { LogsScopeInput } from '@/gql/graphql';
import type { ChatToolCall } from '@/lib/chats';
import { logsSourceKind } from '@/lib/object-actions';
import type { ObjectRef } from '@/lib/object-actions';

export type LogsViewAction = NonNullable<NonNullable<ChatToolCall['action']>['logsView']>;

export type LogsReadAction = NonNullable<NonNullable<ChatToolCall['action']>['logsRead']>;

export type LogsWatchAction = NonNullable<NonNullable<ChatToolCall['action']>['logsWatch']>;

/** A LogsWatch call's task: its lines, why it ended and its view around arrive on it. */
export type LogsWatchTask = NonNullable<ChatToolCall['background']>;

export type LogsView = {
  /** The chat's cluster: the action does not carry it, and the client reads it. */
  clusterId: string;
  chatId: string;
  callId: string;
  action: LogsViewAction;
};

/**
 * The view a call opens, as its card's Expand or View around this opens it: a LogsView
 * call's action, a LogsRead call's view around, or a LogsWatch task's, which arrives
 * when the watch ends. Null for any other call.
 */
export function viewOfCall(call: Pick<ChatToolCall, 'action' | 'background'>): LogsViewAction | null {
  if (call.action?.logsView) return call.action.logsView;
  if (call.action?.logsRead) return call.action.logsRead.viewAround;
  if (call.action?.logsWatch) return call.background?.viewAround ?? null;
  return null;
}

/**
 * Whether a view follows the log on its card: a tail pinned to the end, while it is its chat's
 * newest view. `until` is the next view's `resolvedAt`, null for the newest.
 */
export function runsLive({ anchor, pinToEnd }: LogsViewAction, until: string | null): boolean {
  return anchor.kind === 'Tail' && pinToEnd && until === null;
}

const TAIL: LogsViewAction['anchor'] = { kind: 'Tail', at: null };

/**
 * An object's logs: every container, from the newest line, following. A workload reads the
 * pods it runs. The source is bound to the object's uid, so one recreated under its name
 * reads as missing. Undefined for a kind no log view reads.
 */
export function objectLogsAction(
  object: Pick<ObjectRef, 'apiVersion' | 'resource' | 'namespace' | 'name' | 'uid'>,
): LogsViewAction | undefined {
  const kind = logsSourceKind(object);
  if (!kind) return undefined;
  const { namespace, name, uid } = object;
  return {
    sources: [{ namespace, kind, name, containers: [], allContainers: true, previous: false, uid }],
    filters: [],
    grep: '',
    anchor: TAIL,
    pinToEnd: true,
    resolvedAt: '',
  };
}

/**
 * The action's scope as an input, field by field: the action came off a query and carries
 * `__typename`s an input refuses.
 */
export function scopeInput({ sources, filters, grep }: LogsViewAction): LogsScopeInput {
  return {
    sources: sources.map(({ namespace, kind, name, containers, allContainers, previous, uid }) => ({
      namespace,
      kind,
      name,
      containers,
      allContainers,
      previous,
      uid,
    })),
    filters: filters.map(({ field, values }) => ({ field, values })),
    grep,
  };
}
