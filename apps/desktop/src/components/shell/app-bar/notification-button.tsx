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
// severity, and the popup of every retained notification, or the unread alone. Its
// label and tooltip are the unread summary, so color is never the only signal.
// Opening or closing the popup marks nothing. A row's press follows `followTarget`:
// the Incidents dialog, or its details in the inbox.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { Tooltip, TooltipContent, TooltipTrigger } from '@kubetail/ui/elements/tooltip';
import { cn } from '@kubetail/ui/lib/utils';
import { Bell, CheckCheck, Settings } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import { useCallback, useMemo, useRef, useState } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import {
  NotificationList,
  shownNotifications,
  UnreadToggles,
  useFollowNotification,
} from '@/components/shell/notifications';
import { displayName, useClusters } from '@/lib/clusters';
import { useDialog } from '@/lib/dialog';
import { useLastSettled } from '@/lib/graphql/use-last-settled';
import {
  loudestUnread,
  NOTIFICATION_SEVERITY_DOT,
  summaryLine,
  useNotificationMarkAllRead,
  useNotifications,
  useOpenNotificationDetails,
  useOSNotificationPress,
  useUnreadNotifications,
} from '@/lib/notifications';
import type { FollowTarget } from '@/lib/notifications';

import { AppBarButton } from './button';

export function NotificationButton() {
  const [open, setOpen] = useState(false);
  // An OS notification's press closes the popup: it lands in the dialog or the inbox.
  const press = useOSNotificationPress();
  const [seenPress, setSeenPress] = useState(press);
  if (press !== seenPress) {
    setSeenPress(press);
    setOpen(false);
  }
  const unread = useUnreadNotifications();

  // Nothing is known before the Bookmark: no dot, and no summary.
  const summary = unread ? summaryLine(unread) : 'Notifications';
  const loudest = unread && loudestUnread(unread);
  // Opening focuses the popup itself: its first control's tooltip would open on focus and
  // take the first Escape.
  const popup = useRef<HTMLDivElement>(null);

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
        ref={popup}
        initialFocus={popup}
        align="end"
        sideOffset={8}
        aria-label="Notifications"
        className="flex max-h-(--available-height) w-95 flex-col gap-0 rounded-[10px] border-0 bg-popover p-0 shadow-2xl ring-1 ring-foreground/10"
      >
        <NotificationPopup open={open} onClose={() => setOpen(false)} />
      </PopoverContent>
    </Popover>
  );
}

// Mounted while the popup is open and through its exit, so each opening starts on All
// with no press waiting.
function NotificationPopup({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { openDialog } = useDialog();
  const openDetails = useOpenNotificationDetails();
  const notifications = useNotifications();
  const unread = useUnreadNotifications();
  const { sending, error, markAllRead } = useNotificationMarkAllRead();
  const [unreadOnly, setUnreadOnly] = useState(false);
  const { clusters } = useClusters();
  const settledClusters = useLastSettled(clusters, clusters !== null);
  const clusterNames = useMemo(() => new Map(settledClusters?.map((c) => [c.id, displayName(c)])), [settledClusters]);

  const onFollow = useCallback(
    (target: FollowTarget) => {
      onClose();
      if (target.kind === 'incident') openDialog('incidents', target.incidentID);
      else openDetails(target.notificationID);
    },
    [onClose, openDialog, openDetails],
  );
  // A press waits on the rows the popup shows, and only while it is open.
  const shown = notifications && shownNotifications(notifications, unreadOnly, null, null);
  const { waitingID, follow } = useFollowNotification(shown, onFollow, open);

  return (
    <>
      <div className="flex items-center gap-1 pt-2.5 pr-2 pb-1.5 pl-4">
        <p className="text-sm font-medium text-popover-foreground">Notifications</p>
        <div className="flex-1" />
        <IconAction
          label="Mark all as read"
          icon={CheckCheck}
          disabled={!unread?.total || sending}
          onClick={() => void markAllRead()}
        />
        <IconAction
          label="Notification settings"
          icon={Settings}
          onClick={() => {
            onClose();
            openDialog('settings', 'Notifications');
          }}
        />
      </div>
      <UnreadToggles
        unreadOnly={unreadOnly}
        onChange={setUnreadOnly}
        unreadLabel={unread?.total ? `Unread · ${unread.total}` : undefined}
        className="border-b border-input px-3 pb-2"
      />
      {error && (
        <p role="alert" className="border-b border-input px-4 py-2 text-xs text-destructive">
          <VisibleText text={error} />
        </p>
      )}
      {/* Scrolls on its own, so the foot stays in a short window. */}
      <NotificationList
        variant="popup"
        className="flex max-h-96 min-h-0 flex-col overflow-y-auto"
        notifications={notifications}
        unreadOnly={unreadOnly}
        clusterNames={clusterNames}
        busyID={waitingID}
        onPress={follow}
      />
      <button
        type="button"
        className="w-full rounded-b-[10px] border-t border-input py-2.5 text-center text-xs font-medium text-popover-foreground outline-none hover:bg-accent/50 focus-visible:ring-[3px] focus-visible:ring-ring/50"
        onClick={() => {
          onClose();
          openDialog('notifications');
        }}
      >
        View all notifications
      </button>
    </>
  );
}

function IconAction({
  label,
  icon: Icon,
  disabled,
  onClick,
}: {
  label: string;
  icon: LucideIcon;
  disabled?: boolean;
  onClick: () => void;
}) {
  return (
    // Held by aria-disabled, not disabled: a disabled button takes no hover or focus,
    // so its tooltip, the icon's one visible label, would never show.
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={label}
            aria-disabled={disabled || undefined}
            className="aria-disabled:opacity-50 aria-disabled:hover:bg-transparent"
            onClick={disabled ? undefined : onClick}
          />
        }
      >
        <Icon className="size-4" aria-hidden />
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}
