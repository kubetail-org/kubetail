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
// The focused view: the one log view a window draws in full, in chat mode's right
// sidebar. It is a call of a chat, the call's id and the view Local-Server resolved:
// a LogsView call's action, or a LogsRead or LogsWatch call's View around this. It is held
// beside the right sidebar's state. It is chrome, not what the window
// is looking at, so it is out of the URL and not persisted: a new window opens with
// none. `set` also opens the right sidebar, since a view set with the panel closed is
// a view nobody sees. The grep and the timestamp settings the user picks in the viewer's
// toolbar are held here, not in the panel, so they outlive the panel's unmount while the
// sidebar is collapsed.
// `viewport` is where the viewer writes what is on screen, one per window, which the
// composer pulls at send.
import { createContext, useContext, useMemo, useState } from 'react';
import type { ReactNode } from 'react';

import type { ChatToolCall } from '@/lib/chats';
import type { LogViewportHandle } from '@/lib/log-viewport';
import { createLogViewportHandle } from '@/lib/log-viewport';
import { logsSourceKind } from '@/lib/object-actions';
import type { ObjectRef } from '@/lib/object-actions';
import { useRightSidebar } from '@/lib/right-sidebar';
import { type TimestampChoices, useSettleTimestampChoices } from '@/lib/timestamp-settings';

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
  /** The grep the user applied over the action's; unset until they do. */
  grep?: string;
  /** The timestamp settings the user chose for this view; unset until they do. */
  timestampChoices?: TimestampChoices;
};

/**
 * The view a call opens, as its card's Expand or View around this sets it: a LogsView
 * call's action, a LogsRead call's view around, or a LogsWatch task's, which arrives
 * when the watch ends. Null for any other call.
 */
export function viewOfCall(call: Pick<ChatToolCall, 'action' | 'background'>): LogsViewAction | null {
  if (call.action?.logsView) return call.action.logsView;
  if (call.action?.logsRead) return call.action.logsRead.viewAround;
  if (call.action?.logsWatch) return call.background?.viewAround ?? null;
  return null;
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

type LogsViewContextValue = {
  view: LogsView | null;
  /** Focuses a view, keeping the user's grep and timestamp choices when it is the call already focused. */
  set: (view: LogsView) => void;
  setGrep: (grep: string) => void;
  setTimestampChoices: (choices: TimestampChoices) => void;
  clear: () => void;
  viewport: LogViewportHandle;
};

const LogsViewContext = createContext<LogsViewContextValue | null>(null);

export function LogsViewProvider({ children }: { children: ReactNode }) {
  const [view, setView] = useState<LogsView | null>(null);
  const [viewport] = useState(createLogViewportHandle);
  const { show } = useRightSidebar();
  // Here and not in the viewer, so a collapsed sidebar's view settles too.
  useSettleTimestampChoices(view?.timestampChoices, (timestampChoices) =>
    setView((last) => last && { ...last, timestampChoices }),
  );
  const value = useMemo<LogsViewContextValue>(
    () => ({
      view,
      set: (next) => {
        setView((last) =>
          last?.callId === next.callId ? { ...next, grep: last.grep, timestampChoices: last.timestampChoices } : next,
        );
        show();
      },
      setGrep: (grep) => setView((last) => last && { ...last, grep }),
      setTimestampChoices: (timestampChoices) => setView((last) => last && { ...last, timestampChoices }),
      clear: () => setView(null),
      viewport,
    }),
    [view, show, viewport],
  );
  return <LogsViewContext.Provider value={value}>{children}</LogsViewContext.Provider>;
}

export function useLogsView(): LogsViewContextValue {
  const ctx = useContext(LogsViewContext);
  if (!ctx) throw new Error('useLogsView must be used within a LogsViewProvider');
  return ctx;
}
