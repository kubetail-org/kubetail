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

// The inbox: every retained notification, or the unread alone, of every cluster or
// one. The filters are the dialog's own state and start on All and every cluster;
// opening the dialog marks nothing. A cluster is picked by its id and named by its
// current name, so a rename keeps what the filter shows, and the unread summary counts
// its alone. The clusters are held through a reconnect, so only a cluster gone from a
// settled list drops the pick.
// An OS notification's press opens it with its details open, or none. Mark all as
// read marks every cluster's, so it shows under every cluster alone.
import { Button } from '@kubetail/ui/elements/button';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@kubetail/ui/elements/select';
import { X } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';

import { DialogClose, DialogTitle, PanelDialog } from '@/components/primitives/dialog';
import { VisibleText } from '@/components/primitives/visible-text';
import { EVERY } from '@/lib/cluster-scope';
import { displayName, useClusters } from '@/lib/clusters';
import { type AppDialogProps, useDialog } from '@/lib/dialog';
import { useLastSettled } from '@/lib/graphql/use-last-settled';
import {
  countUnread,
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
  const allUnread = useUnreadNotifications();
  const { sending, error, markAllRead } = useNotificationMarkAllRead();
  const [filter, setFilter] = useState<Filter>('All');
  const [picked, setPicked] = useState(EVERY);
  const { clusters } = useClusters();
  const settledClusters = useLastSettled(clusters, clusters !== null);
  const clusterNames = useMemo(() => new Map(settledClusters?.map((c) => [c.id, displayName(c)])), [settledClusters]);
  // A picked cluster that is gone filters nothing.
  const cluster = clusterNames.has(picked) ? picked : EVERY;
  const unread = useMemo(
    () =>
      cluster === EVERY || !notifications
        ? allUnread
        : countUnread(notifications.filter((n) => n.clusterID === cluster)),
    [cluster, notifications, allUnread],
  );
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
        <Select value={cluster} onValueChange={(next) => setPicked(next as string)}>
          <SelectTrigger size="sm" aria-label="Cluster" className="w-44">
            <SelectValue>
              <VisibleText text={clusterNames.get(cluster) ?? 'All clusters'} />
            </SelectValue>
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            <SelectItem value={EVERY}>All clusters</SelectItem>
            {[...clusterNames].map(([id, name]) => (
              <SelectItem key={id} value={id}>
                <VisibleText text={name} />
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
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
        {cluster === EVERY && (
          <Button variant="outline" size="sm" disabled={!unread?.total || sending} onClick={() => void markAllRead()}>
            Mark all as read
          </Button>
        )}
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
          clusterID={cluster === EVERY ? null : cluster}
          clusterNames={clusterNames}
          empty={filter === 'Unread' ? 'No unread notifications' : 'No notifications'}
          onOpenIncident={(incidentID) => openDialog('incidents', incidentID)}
        />
      </div>
    </PanelDialog>
  );
}
