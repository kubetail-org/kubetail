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

// The notification inbox: every retained notification, held once for the window so
// the bell, its popup and the inbox read the same map, the sends that mark one
// read, and the notification settings. See docs/read-contracts/README.md,
// *Collection watch* and *State watch*. Nothing here marks a notification read
// unasked: a send follows the user's press, or a place drawn that the
// notification leads to.
import { createContext, useCallback, useContext, useEffect, useMemo, useRef } from 'react';
import { useMutation } from 'urql';

import { graphql } from '@/gql';
import type {
  NotificationCategory,
  NotificationCollectionWatchSubscription,
  NotificationEventType,
  NotificationSettingsStateWatchSubscription,
  NotificationSeverity,
} from '@/gql/graphql';
import { TONE } from '@/lib/cluster-health';
import { collectionWatchReducer } from '@/lib/graphql/collection-watch';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import { useKeyedSend } from '@/lib/graphql/use-keyed-send';
import { useLastSettled } from '@/lib/graphql/use-last-settled';
import { type Send, useSend } from '@/lib/graphql/use-send';

const NotificationCollectionWatchDocument = graphql(`
  subscription NotificationCollectionWatch {
    notificationCollectionWatch {
      type
      notification {
        id
        category
        eventType
        severity
        title
        body
        destination {
          __typename
          ... on NotificationIncidentDestination {
            incidentID
          }
        }
        occurredAt
        createdAt
        readAt
      }
    }
  }
`);

// Answered through `notificationCollectionWatch`, which is what a row draws.
const NotificationMarkReadDocument = graphql(`
  mutation NotificationMarkRead($id: NotificationID!) {
    notificationMarkRead(id: $id) {
      id
      readAt
    }
  }
`);

const NotificationMarkAllReadDocument = graphql(`
  mutation NotificationMarkAllRead {
    notificationMarkAllRead
  }
`);

const NotificationSettingsStateWatchDocument = graphql(`
  subscription NotificationSettingsStateWatch {
    notificationSettingsStateWatch {
      osEnabled
      retentionDays
    }
  }
`);

// Each answered through `notificationSettingsStateWatch`, which is what the tab draws.
const NotificationOSEnabledSetDocument = graphql(`
  mutation NotificationOSEnabledSet($enabled: Boolean!) {
    notificationOSEnabledSet(enabled: $enabled) {
      osEnabled
    }
  }
`);

const NotificationRetentionDaysSetDocument = graphql(`
  mutation NotificationRetentionDaysSet($days: Int!) {
    notificationRetentionDaysSet(days: $days) {
      retentionDays
    }
  }
`);

// An item as its watch delivers it. NonNullable: the item is null only on a Bookmark
// or a change whose record errored, which the reducer drops.
export type Notification = NonNullable<
  NotificationCollectionWatchSubscription['notificationCollectionWatch']['notification']
>;
export type NotificationSettings = NotificationSettingsStateWatchSubscription['notificationSettingsStateWatch'];

/** The unread notifications, in all and by severity. */
export type UnreadNotifications = { total: number; critical: number; warning: number; info: number };

export const NOTIFICATION_CATEGORY_LABEL: Record<NotificationCategory, string> = { Monitoring: 'Monitoring' };

export const NOTIFICATION_EVENT_TYPE_LABEL: Record<NotificationEventType, string> = {
  IncidentAlerted: 'Incident alerted',
};

export const NOTIFICATION_SEVERITY_LABEL: Record<NotificationSeverity, string> = {
  Critical: 'Critical',
  Warning: 'Warning',
  Info: 'Info',
};

// A severity's dot: critical and warning in the health tones' red and amber, info blue,
// which no health tone draws.
export const NOTIFICATION_SEVERITY_DOT: Record<NotificationSeverity, string> = {
  Critical: TONE.error.dot,
  Warning: TONE.attention.dot,
  Info: 'bg-blue-500',
};

