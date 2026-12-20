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
// title, whole body and facts, Investigate in chat and Mark as read. Drawn, it marks the
// notification read. A held Investigate in chat says why in a tooltip and in text
// under it. It is held by aria-disabled, not disabled: a disabled button takes no hover
// or focus, so its tooltip would never show.
import { Badge } from '@kubetail/ui/elements/badge';
import { Button } from '@kubetail/ui/elements/button';
import { Tooltip, TooltipContent, TooltipTrigger } from '@kubetail/ui/elements/tooltip';
import { cn } from '@kubetail/ui/lib/utils';
import { useEffect, useId } from 'react';
import type { ReactNode } from 'react';

import { AbsoluteTime } from '@/components/primitives/absolute-time';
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
import { useTimestampStyle } from '@/lib/timestamp-settings';

const SEVERITY_VARIANT: Record<NotificationSeverity, 'destructive' | 'warning' | 'secondary'> = {
  Critical: 'destructive',
  Warning: 'warning',
  Info: 'secondary',
};

const lastSeenAgo = (ms: number) => `${humanMinutes(ms)} ago`;

export function NotificationDetails({
  notification,
  clusterName,
  incident,
  incidentLoading,
  marking,
  error,
  onMarkRead,
  onOpenIncident,
  investigateHold,
  onInvestigate,
}: {
  notification: Notification;
  // Its cluster's current name; undefined for none, or one the app does not know.
  clusterName: string | undefined;
  // Its incident; undefined for none or while the incidents load, null once they land without it.
  incident: Incident | null | undefined;
  // It has an incident that has not loaded.
  incidentLoading: boolean;
  marking: boolean;
  // Its last refused mark-read.
  error: string | undefined;
  onMarkRead: () => void;
  onOpenIncident: () => void;
  // Why Investigate in chat waits; null when it can start a chat on its cluster.
  investigateHold: string | null;
  onInvestigate: () => void;
}) {
  const timestampStyle = useTimestampStyle();
  const unread = notification.readAt === null;
  useEffect(() => {
    if (unread) onMarkRead();
    // Once per drawing: a send's answer redraws the pane, and a refused one waits for a press.
    // oxlint-disable-next-line react/exhaustive-deps -- marking on each redraw would resend a refused mark
  }, [notification.id]);
  const { severity } = notification;
  const holdID = useId();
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
        <Fact label="Started">
          <AbsoluteTime timestamp={notification.occurredAt} style={timestampStyle} />
        </Fact>
        {incident?.lastSeenAt && (
          <Fact label="Last seen">
            <RelativeTime ms={Date.parse(incident.lastSeenAt)} format={lastSeenAgo} />
          </Fact>
        )}
      </dl>
      {incident === null && <p className="text-xs text-muted-foreground">Its incident is no longer kept.</p>}
      {incidentLoading && (
        <p className="text-xs text-muted-foreground">
          Its incident has not loaded, so Investigate in chat leaves out its resource.
        </p>
      )}
      {/* Wraps at the narrowest window, where the pane is too narrow for both. */}
      <div className="flex flex-wrap gap-2 pt-2">
        <Tooltip disabled={investigateHold === null}>
          <TooltipTrigger
            render={
              <Button
                type="button"
                variant="outline"
                size="sm"
                aria-disabled={investigateHold !== null || undefined}
                aria-describedby={investigateHold ? holdID : undefined}
                className="aria-disabled:opacity-50 aria-disabled:hover:bg-transparent"
                onClick={investigateHold === null ? onInvestigate : undefined}
              />
            }
          >
            Investigate in chat
          </TooltipTrigger>
          <TooltipContent>{investigateHold}</TooltipContent>
        </Tooltip>
        {unread && (
          <Button type="button" variant="ghost" size="sm" disabled={marking} onClick={onMarkRead}>
            Mark as read
          </Button>
        )}
      </div>
      {investigateHold && (
        <p id={holdID} className="text-xs text-muted-foreground">
          {investigateHold}
        </p>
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
