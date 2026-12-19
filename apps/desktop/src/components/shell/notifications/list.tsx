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

// The notifications as rows, a page at a time, and the inbox's selection. The list
// draws; what a press does is its caller's: the inbox selects, the popup follows.
import { Button } from '@kubetail/ui/elements/button';
import { useEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';

import { snapshotState } from '@/lib/graphql/use-folded-subscription';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import type { Notification, PressedDetails } from '@/lib/notifications';

import { NotificationRow } from './row';
import type { NotificationRowVariant } from './row';

// Each row ticks its own time, so a full inbox draws a page at a time.
export const PAGE_SIZE = 50;

/**
 * The notifications a list shows: those passing both filters, and the selected one
 * whatever they say, since drawing it marks it read and an OS press may name another
 * cluster's.
 */
export function shownNotifications(
  notifications: Notification[],
  unreadOnly: boolean,
  clusterID: string | null,
  selectedID: string | null,
): Notification[] {
  return notifications.filter(
    (n) =>
      n.id === selectedID || ((!unreadOnly || n.readAt === null) && (clusterID === null || n.clusterID === clusterID)),
  );
}

/**
 * The inbox's selected notification. A switch of filter clears it, and each new OS
 * press selects its notification. The switch is taken first, so a press that arrives
 * with one still selects.
 */
export function useInboxSelection(
  unreadOnly: boolean,
  clusterID: string | null,
  pressedDetails: PressedDetails | null,
): { selectedID: string | null; select: (id: string) => void } {
  const [selectedID, setSelectedID] = useState<string | null>(pressedDetails?.notificationID ?? null);
  const filter = { unreadOnly, clusterID };
  const [filtered, setFiltered] = useState(filter);
  if (filtered.unreadOnly !== unreadOnly || filtered.clusterID !== clusterID) {
    setFiltered(filter);
    setSelectedID(null);
  }
  const [seenPress, setSeenPress] = useState(pressedDetails);
  if (pressedDetails !== seenPress) {
    setSeenPress(pressedDetails);
    if (pressedDetails) setSelectedID(pressedDetails.notificationID);
  }
  return { selectedID, select: setSelectedID };
}

export type NotificationListProps = {
  /** Null until the notifications land. */
  notifications: Notification[] | null;
  /** The phase of the read behind `notifications`, which says a refused read from a slow one. */
  phase: SubscriptionPhase;
  variant: NotificationRowVariant;
  /** The list's scroller, which a switch of filter returns to its top. */
  className?: string;
  /** Draws the unread alone, and the selected row, read or not. */
  unreadOnly?: boolean;
  /** Draws one cluster's alone, by id, and the selected row; null for every cluster's. */
  clusterID?: string | null;
  /** Each cluster's current name, by id, drawn on its notifications' rows. */
  clusterNames?: ReadonlyMap<string, string>;
  selectedID?: string | null;
  /** The row whose press waits for the incidents. */
  busyID?: string | null;
  onPress: (notification: Notification) => void;
  /** An OS press: each new one scrolls its row into view. */
  scrollTo?: PressedDetails | null;
};

export function NotificationList({
  notifications,
  phase,
  variant,
  className,
  unreadOnly = false,
  clusterID = null,
  clusterNames,
  selectedID = null,
  busyID = null,
  onPress,
  scrollTo = null,
}: NotificationListProps) {
  const [limit, setLimit] = useState(PAGE_SIZE);
  // A switch of filter starts on the first page, at its top.
  const filter = { unreadOnly, clusterID };
  const [filtered, setFiltered] = useState(filter);
  const [filterSwitches, setFilterSwitches] = useState(0);
  if (filtered.unreadOnly !== unreadOnly || filtered.clusterID !== clusterID) {
    setFiltered(filter);
    setLimit(PAGE_SIZE);
    setFilterSwitches(filterSwitches + 1);
  }
  const scroller = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (filterSwitches > 0 && scroller.current) scroller.current.scrollTop = 0;
  }, [filterSwitches]);
  // Each press scrolls its row into view once drawn, the same row pressed again
  // included: the inbox opens at its top. It runs after the reset, so a press that
  // comes with a switch of filter wins.
  const pressedRow = useRef<HTMLLIElement>(null);
  useEffect(() => {
    if (scrollTo) pressedRow.current?.scrollIntoView({ block: 'start' });
  }, [scrollTo]);

  let body: ReactNode;
  const shown = notifications && shownNotifications(notifications, unreadOnly, clusterID, selectedID);
  if (!shown) {
    body = (
      <ListNote text={snapshotState(phase) === 'failed' ? 'The notifications could not be loaded.' : 'Loading…'} />
    );
  } else if (shown.length === 0) {
    body = <ListNote text={unreadOnly ? 'No unread notifications' : 'No notifications'} />;
  } else {
    // The selected row and the busy one are drawn past the page too: a newer row may push
    // either there, or an OS press name an older one. A busy row's press still follows.
    const page = shown.filter((n, i) => i < limit || n.id === selectedID || n.id === busyID);
    body = (
      <>
        <ul aria-label="Notifications" className="flex flex-col">
          {page.map((notification) => (
            <li key={notification.id} ref={notification.id === scrollTo?.notificationID ? pressedRow : undefined}>
              <NotificationRow
                notification={notification}
                clusterName={notification.clusterID === null ? undefined : clusterNames?.get(notification.clusterID)}
                variant={variant}
                selected={notification.id === selectedID}
                busy={notification.id === busyID}
                onPress={() => onPress(notification)}
              />
            </li>
          ))}
        </ul>
        {page.length < shown.length && (
          <Button variant="ghost" size="sm" className="m-2" onClick={() => setLimit(limit + PAGE_SIZE)}>
            Show more
          </Button>
        )}
      </>
    );
  }
  return (
    <div ref={scroller} className={className}>
      {body}
    </div>
  );
}

function ListNote({ text }: { text: string }) {
  return <p className="pt-4 pl-5 text-[13px] text-muted-foreground">{text}</p>;
}
