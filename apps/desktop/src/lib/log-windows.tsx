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

// The app window's side of its log windows. The host keeps the pair (`log_windows.rs`):
// this provider subscribes to it, folds its frames into one map by label, and sends
// the app window's commands, each naming the page the subscribe answered. A window shows
// a chat's tool call or an object's logs; only a call's has a chat, which reads its push.
import { useNavigate } from '@tanstack/react-router';
import { Channel, invoke } from '@tauri-apps/api/core';
import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';

import { useActiveCluster } from '@/lib/active-cluster';
import { reportHostActionError, reportHostError } from '@/lib/error-bus';
import type { LogViewportHandle } from '@/lib/log-viewport';
import { createMirror } from '@/lib/log-window-push';
import type { ViewportMirror, ViewportPush } from '@/lib/log-window-push';
import { useLogsView } from '@/lib/logs-view';
import type { LogsView } from '@/lib/logs-view';
import type { ObjectRef } from '@/lib/object-actions';
import { useRightSidebar } from '@/lib/right-sidebar';

/** A chat's tool call, as a log window shows it. */
export type CallSource = { type: 'call'; clusterId: string; chatId: string; callId: string };

/** An object whose logs a log window shows, all its containers from the newest line. */
export type ObjectSource = {
  type: 'object';
  clusterId: string;
  apiVersion: string;
  resource: string;
  kind: string;
  namespace: string;
  name: string;
  uid: string;
};

/** What a log window shows, on one cluster. The host keeps one window per source. */
export type LogWindowSource = CallSource | ObjectSource;

/** One live log window of this app window. `focusSeq` rises each time one is focused. */
export type LogWindow<S extends LogWindowSource = LogWindowSource> = S & { label: string; focusSeq: number };

const isCall = (w: LogWindow): w is LogWindow<CallSource> => w.type === 'call';

// Whether two views are of one call: a call id names a call only within its chat.
const sameCall = (a: LogsView, b: LogsView) =>
  a.clusterId === b.clusterId && a.chatId === b.chatId && a.callId === b.callId;

const callKey = (chatId: string, callId: string) => `${chatId}/${callId}`;

/** A window as the host's frames carry it: with its last push, which goes to its mirror. */
type Pushed = LogWindow & { push: ViewportPush | null };

type Frame =
  | { snapshot: { windows: Pushed[] } }
  | { opened: { window: Pushed } }
  | { closed: { label: string } }
  | { viewport: { label: string; push: ViewportPush | null } }
  | { focused: { label: string; focusSeq: number } }
  | { showChat: { chatId: string } };

type LogWindowsContextValue = {
  /** Whether a command can be sent: the subscribe has answered and the cluster is known. */
  ready: boolean;
  /** The window on a chat's call, if it has one. */
  windowOf: (chatId: string, callId: string) => LogWindow<CallSource> | undefined;
  /** Moves a view into a window of its own, or surfaces the one it has. */
  open: (view: LogsView) => void;
  /** Whether an open of a chat's call is queued or in flight, which carries the view's grep and choices. */
  moving: (chatId: string, callId: string) => boolean;
  /** Opens an object's logs in a window on the app window's cluster, or surfaces the one it has. */
  openObject: (object: ObjectRef) => void;
  /** Surfaces the window on a chat's call. */
  focus: (chatId: string, callId: string) => void;
  /** A chat's window focused last, and its mirror, if it has one. */
  shownWindowOf: (chatId: string) => { window: LogWindow<CallSource>; viewport: LogViewportHandle } | null;
};

/** The path the host loads into every log window (`window_manager.rs`'s spec for `logs-N`). */
export const LOGS_WINDOW_PATH = '/logs';

export const LogWindowsContext = createContext<LogWindowsContextValue | null>(null);

