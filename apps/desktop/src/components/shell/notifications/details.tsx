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

// A notification opened where it stands: everything it holds, unclipped, and Mark
// as read alone. Drawn, it marks the notification read.
import { Button } from '@kubetail/ui/elements/button';
import { useEffect } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import {
  NOTIFICATION_CATEGORY_LABEL,
  NOTIFICATION_EVENT_TYPE_LABEL,
  NOTIFICATION_SEVERITY_LABEL,
} from '@/lib/notifications';
import type { Notification } from '@/lib/notifications';

export function NotificationDetails({
  notification,
  incidentGone,
  marking,
  onMarkRead,
}: {
  notification: Notification;
  // Whether it leads to an incident the settled lists lack.
  incidentGone: boolean;
  marking: boolean;
  onMarkRead: () => void;
}) {
  const unread = notification.readAt === null;
  useEffect(() => {
    if (unread) onMarkRead();
    // Once per drawing: a send's answer redraws the row, and a refused one waits for a press.
    // oxlint-disable-next-line react/exhaustive-deps -- marking on each redraw would resend a refused mark
  }, [notification.id]);
  return (
    <section
      aria-label="Notification details"
      className="mx-2 mb-1 flex flex-col gap-2 rounded-md border px-3 py-2 text-sm"
    >
      <p className="text-xs text-muted-foreground">
        {NOTIFICATION_SEVERITY_LABEL[notification.severity]} · {NOTIFICATION_CATEGORY_LABEL[notification.category]} ·{' '}
        {NOTIFICATION_EVENT_TYPE_LABEL[notification.eventType]}
      </p>
      <p className="font-medium">
        <VisibleText text={notification.title} />
      </p>
      <p className="whitespace-pre-wrap">
        <VisibleText text={notification.body} trailing="lines" />
      </p>
      <p className="text-xs text-muted-foreground">{new Date(notification.createdAt).toLocaleString()}</p>
      {incidentGone && <p className="text-xs text-muted-foreground">Its incident is no longer kept.</p>}
      {unread && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="self-start"
          disabled={marking}
          onClick={onMarkRead}
        >
          Mark as read
        </Button>
      )}
    </section>
  );
}
