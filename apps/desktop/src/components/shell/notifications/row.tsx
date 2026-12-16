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

// A notification's row: its severity, title, body, cluster's name and age. The inbox's
// marks the selected row and dots an unread one; the popup's fills an unread one and
// sets its age on the title line. An unread row is set in a heavier weight and says
// Unread to a screen reader, so read and unread differ by more than color.
import { cn } from '@kubetail/ui/lib/utils';

import { RelativeTime } from '@/components/primitives/relative-time';
import { VisibleText } from '@/components/primitives/visible-text';
import { humanMinutes } from '@/lib/human-duration';
import { NOTIFICATION_SEVERITY_DOT, NOTIFICATION_SEVERITY_LABEL } from '@/lib/notifications';
import type { Notification } from '@/lib/notifications';

export type NotificationRowVariant = 'inbox' | 'popup';

const ROW_CLASS =
  'flex w-full items-start gap-2.5 border-b border-input py-2.5 text-left outline-none hover:bg-accent/50 focus-visible:ring-[3px] focus-visible:ring-ring/50';

export function NotificationRow({
  notification,
  clusterName,
  variant,
  selected = false,
  busy = false,
  onPress,
}: {
  notification: Notification;
  // Its cluster's current name; undefined for none, or one the app does not know.
  clusterName: string | undefined;
  variant: NotificationRowVariant;
  // The inbox's row drawn in the detail pane.
  selected?: boolean;
  // A press waiting for the incidents before it decides.
  busy?: boolean;
  onPress: () => void;
}) {
  const unread = notification.readAt === null;
  const inbox = variant === 'inbox';
  const age = <RelativeTime ms={Date.parse(notification.createdAt)} format={humanMinutes} />;
  return (
    <button
      type="button"
      aria-current={selected ? 'true' : undefined}
      aria-busy={busy}
      onClick={onPress}
      className={cn(ROW_CLASS, inbox ? 'pr-4 pl-5' : 'px-4', (inbox ? selected : unread) && 'bg-secondary')}
    >
      <span
        aria-hidden
        className={cn('mt-1.25 size-2 shrink-0 rounded-full', NOTIFICATION_SEVERITY_DOT[notification.severity])}
      />
      <span className="sr-only">{NOTIFICATION_SEVERITY_LABEL[notification.severity]}</span>
      <span className="flex min-w-0 flex-1 flex-col gap-px">
        <span className="flex items-center gap-2">
          <span
            className={cn(
              'min-w-0 flex-1 truncate text-[13px]',
              unread ? 'font-medium text-popover-foreground' : 'text-muted-foreground',
            )}
          >
            <VisibleText text={notification.title} />
          </span>
          {unread && <span className="sr-only">Unread</span>}
          {inbox && unread && <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-info" />}
          {!inbox && <span className="shrink-0 text-[11px] text-muted-foreground">{age}</span>}
        </span>
        <span className="truncate text-xs text-muted-foreground">
          <VisibleText text={notification.body} />
        </span>
        {(inbox || clusterName) && (
          <span className="truncate text-[11px] text-muted-foreground">
            {clusterName && <VisibleText text={clusterName} />}
            {inbox && clusterName && ' · '}
            {inbox && age}
          </span>
        )}
      </span>
    </button>
  );
}