export function LogWindowsProvider({ children }: { children: ReactNode }) {
  const navigate = useNavigate();
  const focused = useLogsView();
  const sidebar = useRightSidebar();
  const { clusterID } = useActiveCluster();
  const [page, setPage] = useState<number | null>(null);
  const [windows, setWindows] = useState<ReadonlyMap<string, LogWindow>>(() => new Map());
  // How many opens of each call are queued or in flight, by `callKey`.
  const [moves, setMoves] = useState<ReadonlyMap<string, number>>(() => new Map());
  // Each live window's viewport, out of React state: a push re-renders only what reads
  // its mirror. A mirror is never replaced while its window lives, so a reader holding
  // it keeps hearing.
  const [mirrors] = useState(() => new Map<string, ViewportMirror>());
  // The last cluster check: the cluster the windows belong to, the page it ran
  // under, and how many snapshots had landed.
  const checked = useRef<{ cluster?: string; page: number | null; snapshots: number }>({ page: null, snapshots: 0 });
  const snapshots = useRef(0);

  // What a frame reads when it lands, and an open when its turn comes and when the
  // host answers it, not when it was queued.
  const latest = useRef({ focused, sidebar, navigate });
  useEffect(() => {
    latest.current = { focused, sidebar, navigate };
  });

  // Opens and closes go one at a time: the host's open is async and its close is not,
  // so a close sent behind an open could run before the open reserves its window.
  const queue = useRef(Promise.resolve());
  // `report` says whether the user asked for the command: a cleanup's failure is
  // only logged.
  const enqueue = useCallback((command: () => Promise<void>, report: (e: unknown) => void) => {
    queue.current = queue.current.then(command).catch(report);
  }, []);

  // A channel per subscribe: Tauri ends a channel when the host drops the side a
  // subscribe handed it, and a later subscribe (the dev-mode remount's) drops the
  // earlier one's. The host sends only on the channel it kept, and every channel
  // folds through the same handler. The host mints pages from one rising counter, so
  // the largest answer is the current page whichever subscribe it answered last.
  useEffect(() => {
    // Folds a window's push into its mirror, made on first sight, and returns the window.
    const seen = ({ push, ...w }: Pushed): LogWindow => {
      let mirror = mirrors.get(w.label);
      if (!mirror) {
        mirror = createMirror();
        mirrors.set(w.label, mirror);
      }
      mirror.fold(push);
      return w;
    };
    const channel = new Channel<Frame>((frame) => {
      if ('snapshot' in frame) {
        snapshots.current += 1;
        const next = new Map(frame.snapshot.windows.map((w) => [w.label, seen(w)]));
        mirrors.forEach((_, label) => {
          if (!next.has(label)) mirrors.delete(label);
        });
        setWindows(next);
      } else if ('opened' in frame) {
        const w = seen(frame.opened.window);
        setWindows((last) => new Map(last).set(w.label, w));
      } else if ('viewport' in frame) {
        mirrors.get(frame.viewport.label)?.fold(frame.viewport.push);
      } else if ('focused' in frame) {
        const { label, focusSeq } = frame.focused;
        setWindows((last) => {
          const w = last.get(label);
          return w ? new Map(last).set(label, { ...w, focusSeq }) : last;
        });
      } else if ('closed' in frame) {
        const { label } = frame.closed;
        mirrors.delete(label);
        setWindows((last) => {
          if (!last.has(label)) return last;
          const next = new Map(last);
          next.delete(label);
          return next;
        });
      } else if ('showChat' in frame) {
        void latest.current.navigate({ to: '/chat/$chatId', params: { chatId: frame.showChat.chatId } });
      }
    });
    invoke<{ page: number }>('log_window_subscribe', { channel }).then(
      (answer) => setPage((last) => Math.max(last ?? 0, answer.page)),
      reportHostError,
    );
  }, [mirrors]);

  // The windows belong to the app window's cluster, so a change to another closes
  // them all. The first cluster after the subscribe is held with no close; the
  // windows are checked against it instead, once per snapshot (a reload can
  // interrupt a change, leaving another cluster's window) and once per page (a
  // close sent on a page the host has ended was refused). An undefined cluster
  // (before the clusters bookmark, no context left) changes nothing. `windows` is a
  // dependency so a snapshot is checked as it lands.
  useEffect(() => {
    if (page === null || clusterID === undefined) return;
    const last = checked.current;
    const unchecked = last.page !== page || last.snapshots !== snapshots.current;
    const close =
      (last.cluster !== undefined && last.cluster !== clusterID) ||
      (unchecked && [...windows.values()].some((w) => w.clusterId !== clusterID));
    checked.current = { cluster: clusterID, page, snapshots: snapshots.current };
    if (close) enqueue(() => invoke('log_window_close_all', { page }), reportHostError);
  }, [page, clusterID, windows, enqueue]);

  const open = useCallback(
    (view: LogsView) => {
      if (page === null) return;
      // A collapsed sidebar keeps its view, its grep and its timestamp choices, so a card's open
      // carries them.
      const was = latest.current.focused.view;
      const moved = was && sameCall(was, view) ? was : null;
      const grep = moved?.grep ?? null;
      const timestampChoices = moved?.timestampChoices ?? null;
      // The sidebar's grep and choices stay locked until the open settles, so these are the
      // view's when the window opens.
      const key = callKey(view.chatId, view.callId);
      const step = (by: number) =>
        setMoves((last) => {
          const next = new Map(last);
          const count = (next.get(key) ?? 0) + by;
          if (count === 0) next.delete(key);
          else next.set(key, count);
          return next;
        });
      step(1);
      enqueue(async () => {
        try {
          // A card drawn before a cluster change opens nothing.
          if (view.clusterId !== checked.current.cluster) return;
          const source: CallSource = {
            type: 'call',
            clusterId: view.clusterId,
            chatId: view.chatId,
            callId: view.callId,
          };
          await invoke('log_window_open', { page, source, grep, timestampChoices });
          // The view moved, so the sidebar lets it go, unless the user focused another
          // call while the window built. The sidebar's open state is per mode.
          const now = latest.current;
          if (!now.focused.view || !sameCall(now.focused.view, view)) return;
          now.focused.clear();
          if (now.sidebar.mode === 'chat' && now.sidebar.open) now.sidebar.close();
        } finally {
          step(-1);
        }
      }, reportHostActionError);
    },
    [page, enqueue],
  );

  const openObject = useCallback(
    (object: ObjectRef) => {
      const clusterId = clusterID;
      if (page === null || clusterId === undefined) return;
      const { apiVersion, resource, kind, namespace, name, uid } = object;
      const source: ObjectSource = { type: 'object', clusterId, apiVersion, resource, kind, namespace, name, uid };
      enqueue(async () => {
        // An object drawn before a cluster change opens nothing.
        if (clusterId !== checked.current.cluster) return;
        await invoke('log_window_open', { page, source, grep: null, timestampChoices: null });
      }, reportHostActionError);
    },
    [page, clusterID, enqueue],
  );

  const focus = useCallback(
    (chatId: string, callId: string) => {
      const clusterId = clusterID;
      if (page === null || clusterId === undefined) return;
      // The source an open names, so a call id in another chat names another window.
      const source: CallSource = { type: 'call', clusterId, chatId, callId };
      invoke('log_window_focus', { page, source }).catch(reportHostActionError);
    },
    [page, clusterID],
  );

  // Every card asks on every render, so the windows are keyed by call once per change.
  const ready = page !== null && clusterID !== undefined;
  const value = useMemo<LogWindowsContextValue>(() => {
    const calls = [...windows.values()].filter(isCall);
    const byCall = new Map(calls.map((w) => [callKey(w.chatId, w.callId), w]));
    // Each chat's window focused last.
    const shownByChat = new Map<string, LogWindow<CallSource>>();
    calls.forEach((w) => {
      const last = shownByChat.get(w.chatId);
      if (!last || w.focusSeq > last.focusSeq) shownByChat.set(w.chatId, w);
    });
    const shownWindowOf = (chatId: string) => {
      const shown = shownByChat.get(chatId);
      // The channel drops a mirror at once and the window from the map on the next
      // render, so a value from before it can name a window whose mirror is gone.
      const mirror = shown && mirrors.get(shown.label);
      return shown && mirror ? { window: shown, viewport: mirror.viewport } : null;
    };
    return {
      ready,
      windowOf: (chatId, callId) => byCall.get(callKey(chatId, callId)),
      open,
      moving: (chatId, callId) => moves.has(callKey(chatId, callId)),
      openObject,
      focus,
      shownWindowOf,
    };
  }, [ready, windows, moves, mirrors, open, openObject, focus]);
  return <LogWindowsContext.Provider value={value}>{children}</LogWindowsContext.Provider>;
}

export function useLogWindows(): LogWindowsContextValue {
  const ctx = useContext(LogWindowsContext);
  if (!ctx) throw new Error('useLogWindows must be used within a LogWindowsProvider');
  return ctx;
}