/** The incident a notification leads to, or null for one with its details alone. */
export function incidentIDOf(notification: Notification): string | null {
  return notification.destination?.__typename === 'NotificationIncidentDestination'
    ? notification.destination.incidentID
    : null;
}

const SEVERITIES_LOUDEST_FIRST: NotificationSeverity[] = ['Critical', 'Warning', 'Info'];

// A severity's count in `UnreadNotifications`, and its word in the summary.
const SEVERITY_KEY: Record<NotificationSeverity, 'critical' | 'warning' | 'info'> = {
  Critical: 'critical',
  Warning: 'warning',
  Info: 'info',
};

/** The unread summary, as the bell's label and the inbox say it: `4 unread · 1 critical · 3 info`. */
export function summaryLine(unread: UnreadNotifications): string {
  if (unread.total === 0) return 'No unread notifications';
  const parts = [`${unread.total} unread`];
  for (const severity of SEVERITIES_LOUDEST_FIRST) {
    const key = SEVERITY_KEY[severity];
    if (unread[key] > 0) parts.push(`${unread[key]} ${key}`);
  }
  return parts.join(' · ');
}

/** The loudest severity among the unread, or null with none. */
export function loudestUnread(unread: UnreadNotifications): NotificationSeverity | null {
  return SEVERITIES_LOUDEST_FIRST.find((severity) => unread[SEVERITY_KEY[severity]] > 0) ?? null;
}

// Newest first, by `createdAt` then `id`, as the sidecar orders them.
function compareNewestFirst(a: Notification, b: Notification): number {
  const byTime = Date.parse(b.createdAt) - Date.parse(a.createdAt);
  if (byTime !== 0 || a.id === b.id) return byTime;
  // Ids by code unit, as SQLite compares them, never by locale.
  return a.id < b.id ? 1 : -1;
}

const reduceNotifications = collectionWatchReducer(
  ({ notificationCollectionWatch: { type, notification } }: NotificationCollectionWatchSubscription) => ({
    type,
    item: notification,
  }),
);

export type NotificationMarkRead = {
  /** The notifications whose send is in flight, by id. */
  marking: ReadonlySet<string>;
  /** Each notification's last refused send, by id, until its next. */
  errors: ReadonlyMap<string, string>;
  /** Sends nothing for a notification already in flight. */
  markRead: (id: string) => Promise<void>;
};

export type NotificationMarkAllRead = {
  sending: boolean;
  /** The last refused send, until the next one starts. */
  error: string | null;
  markAllRead: () => Promise<void>;
};

type NotificationsContextValue = {
  // Null until the Bookmark; the last map through a reconnect.
  notifications: Notification[] | null;
  unread: UnreadNotifications | null;
};
const NotificationsContext = createContext<NotificationsContextValue | null>(null);

// Apart from the reads, so a press redraws none of their consumers.
type SendsContextValue = { markRead: NotificationMarkRead; markAllRead: NotificationMarkAllRead };
const SendsContext = createContext<SendsContextValue | null>(null);

export function NotificationsProvider({ children }: { children: React.ReactNode }) {
  const { data } = useFoldedSubscription({ query: NotificationCollectionWatchDocument }, reduceNotifications);
  const settled = data?.snapshotComplete ?? false;
  const items = useLastSettled(settled ? data?.items : undefined, settled);

  const value = useMemo(() => {
    if (!items) return { notifications: null, unread: null };
    const notifications = [...items.values()].toSorted(compareNewestFirst);
    const unread = { total: 0, critical: 0, warning: 0, info: 0 };
    for (const n of notifications) {
      if (n.readAt !== null) continue;
      unread.total++;
      unread[SEVERITY_KEY[n.severity]]++;
    }
    return { notifications, unread };
  }, [items]);

  // Held here, not in the row or popup that sends them, so a send in flight and its
  // refusal outlive what drew them.
  const markRead = useMarkReadState();
  const markAllRead = useMarkAllReadState();
  const sends = useMemo(() => ({ markRead, markAllRead }), [markRead, markAllRead]);
  return (
    <NotificationsContext.Provider value={value}>
      <SendsContext.Provider value={sends}>{children}</SendsContext.Provider>
    </NotificationsContext.Provider>
  );
}

