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

// The bell at the app bar's right end, beside Settings: a dot in the loudest unread
// severity, and the popup of every retained notification. Its label and tooltip are
// the unread summary, so color is never the only signal. Opening or closing the
// popup marks nothing.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { cn } from '@kubetail/ui/lib/utils';
import { useNavigate } from '@tanstack/react-router';
import { Bell } from 'lucide-react';
import { useState } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import { NotificationList } from '@/components/shell/notifications';
import { useDialog } from '@/lib/dialog';
import { useIncidents } from '@/lib/incidents';
import {
  loudestUnread,
  NOTIFICATION_SEVERITY_DOT,
  summaryLine,
  useNotificationMarkAllRead,
  useNotifications,
  useOSNotificationPress,
  useUnreadNotifications,
} from '@/lib/notifications';

import { AppBarButton } from './button';

export function NotificationButton() {
  const { openDialog } = useDialog();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  // An OS notification's press closes the popup: it lands in the dialog or the inbox.
  const press = useOSNotificationPress();
  const [seenPress, setSeenPress] = useState(press);
  if (press !== seenPress) {
    setSeenPress(press);
    setOpen(false);
  }
  const notifications = useNotifications();
  const unread = useUnreadNotifications();
  const incidents = useIncidents();
  const { sending, error, markAllRead } = useNotificationMarkAllRead();

  // Nothing is known before the Bookmark: no dot, and no summary.
  const summary = unread ? summaryLine(unread) : 'Notifications';
  const loudest = unread && loudestUnread(unread);
  const openCount = incidents?.filter((i) => i.open).length;

  // On an incident, or on none from the foot.
  const openIncidents = (incidentID?: string) => {
    setOpen(false);
    openDialog('incidents', incidentID);
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger render={<AppBarButton className="relative" title={summary} />} aria-label={summary}>
        <Bell aria-hidden />
        {loudest && (
          <span
            aria-hidden
            className={cn('absolute top-1 right-1 size-2 rounded-full', NOTIFICATION_SEVERITY_DOT[loudest])}
          />
        )}
      </PopoverTrigger>
      <PopoverContent
        align="end"
        sideOffset={8}
        aria-label="Notifications"
        className="flex max-h-(--available-height) w-96 flex-col gap-2"
      >
        <div className="flex items-center gap-2">
          <p className="flex-1 text-sm font-medium">{unread ? summary : 'Loading…'}</p>
          <Button variant="ghost" size="sm" disabled={!unread?.total || sending} onClick={() => void markAllRead()}>
            Mark all as read
          </Button>
        </div>
        {error && (
          <p role="alert" className="text-xs text-destructive">
            <VisibleText text={error} />
          </p>
        )}
        {/* Scrolls on its own, so the foot stays in a short window. */}
        <div className="-mx-2 flex max-h-96 min-h-0 flex-col overflow-y-auto px-2">
          <NotificationList notifications={notifications} empty="No notifications" onOpenIncident={openIncidents} />
        </div>
        <div className="flex justify-between border-t pt-2">
          <Button variant="ghost" size="sm" onClick={() => openIncidents()}>
            {openIncidentsLabel(openCount)}
          </Button>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => {
              setOpen(false);
              void navigate({ to: '/notifications' });
            }}
          >
            Open inbox
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}

function openIncidentsLabel(count: number | undefined): string {
  if (count === undefined) return 'Incidents';
  if (count === 0) return 'No open incidents';
  return count === 1 ? '1 open incident' : `${count} open incidents`;
}
