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

// The full inbox: every retained notification, or the unread alone. The filter is
// the view's own state and starts on All; opening the view marks nothing. An OS
// notification's press lands here with its details open, or none.
import { Button } from '@kubetail/ui/elements/button';
import { createRoute } from '@tanstack/react-router';
import { useEffect, useState } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import { NotificationList } from '@/components/shell/notifications';
import { useDialog } from '@/lib/dialog';
import {
  summaryLine,
  useNotificationMarkAllRead,
  useNotifications,
  usePressedNotificationDetails,
  useUnreadNotifications,
} from '@/lib/notifications';
import { Route as appRoute } from '@/routes/_app';

export const Route = createRoute({
  getParentRoute: () => appRoute,
  path: '/notifications',
  component: Notifications,
});

const FILTERS = ['All', 'Unread'] as const;
type Filter = (typeof FILTERS)[number];

function Notifications() {
  const { openDialog } = useDialog();
  const notifications = useNotifications();
  const unread = useUnreadNotifications();
  const { sending, error, markAllRead } = useNotificationMarkAllRead();
  const [filter, setFilter] = useState<Filter>('All');
  const { details, releaseDetails } = usePressedNotificationDetails();
  useEffect(() => releaseDetails, [releaseDetails]);

  return (
    <section aria-label="Notifications" className="flex min-h-0 flex-1 flex-col gap-3 p-4">
      <div className="flex flex-wrap items-center gap-3">
        <h1 className="text-lg font-medium">Notifications</h1>
        <p className="flex-1 text-sm text-muted-foreground">{unread && summaryLine(unread)}</p>
        <div role="group" aria-label="Show" className="flex gap-1">
          {FILTERS.map((f) => (
            <Button
              key={f}
              variant={filter === f ? 'secondary' : 'ghost'}
              size="sm"
              aria-pressed={filter === f}
              onClick={() => setFilter(f)}
            >
              {f}
            </Button>
          ))}
        </div>
        <Button variant="outline" size="sm" disabled={!unread?.total || sending} onClick={() => void markAllRead()}>
          Mark all as read
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-xs text-destructive">
          <VisibleText text={error} />
        </p>
      )}
      <div className="flex-1 overflow-auto">
        <NotificationList
          pressedDetails={details}
          notifications={notifications}
          unreadOnly={filter === 'Unread'}
          empty={filter === 'Unread' ? 'No unread notifications' : 'No notifications'}
          onOpenIncident={(incidentID) => openDialog('incidents', incidentID)}
        />
      </div>
    </section>
  );
}