function useNotificationsContext(): NotificationsContextValue {
  const ctx = useContext(NotificationsContext);
  if (!ctx) throw new Error('notification hooks must be used inside <NotificationsProvider>');
  return ctx;
}

function useSendsContext(): SendsContextValue {
  const ctx = useContext(SendsContext);
  if (!ctx) throw new Error('notification hooks must be used inside <NotificationsProvider>');
  return ctx;
}

/** Every retained notification, newest first; null until the snapshot lands. */
export function useNotifications(): Notification[] | null {
  return useNotificationsContext().notifications;
}

/** The unread counts of `useNotifications()`'s map; null until the snapshot lands. */
export function useUnreadNotifications(): UnreadNotifications | null {
  return useNotificationsContext().unread;
}

/** Marks one notification read. The watch's `Modified` draws it read. */
export function useNotificationMarkRead(): NotificationMarkRead {
  return useSendsContext().markRead;
}

/** Marks every notification read. */
export function useNotificationMarkAllRead(): NotificationMarkAllRead {
  return useSendsContext().markAllRead;
}

/**
 * Marks read each unread notification that leads to `incidentID`, while the caller,
 * a drawn incident, is mounted.
 */
export function useMarkIncidentNotificationsRead(incidentID: string) {
  const notifications = useNotifications();
  const { markRead } = useNotificationMarkRead();
  // Each sent once while this incident is drawn: a refused one waits for a press.
  const sent = useRef({ incidentID, ids: new Set<string>() });
  useEffect(() => {
    if (sent.current.incidentID !== incidentID) sent.current = { incidentID, ids: new Set() };
    for (const n of notifications ?? []) {
      if (n.readAt !== null || incidentIDOf(n) !== incidentID || sent.current.ids.has(n.id)) continue;
      sent.current.ids.add(n.id);
      void markRead(n.id);
    }
  }, [notifications, incidentID, markRead]);
}

function useMarkReadState(): NotificationMarkRead {
  const [, send] = useMutation(NotificationMarkReadDocument);
  const sendMarkRead = useCallback((id: string) => send({ id }), [send]);
  const { pending, errors, run } = useKeyedSend(sendMarkRead);
  return useMemo(() => ({ marking: pending, errors, markRead: run }), [pending, errors, run]);
}

function useMarkAllReadState(): NotificationMarkAllRead {
  const [, send] = useMutation(NotificationMarkAllReadDocument);
  const { sending, error, run } = useSend<void>(useCallback(() => send({}), [send]));
  return useMemo(() => ({ sending, error, markAllRead: run }), [sending, error, run]);
}

const reduceSettings = stateWatchReducer(
  (next: NotificationSettingsStateWatchSubscription) => next.notificationSettingsStateWatch,
);

export type NotificationSettingsControl = {
  /** The settings as the sidecar holds them; undefined until the first frame. */
  settings: NotificationSettings | undefined;
  osEnabled: Send<boolean>;
  retentionDays: Send<number>;
};

/**
 * The notification settings, so every window shows what another wrote, and a send
 * per setting, each writing its own alone.
 */
export function useNotificationSettings(): NotificationSettingsControl {
  // Unshared: the Settings tab mounts late, and a late consumer of a shared stream
  // never gets its first frame.
  const { data } = useFoldedSubscription({ query: NotificationSettingsStateWatchDocument }, reduceSettings, {
    unshared: true,
  });
  const [, sendOSEnabled] = useMutation(NotificationOSEnabledSetDocument);
  const [, sendRetentionDays] = useMutation(NotificationRetentionDaysSetDocument);
  const osEnabled = useSend(useCallback((enabled: boolean) => sendOSEnabled({ enabled }), [sendOSEnabled]));
  const retentionDays = useSend(useCallback((days: number) => sendRetentionDays({ days }), [sendRetentionDays]));
  return { settings: data, osEnabled, retentionDays };
}
