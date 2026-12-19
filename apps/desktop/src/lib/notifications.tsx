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
// notification leads to. The provider also takes each press of an OS notification
// the host holds for this window, and follows it as a row's press does.
import { invoke } from '@tauri-apps/api/core';
import { getCurrentWebviewWindow } from '@tauri-apps/api/webviewWindow';
import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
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
import { useDialogHost } from '@/lib/dialog';
import { reportHostError } from '@/lib/error-bus';
import { collectionWatchReducer, isAbsent } from '@/lib/graphql/collection-watch';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import { useKeyedSend } from '@/lib/graphql/use-keyed-send';
import { useMutationShowingOwnError } from '@/lib/graphql/use-mutation-showing-own-error';
import { type Send, useSend } from '@/lib/graphql/use-send';
import { incidentOf, useIncidents } from '@/lib/incidents';
import type { IncidentsRead } from '@/lib/incidents';

const NotificationCollectionWatchDocument = graphql(`
  subscription NotificationCollectionWatch {
    notificationCollectionWatch {
      type
      id
      notification {
        id
        category
        eventType
        severity
        title
        body
        clusterID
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

// A severity's dot: critical and warning in the health tones' colours, info in the
// theme's info colour, which no health tone draws.
export const NOTIFICATION_SEVERITY_DOT: Record<NotificationSeverity, string> = {
  Critical: TONE.error.dot,
  Warning: TONE.attention.dot,
  Info: 'bg-info',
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

/** The unread summary, as the bell's label says it: `4 unread · 1 critical · 3 info`. */
export function summaryLine(unread: UnreadNotifications): string {
  if (unread.total === 0) return 'No unread notifications';
  const parts = [`${unread.total} unread`];
  for (const severity of SEVERITIES_LOUDEST_FIRST) {
    const key = SEVERITY_KEY[severity];
    if (unread[key] > 0) parts.push(`${unread[key]} ${key}`);
  }
  return parts.join(' · ');
}

/** The unread count alone, as the inbox's header says it: `4 unread`. */
export function unreadLine(unread: UnreadNotifications): string {
  return unread.total === 0 ? 'No unread notifications' : `${unread.total} unread`;
}

/** The unread among `notifications`, in all and by severity. */
export function countUnread(notifications: Notification[]): UnreadNotifications {
  const unread = { total: 0, critical: 0, warning: 0, info: 0 };
  for (const n of notifications) {
    if (n.readAt !== null) continue;
    unread.total++;
    unread[SEVERITY_KEY[n.severity]]++;
  }
  return unread;
}

/** The loudest severity among the unread, or null with none. */
export function loudestUnread(unread: UnreadNotifications): NotificationSeverity | null {
  return SEVERITIES_LOUDEST_FIRST.find((severity) => unread[SEVERITY_KEY[severity]] > 0) ?? null;
}

// Newest first, by `createdAt` then `id`, as Local-Server orders them.
function compareNewestFirst(a: Notification, b: Notification): number {
  const byTime = Date.parse(b.createdAt) - Date.parse(a.createdAt);
  if (byTime !== 0 || a.id === b.id) return byTime;
  // Ids by code unit, as SQLite compares them, never by locale.
  return a.id < b.id ? 1 : -1;
}

const reduceNotifications = collectionWatchReducer(
  ({ notificationCollectionWatch: { type, id, notification } }: NotificationCollectionWatchSubscription) => ({
    type,
    id,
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
  phase: SubscriptionPhase;
};
const NotificationsContext = createContext<NotificationsContextValue | null>(null);

// Apart from the reads, so a press redraws none of their consumers.
type SendsContextValue = { markRead: NotificationMarkRead; markAllRead: NotificationMarkAllRead };
const SendsContext = createContext<SendsContextValue | null>(null);

/** Where following a notification goes. */
export type FollowTarget = { kind: 'incident'; incidentID: string } | { kind: 'details'; notificationID: string };

/**
 * Where a notification leads: the Incidents dialog on an incident the lists hold, else
 * its details. Null while the lists cannot say its incident is gone: a press waits for
 * them, and never opens the details of an incident still loading.
 */
export function followTarget(
  notification: Notification,
  incidents: Pick<IncidentsRead, 'incidents' | 'absent'>,
): FollowTarget | null {
  const details = { kind: 'details', notificationID: notification.id } as const;
  const incidentID = incidentIDOf(notification);
  if (incidentID === null) return details;
  const incident = incidentOf(incidents, incidentID);
  if (incident === undefined) return null;
  return incident ? { kind: 'incident', incidentID } : details;
}

// The event that tells this window an OS notification's press waits for it. It carries
// nothing: the press is taken with `os_notification_press_take`.
const PRESS_WAITING_EVENT = 'os-notification-press-waiting';

// An OS notification's press, as the host holds it for this window: the notification it
// names, or none for a summary or one the host cannot name.
type Press = { notificationID: string | null };

/** Where an OS notification's press went, a new object for each press. */
export type PressOutcome = FollowTarget | { kind: 'inbox' };

/** The details a press opened in the inbox. */
export type PressedDetails = Extract<PressOutcome, { kind: 'details' }>;

// Where a press goes, or null while the lists it needs load. A notification the list
// is known to lack (`absent`) opens the inbox: an OS notification can outlive its row.
function decidePress(
  press: Press,
  notifications: Notification[] | null,
  absent: (id: string) => boolean,
  incidents: Pick<IncidentsRead, 'incidents' | 'absent'>,
): PressOutcome | null {
  const id = press.notificationID;
  if (id === null) return { kind: 'inbox' };
  const notification = notifications?.find((n) => n.id === id);
  if (notification) return followTarget(notification, incidents);
  return absent(id) ? { kind: 'inbox' } : null;
}

// Hands `onPress` each press the host holds for this window: one made before this page
// could listen, taken as it mounts, and each it is told of after.
function useOSNotificationPresses(onPress: (press: Press) => void) {
  useEffect(() => {
    let active = true;
    let unlisten: (() => void) | undefined;
    const take = () =>
      invoke<Press | null>('os_notification_press_take')
        .then((press) => {
          if (active && press) onPress(press);
        })
        .catch(reportHostError);
    // The first take waits for the listener, so a press made between the two is
    // told. Async, so a webview with no host rejects rather than throws.
    (async () => getCurrentWebviewWindow().listen(PRESS_WAITING_EVENT, () => void take()))()
      .then((fn) => {
        if (!active) return fn();
        unlisten = fn;
        return take();
      })
      .catch(reportHostError);
    return () => {
      active = false;
      unlisten?.();
    };
  }, [onPress]);
}

type PressContextValue = {
  // The last press's outcome, once decided.
  outcome: PressOutcome | null;
  // The details the inbox opens, a new object for each press, until the inbox unmounts.
  details: PressedDetails | null;
  releaseDetails: () => void;
  // Opens the inbox on a notification's details, as a press does.
  openDetails: (notificationID: string) => void;
};
const PressContext = createContext<PressContextValue | null>(null);

// Takes each OS notification press and follows it once the lists it needs land: the
// Incidents dialog, whose detail marks the notification read, or the inbox, holding
// its details open or none. The popup's row opens its details in the inbox the same way.
function usePressState(notifications: Notification[] | null, absent: (id: string) => boolean): PressContextValue {
  const [press, setPress] = useState<Press | null>(null);
  const [decided, setDecided] = useState<{ press: Press; outcome: PressOutcome } | null>(null);
  const [details, setDetails] = useState<PressedDetails | null>(null);
  useOSNotificationPresses(setPress);
  const incidents = useIncidents();

  // Decided in the render the lists it needs land in.
  if (press && decided?.press !== press) {
    const outcome = decidePress(press, notifications, absent, incidents);
    if (outcome) {
      setDecided({ press, outcome });
      setDetails(outcome.kind === 'details' ? outcome : null);
    }
  }

  const dialogHost = useDialogHost();
  const outcome = decided?.outcome ?? null;
  const followed = useRef<PressOutcome | null>(null);
  useEffect(() => {
    if (!outcome || followed.current === outcome) return;
    followed.current = outcome;
    if (outcome.kind === 'incident') dialogHost?.openDialog('incidents', outcome.incidentID);
    else dialogHost?.openDialog('notifications');
  }, [outcome, dialogHost]);

  const releaseDetails = useCallback(() => setDetails(null), []);
  const openDetails = useCallback(
    (notificationID: string) => {
      setDetails({ kind: 'details', notificationID });
      dialogHost?.openDialog('notifications');
    },
    [dialogHost],
  );
  return useMemo(
    () => ({ outcome, details, releaseDetails, openDetails }),
    [outcome, details, releaseDetails, openDetails],
  );
}

function usePressContext(): PressContextValue {
  const ctx = useContext(PressContext);
  if (!ctx) throw new Error('notification hooks must be used inside <NotificationsProvider>');
  return ctx;
}

/** Where the last OS notification press went; a new value for each press. */
export function useOSNotificationPress(): PressOutcome | null {
  return usePressContext().outcome;
}

/**
 * The details a press asked the inbox to open, and the call that lets them go once the
 * inbox unmounts, so a later visit opens none.
 */
export function usePressedNotificationDetails(): Pick<PressContextValue, 'details' | 'releaseDetails'> {
  const { details, releaseDetails } = usePressContext();
  return { details, releaseDetails };
}

/** Opens the inbox with a notification's details, as the popup's row does. */
export function useOpenNotificationDetails(): (notificationID: string) => void {
  return usePressContext().openDetails;
}

export function NotificationsProvider({ children }: { children: React.ReactNode }) {
  const { data, phase } = useFoldedSubscription({ query: NotificationCollectionWatchDocument }, reduceNotifications);
  const items = data?.snapshotComplete ? data.items : undefined;

  const value = useMemo(() => {
    if (!items) return { notifications: null, unread: null, phase };
    const notifications = [...items.values()].toSorted(compareNewestFirst);
    return { notifications, unread: countUnread(notifications), phase };
  }, [items, phase]);

  // Held here, not in the row or popup that sends them, so a send in flight and its
  // refusal outlive what drew them.
  const markRead = useMarkReadState();
  const markAllRead = useMarkAllReadState();
  const sends = useMemo(() => ({ markRead, markAllRead }), [markRead, markAllRead]);
  const press = usePressState(value.notifications, (id) => isAbsent(data, phase, id));
  return (
    <NotificationsContext.Provider value={value}>
      <SendsContext.Provider value={sends}>
        <PressContext.Provider value={press}>{children}</PressContext.Provider>
      </SendsContext.Provider>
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

/** The phase of the read behind `useNotifications()`, which says a refused read from a slow one. */
export function useNotificationsPhase(): SubscriptionPhase {
  return useNotificationsContext().phase;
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
  const [, send] = useMutationShowingOwnError(NotificationMarkAllReadDocument);
  const { sending, error, run } = useSend<void>(useCallback(() => send({}), [send]));
  return useMemo(() => ({ sending, error, markAllRead: run }), [sending, error, run]);
}

const reduceSettings = stateWatchReducer(
  (next: NotificationSettingsStateWatchSubscription) => next.notificationSettingsStateWatch,
);

export type NotificationSettingsControl = {
  /**
   * The settings as Local-Server holds them, held through a replay; undefined until the
   * first frame, and once Local-Server refuses a replay.
   */
  settings: NotificationSettings | undefined;
  /** Whether `settings` is current: a value held through a replay may miss a write since. */
  live: boolean;
  /** Tells a watch still loading from one refused before its first frame. */
  phase: SubscriptionPhase;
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
  const { data, phase } = useFoldedSubscription({ query: NotificationSettingsStateWatchDocument }, reduceSettings, {
    unshared: true,
  });
  const [, sendOSEnabled] = useMutationShowingOwnError(NotificationOSEnabledSetDocument);
  const [, sendRetentionDays] = useMutationShowingOwnError(NotificationRetentionDaysSetDocument);
  const osEnabled = useSend(useCallback((enabled: boolean) => sendOSEnabled({ enabled }), [sendOSEnabled]));
  const retentionDays = useSend(useCallback((days: number) => sendRetentionDays({ days }), [sendRetentionDays]));
  return { settings: data, live: phase === 'live', phase, osEnabled, retentionDays };
}
