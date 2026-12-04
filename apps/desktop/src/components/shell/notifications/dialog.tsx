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

// The inbox: every retained notification, or the unread alone. The filter is the
// dialog's own state and starts on All; opening the dialog marks nothing.
// An OS notification's press opens it with its details open, or none.
import { Button } from '@kubetail/ui/elements/button';
import { X } from 'lucide-react';
import { useEffect, useState } from 'react';

import { DialogClose, DialogTitle, PanelDialog } from '@/components/primitives/dialog';
import { VisibleText } from '@/components/primitives/visible-text';
import { type AppDialogProps, useDialog } from '@/lib/dialog';
import {
  summaryLine,
  useNotificationMarkAllRead,
  useNotifications,
  usePressedNotificationDetails,
  useUnreadNotifications,
} from '@/lib/notifications';

import { NotificationList } from './list';

const FILTERS = ['All', 'Unread'] as const;
type Filter = (typeof FILTERS)[number];

export function NotificationsDialog({ open, onOpenChange }: AppDialogProps) {
  const { openDialog } = useDialog();
  const notifications = useNotifications();
  const unread = useUnreadNotifications();
  const { sending, error, markAllRead } = useNotificationMarkAllRead();
  const [filter, setFilter] = useState<Filter>('All');
  const { details, releaseDetails } = usePressedNotificationDetails();
  useEffect(() => releaseDetails, [releaseDetails]);

  return (
    <PanelDialog
      open={open}
      onOpenChange={onOpenChange}
      className="h-160 w-180 flex-col bg-popover shadow-2xl sm:max-w-[calc(100%-2rem)]"
    >
      <div className="flex flex-wrap items-center gap-3 border-b py-3 pr-4 pl-6">
        <DialogTitle className="text-base font-medium text-popover-foreground">Notifications</DialogTitle>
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
        <DialogClose aria-label="Close" render={<Button variant="ghost" size="icon" className="size-7 rounded-md" />}>
          <X className="size-4" />
        </DialogClose>
      </div>
      {error && (
        <p role="alert" className="px-6 pt-3 text-xs text-destructive">
          <VisibleText text={error} />
        </p>
      )}
      <div className="min-h-0 flex-1 overflow-y-auto px-6 py-4">
        <NotificationList
          pressedDetails={details}
          notifications={notifications}
          unreadOnly={filter === 'Unread'}
          empty={filter === 'Unread' ? 'No unread notifications' : 'No notifications'}
          onOpenIncident={(incidentID) => openDialog('incidents', incidentID)}
        />
      </div>
    </PanelDialog>
  );
}
