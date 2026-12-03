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

// The notifications, each a row that follows it when pressed: an incident's opens
// the Incidents dialog on it, which marks it read once its detail is drawn; one with
// no destination, or whose incident the settled lists lack, opens its details in
// place. A press waits for the incidents to land before it decides.
import { Button } from '@kubetail/ui/elements/button';
import { useEffect, useMemo, useRef, useState } from 'react';

import { incidentStateWord, useIncidents } from '@/lib/incidents';
import type { Incident } from '@/lib/incidents';
import { incidentIDOf, useNotificationMarkRead } from '@/lib/notifications';
import type { Notification } from '@/lib/notifications';

import { NotificationDetails } from './details';
import { NotificationRow } from './row';

// Each row ticks its own time, so a full inbox draws a page at a time.
export const PAGE_SIZE = 50;

export type NotificationListProps = {
  /** Null until the notifications land. */
  notifications: Notification[] | null;
  /** Draws the unread alone, and the row whose details are open, read or not. */
  unreadOnly?: boolean;
  /** What an empty list says. */
  empty: string;
  /** Opens the Incidents dialog on an incident. */
  onOpenIncident: (incidentID: string) => void;
};

export function NotificationList({ notifications, unreadOnly = false, empty, onOpenIncident }: NotificationListProps) {
  const incidents = useIncidents();
  const { marking, errors, markRead } = useNotificationMarkRead();
  const [detailsID, setDetailsID] = useState<string | null>(null);
  // A press on an incident's row made before the incidents landed.
  const [waitingID, setWaitingID] = useState<string | null>(null);
  // The incident a press decided to open, each press a new object, and the last one
  // opened, so a redraw with a new `onOpenIncident` opens nothing again.
  const [opening, setOpening] = useState<{ incidentID: string } | null>(null);
  const opened = useRef<typeof opening>(null);
  const [limit, setLimit] = useState(PAGE_SIZE);
  // A switch of filter starts it afresh: what the last one opened, waited on or
  // paged through does not carry over.
  const [filteredUnread, setFilteredUnread] = useState(unreadOnly);
  if (filteredUnread !== unreadOnly) {
    setFilteredUnread(unreadOnly);
    setDetailsID(null);
    setWaitingID(null);
    setLimit(PAGE_SIZE);
  }

  useEffect(() => {
    if (!opening || opened.current === opening) return;
    opened.current = opening;
    onOpenIncident(opening.incidentID);
  }, [opening, onOpenIncident]);

  const incidentsByID = useMemo(() => new Map(incidents?.map((i) => [i.id, i])), [incidents]);

  // Opens the dialog on the incident, or the details when the settled lists lack it.
  const decide = (notificationID: string, incidentID: string, settled: Incident[]) => {
    if (settled.some((i) => i.id === incidentID)) setOpening({ incidentID });
    else setDetailsID(notificationID);
  };

  // Decided in the render the incidents land in.
  if (waitingID !== null && incidents !== null) {
    setWaitingID(null);
    const waiting = notifications?.find((n) => n.id === waitingID);
    const incidentID = waiting && incidentIDOf(waiting);
    if (waiting && incidentID) decide(waiting.id, incidentID, incidents);
  }

  const follow = (notification: Notification) => {
    // A later press supersedes one still waiting.
    setWaitingID(null);
    if (detailsID === notification.id) {
      setDetailsID(null);
      return;
    }
    const incidentID = incidentIDOf(notification);
    if (incidentID === null) setDetailsID(notification.id);
    else if (incidents === null) setWaitingID(notification.id);
    else decide(notification.id, incidentID, incidents);
  };

  if (!notifications) return <p className="text-sm text-muted-foreground">Loading…</p>;
  // Opening details marks the row read; the filter keeps it until they close.
  const shown = unreadOnly ? notifications.filter((n) => n.readAt === null || n.id === detailsID) : notifications;
  if (shown.length === 0) return <p className="text-sm text-muted-foreground">{empty}</p>;
  // The open row is drawn past the page too, so a newer row never pushes it off.
  const page = shown.filter((n, i) => i < limit || n.id === detailsID);
  return (
    <>
      <ul aria-label="Notifications" className="flex flex-col gap-0.5">
        {page.map((notification) => {
          const incidentID = incidentIDOf(notification);
          // Undefined while the incidents load, null once they land without it.
          const incident =
            incidentID === null || incidents === null ? undefined : (incidentsByID.get(incidentID) ?? null);
          const expanded = detailsID === notification.id;
          const isMarking = marking.has(notification.id);
          const onMarkRead = () => void markRead(notification.id);
          return (
            <li key={notification.id} className="flex flex-col">
              <NotificationRow
                notification={notification}
                incidentState={incident ? incidentStateWord(incident) : undefined}
                expanded={expanded}
                waiting={waitingID === notification.id}
                marking={isMarking}
                // A failure stays only while the row is unread: another window may read it.
                error={notification.readAt === null ? errors.get(notification.id) : undefined}
                onPress={() => follow(notification)}
                onMarkRead={onMarkRead}
              />
              {expanded && (
                <NotificationDetails
                  notification={notification}
                  incidentGone={incident === null}
                  marking={isMarking}
                  onMarkRead={onMarkRead}
                />
              )}
            </li>
          );
        })}
      </ul>
      {shown.length > limit && (
        <Button variant="ghost" size="sm" onClick={() => setLimit(limit + PAGE_SIZE)}>
          Show more
        </Button>
      )}
    </>
  );
}
