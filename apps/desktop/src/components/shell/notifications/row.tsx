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

// A notification's row: its severity, title, body and time, its cluster's name,
// and its incident's state. An unread row is set in a heavier weight and says
// Unread, so read and unread differ by more than color.
import { Button } from '@kubetail/ui/elements/button';
import { cn } from '@kubetail/ui/lib/utils';

import { RelativeTime } from '@/components/primitives/relative-time';
import { VisibleText } from '@/components/primitives/visible-text';
import { LIST_ROW_CLASS } from '@/lib/control-style';
import { NOTIFICATION_SEVERITY_DOT, NOTIFICATION_SEVERITY_LABEL } from '@/lib/notifications';
import type { Notification } from '@/lib/notifications';

export function NotificationRow({
  notification,
  clusterName,
  incidentState,
  expanded,
  waiting,
  marking,
  error,
  onPress,
  onMarkRead,
}: {
  notification: Notification;
  // Its cluster's current name; undefined for none, or one the app does not know.
  clusterName: string | undefined;
  // Its incident's state; undefined for none, or one the lists lack or still load.
  incidentState: string | undefined;
  expanded: boolean;
  waiting: boolean;
  marking: boolean;
  error: string | undefined;
  onPress: () => void;
  onMarkRead: () => void;
}) {
  const unread = notification.readAt === null;
  return (
    <div className="flex flex-col">
      <div className="flex items-start gap-1">
        <button
          type="button"
          aria-expanded={expanded}
          aria-busy={waiting}
          onClick={onPress}
          className={cn(LIST_ROW_CLASS, 'min-w-0 flex-1 gap-0.5')}
        >
          <span className="flex items-center gap-2">
            <span
              aria-hidden
              className={cn('size-2 shrink-0 rounded-full', NOTIFICATION_SEVERITY_DOT[notification.severity])}
            />
            <span className="sr-only">{NOTIFICATION_SEVERITY_LABEL[notification.severity]}</span>
            <span className={cn('truncate', unread ? 'font-semibold' : 'text-muted-foreground')}>
              <VisibleText text={notification.title} />
            </span>
            {unread && <span className="ml-auto shrink-0 text-xs font-medium">Unread</span>}
          </span>
          <span className="truncate text-xs text-muted-foreground">
            <VisibleText text={notification.body} />
          </span>
          <span className="flex gap-2 text-xs text-muted-foreground">
            <RelativeTime ms={Date.parse(notification.createdAt)} />
            {clusterName && <VisibleText text={clusterName} />}
            {incidentState && <span>{incidentState}</span>}
            {waiting && <span>Opening…</span>}
          </span>
        </button>
        {unread && (
          <Button type="button" variant="ghost" size="sm" disabled={marking} onClick={onMarkRead}>
            Mark as read
          </Button>
        )}
      </div>
      {error && (
        <p role="alert" className="px-2 text-xs text-destructive">
          <VisibleText text={error} />
        </p>
      )}
    </div>
  );
}
