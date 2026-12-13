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

// The notifications, each a row that follows it when pressed, as `followTarget` says:
// the Incidents dialog, which marks it read once its detail is drawn, or its details
// in place. A press waits for the incidents to land before it decides.
import { Button } from '@kubetail/ui/elements/button';
import { useEffect, useMemo, useRef, useState } from 'react';

import { incidentStateWord, useIncidents } from '@/lib/incidents';
import { followTarget, incidentIDOf, useNotificationMarkRead } from '@/lib/notifications';
import type { FollowTarget, Notification, PressedDetails } from '@/lib/notifications';

import { NotificationDetails } from './details';
import { NotificationRow } from './row';

// Each row ticks its own time, so a full inbox draws a page at a time.
export const PAGE_SIZE = 50;

export type NotificationListProps = {
  /** Null until the notifications land. */
  notifications: Notification[] | null;
  /** Draws the unread alone, and the row whose details are open, read or not. */
  unreadOnly?: boolean;
  /** Draws one cluster's alone, by id, and the row whose details are open; null for every cluster's. */
  clusterID?: string | null;
  /** Each cluster's current name, by id, drawn on its notifications' rows. */
  clusterNames?: ReadonlyMap<string, string>;
  /** What an empty list says. */
  empty: string;
  /** Opens the Incidents dialog on an incident. */
  onOpenIncident: (incidentID: string) => void;
  /** An OS notification press's details, opened as each new one arrives. */
  pressedDetails?: PressedDetails | null;
};

export function NotificationList({
  notifications,
  unreadOnly = false,
  clusterID = null,
  clusterNames,
  empty,
  onOpenIncident,
  pressedDetails = null,
}: NotificationListProps) {
  const incidents = useIncidents();
  const { marking, errors, markRead } = useNotificationMarkRead();
  const [detailsID, setDetailsID] = useState<string | null>(pressedDetails?.notificationID ?? null);
  // A press on an incident's row made before the incidents landed.
  const [waitingID, setWaitingID] = useState<string | null>(null);
  // What this render still waits on: a switch of filter or a new press drops it
  // before incidents landing in the same render can decide it.
  let waiting = waitingID;
  const [limit, setLimit] = useState(PAGE_SIZE);
  // A switch of filter starts it afresh: what the last one opened, waited on or
  // paged through does not carry over. It runs before a press, so a press that
  // arrives with it opens.
  const filter = { unreadOnly, clusterID };
  const [filtered, setFiltered] = useState(filter);
  if (filtered.unreadOnly !== unreadOnly || filtered.clusterID !== clusterID) {
    setFiltered(filter);
    setDetailsID(null);
    setWaitingID(null);
    waiting = null;
    setLimit(PAGE_SIZE);
  }
  const [seenPressedDetails, setSeenPressedDetails] = useState(pressedDetails);
  if (pressedDetails !== seenPressedDetails) {
    setSeenPressedDetails(pressedDetails);
    if (pressedDetails) {
      setDetailsID(pressedDetails.notificationID);
      setWaitingID(null);
      waiting = null;
    }
  }
  // Each press scrolls its row into view once drawn, the same row pressed again
  // included: the inbox opens at its top.
  const pressedRow = useRef<HTMLLIElement>(null);
  useEffect(() => {
    if (seenPressedDetails) pressedRow.current?.scrollIntoView({ block: 'start' });
  }, [seenPressedDetails]);
  // The incident a press decided to open, each press a new object, and the last one
  // opened, so a redraw with a new `onOpenIncident` opens nothing again.
  const [opening, setOpening] = useState<{ incidentID: string } | null>(null);
  const opened = useRef<typeof opening>(null);

  useEffect(() => {
    if (!opening || opened.current === opening) return;
    opened.current = opening;
    onOpenIncident(opening.incidentID);
  }, [opening, onOpenIncident]);

  const incidentsByID = useMemo(() => new Map(incidents?.map((i) => [i.id, i])), [incidents]);

  const openTarget = (target: FollowTarget) => {
    if (target.kind === 'incident') setOpening({ incidentID: target.incidentID });
    else setDetailsID(target.notificationID);
  };

  // Decided in the render the incidents land in.
  if (waiting !== null && incidents !== null) {
    setWaitingID(null);
    const waitingNotification = notifications?.find((n) => n.id === waiting);
    const target = waitingNotification && followTarget(waitingNotification, incidents);
    if (target) openTarget(target);
  }

  const follow = (notification: Notification) => {
    // A later press supersedes one still waiting.
    setWaitingID(null);
    if (detailsID === notification.id) {
      setDetailsID(null);
      return;
    }
    const target = followTarget(notification, incidents);
    if (target) openTarget(target);
    else setWaitingID(notification.id);
  };

  if (!notifications) return <p className="text-sm text-muted-foreground">Loading…</p>;
  // The open row passes either filter: opening its details marks it read, and an OS
  // press may name another cluster's. A switch of filter closes it.
  const shown = notifications.filter(
    (n) =>
      n.id === detailsID || ((!unreadOnly || n.readAt === null) && (clusterID === null || n.clusterID === clusterID)),
  );
  if (shown.length === 0) return <p className="text-sm text-muted-foreground">{empty}</p>;
  // The open row is drawn past the page too: a newer row may push it there, or an
  // OS press name an older one.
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
            <li
              key={notification.id}
              ref={notification.id === seenPressedDetails?.notificationID ? pressedRow : undefined}
              className="flex flex-col"
            >
              <NotificationRow
                notification={notification}
                clusterName={notification.clusterID === null ? undefined : clusterNames?.get(notification.clusterID)}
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
      {page.length < shown.length && (
        <Button variant="ghost" size="sm" onClick={() => setLimit(limit + PAGE_SIZE)}>
          Show more
        </Button>
      )}
    </>
  );
}
