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

// The inbox's detail pane: the selected notification's severity and incident, its
// title, whole body and facts, and Mark as read. Drawn, it marks the notification read.
import { Badge } from '@kubetail/ui/elements/badge';
import { Button } from '@kubetail/ui/elements/button';
import { cn } from '@kubetail/ui/lib/utils';
import { useEffect } from 'react';
import type { ReactNode } from 'react';

import { RelativeTime } from '@/components/primitives/relative-time';
import { VisibleText } from '@/components/primitives/visible-text';
import type { NotificationSeverity } from '@/gql/graphql';
import { humanMinutes } from '@/lib/human-duration';
import { incidentStateWord } from '@/lib/incidents';
import type { Incident } from '@/lib/incidents';
import {
  NOTIFICATION_CATEGORY_LABEL,
  NOTIFICATION_SEVERITY_DOT,
  NOTIFICATION_SEVERITY_LABEL,
} from '@/lib/notifications';
import type { Notification } from '@/lib/notifications';

const SEVERITY_VARIANT: Record<NotificationSeverity, 'destructive' | 'warning' | 'secondary'> = {
  Critical: 'destructive',
  Warning: 'warning',
  Info: 'secondary',
};

const STARTED_FORMAT: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'short' };

const lastSeenAgo = (ms: number) => `${humanMinutes(ms)} ago`;

export function NotificationDetails({
  notification,
  clusterName,
  incident,
  marking,
  error,
  onMarkRead,
  onOpenIncident,
}: {
  notification: Notification;
  // Its cluster's current name; undefined for none, or one the app does not know.
  clusterName: string | undefined;
  // Its incident; undefined for none or while the incidents load, null once they land without it.
  incident: Incident | null | undefined;
  marking: boolean;
  // Its last refused mark-read.
  error: string | undefined;
  onMarkRead: () => void;
  onOpenIncident: () => void;
}) {
  const unread = notification.readAt === null;
  useEffect(() => {
    if (unread) onMarkRead();
    // Once per drawing: a send's answer redraws the pane, and a refused one waits for a press.
    // oxlint-disable-next-line react/exhaustive-deps -- marking on each redraw would resend a refused mark
  }, [notification.id]);
  const { severity } = notification;
  return (
    // A URL, digest or resource name breaks anywhere rather than widen the pane.
    <div className="flex flex-col gap-3 wrap-anywhere">
      <div className="flex flex-wrap items-center gap-1.5">
        <Badge variant={SEVERITY_VARIANT[severity]}>
          <span aria-hidden className={cn('size-1.5 shrink-0 rounded-full', NOTIFICATION_SEVERITY_DOT[severity])} />
          {NOTIFICATION_SEVERITY_LABEL[severity]}
        </Badge>
        {/* The badge is the way from a notification to its incident. */}
        {incident && (
          <Badge
            variant="secondary"
            className="text-muted-foreground hover:text-foreground"
            render={
              <button
                type="button"
                aria-label={`Incident ${incidentStateWord(incident).toLowerCase()}`}
                title="Open in Incidents"
                onClick={onOpenIncident}
              />
            }
          >
            Incident {incidentStateWord(incident).toLowerCase()}
          </Badge>
        )}
      </div>
      <h3 className="text-lg font-medium text-popover-foreground">
        <VisibleText text={notification.title} />
      </h3>
      <p className="text-sm whitespace-pre-wrap text-popover-foreground">
        <VisibleText text={notification.body} trailing="lines" />
      </p>
      <dl className="grid grid-cols-[88px_1fr] gap-x-3 gap-y-1.5 pt-1 text-[13px]">
        {clusterName && (
          <Fact label="Cluster">
            <VisibleText text={clusterName} />
          </Fact>
        )}
        {incident && (
          <Fact label="Resource">
            <VisibleText text={incident.subjectLabel} />
          </Fact>
        )}
        <Fact label="Source">{NOTIFICATION_CATEGORY_LABEL[notification.category]}</Fact>
        <Fact label="Started">{new Date(notification.occurredAt).toLocaleString(undefined, STARTED_FORMAT)}</Fact>
        {incident?.lastSeenAt && (
          <Fact label="Last seen">
            <RelativeTime ms={Date.parse(incident.lastSeenAt)} format={lastSeenAgo} />
          </Fact>
        )}
      </dl>
      {incident === null && <p className="text-xs text-muted-foreground">Its incident is no longer kept.</p>}
      {unread && (
        <div className="flex gap-2 pt-2">
          <Button type="button" variant="ghost" size="sm" disabled={marking} onClick={onMarkRead}>
            Mark as read
          </Button>
        </div>
      )}
      {unread && error && (
        <p role="alert" className="text-xs text-destructive">
          <VisibleText text={error} />
        </p>
      )}
    </div>
  );
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 text-popover-foreground">{children}</dd>
    </>
  );
}
