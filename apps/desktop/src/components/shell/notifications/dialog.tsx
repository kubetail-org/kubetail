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

// The inbox: a list of every retained notification, or the unread alone, of every
// cluster or one, and the selected one's details beside it. A press on a row selects
// it; the details mark it read once drawn. The filters are the dialog's own state and
// start on All and every cluster; opening the dialog marks nothing. A cluster is picked
// by its id and named by its current name, so a rename keeps what the filter shows, and
// the unread line counts its alone. The clusters are held through a reconnect, so only
// a cluster gone from a settled list drops the pick.
// An OS notification's press, or a popup row's, opens it with that notification
// selected, or none. Investigate in chat closes it on a new chat on the notification's
// cluster, focus in its box, once its kube context is one the window can switch to and
// the new chat has no send unsettled. It never waits on the incidents: a read that retries
// or stalls would hold it for good, so a draft made before the incident lands leaves out
// its resource, and the pane says so.
// Mark all as read marks every cluster's, so it shows under every cluster alone.
import { Button } from '@kubetail/ui/elements/button';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@kubetail/ui/elements/select';
import { X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';

import { DialogClose, DialogTitle, PanelDialog } from '@/components/primitives/dialog';
import { VisibleText } from '@/components/primitives/visible-text';
import { EVERY } from '@/lib/cluster-scope';
import { displayName, useClusters } from '@/lib/clusters';
import { type AppDialogProps, useDialog } from '@/lib/dialog';
import { useLastSettled } from '@/lib/graphql/use-last-settled';
import { useIncidents } from '@/lib/incidents';
import {
  countUnread,
  incidentIDOf,
  unreadLine,
  useNotificationMarkAllRead,
  useNotificationMarkRead,
  useNotifications,
  usePressedNotificationDetails,
  useUnreadNotifications,
} from '@/lib/notifications';

import { NotificationDetails } from './details';
import { investigationDraft, useInvestigateInChat } from './investigate';
import { NotificationList, shownNotifications, useInboxSelection } from './list';
import { UnreadToggles } from './unread-toggles';

const DETAIL_PANE = 'flex min-w-0 flex-1 flex-col overflow-y-auto px-7 py-6';

export function NotificationsDialog({ open, onOpenChange }: AppDialogProps) {
  const notifications = useNotifications();
  const allUnread = useUnreadNotifications();
  const { incidents } = useIncidents();
  const { sending, error, markAllRead } = useNotificationMarkAllRead();
  const { marking, errors, markRead } = useNotificationMarkRead();
  const [unreadOnly, setUnreadOnly] = useState(false);
  const [picked, setPicked] = useState(EVERY);
  const { clusters, phase: clustersPhase } = useClusters();
  const settledClusters = useLastSettled(clusters, clusters !== null);
  const clusterNames = useMemo(() => new Map(settledClusters?.map((c) => [c.id, displayName(c)])), [settledClusters]);
  // Investigate hands focus to the new chat's box, so the close returns none to the bell.
  // A reopen during the exit animation returns it again.
  const [handedOff, setHandedOff] = useState(false);
  if (open && handedOff) setHandedOff(false);
  // A picked cluster that is gone filters nothing.
  const cluster = clusterNames.has(picked) ? picked : EVERY;
  const unread = useMemo(
    () =>
      cluster === EVERY || !notifications
        ? allUnread
        : countUnread(notifications.filter((n) => n.clusterID === cluster)),
    [cluster, notifications, allUnread],
  );
  const { openDialog } = useDialog();
  const { details, releaseDetails } = usePressedNotificationDetails();
  useEffect(() => releaseDetails, [releaseDetails]);

  const clusterID = cluster === EVERY ? null : cluster;
  const { selectedID, select } = useInboxSelection(unreadOnly, clusterID, details);
  // The pane is blank while the list is: loading, or empty.
  const listEmpty = !notifications || shownNotifications(notifications, unreadOnly, clusterID, selectedID).length === 0;
  const selected = selectedID === null ? undefined : notifications?.find((n) => n.id === selectedID);
  // Each selection opens at its top; an update to it keeps the reader's place. The pane
  // stays mounted, so focus in it survives a new selection.
  const detailPane = useRef<HTMLElement>(null);
  // Whether focus is in the pane. A blur to nowhere keeps it: an engine that blurs a
  // control as it removes it gives no new target, and leaving the window moves no focus.
  const paneFocused = useRef(false);
  useEffect(() => {
    const pane = detailPane.current;
    if (!pane) {
      paneFocused.current = false;
      return;
    }
    pane.scrollTop = 0;
    // A new selection can remove the focused control, such as the incident badge.
    const lost = document.activeElement === null || document.activeElement === document.body;
    if (paneFocused.current && lost) pane.focus({ preventScroll: true });
  }, [selectedID]);
  const incidentID = selected ? incidentIDOf(selected) : null;
  // Undefined for none or while the incidents load, null once they land without it.
  const incident =
    incidentID === null || incidents === null ? undefined : (incidents.find((i) => i.id === incidentID) ?? null);
  const selectedCluster =
    selected?.clusterID == null ? undefined : settledClusters?.find((c) => c.id === selected.clusterID);
  const selectedClusterName = selectedCluster && displayName(selectedCluster);
  const { reachable, newChatIdle, investigate } = useInvestigateInChat(selectedCluster?.id);
  const kubeContext = selectedCluster?.spec.source.kubeconfig?.context;
  const selectedContext = kubeContext && reachable(kubeContext) ? kubeContext : undefined;
  const investigateHold = holdOf({
    // The kube contexts come from the live list, not the settled one drawn through a reconnect.
    clusterLoading: selected?.clusterID != null && clusters === null,
    clustersFailed: clustersPhase === 'failed',
    reachable: selectedContext !== undefined,
    newChatIdle,
  });

  return (
    <PanelDialog
      open={open}
      onOpenChange={onOpenChange}
      returnFocus={handedOff ? false : undefined}
      className="h-160 w-240 flex-col bg-popover shadow-2xl sm:max-w-[calc(100%-2rem)]"
    >
      <div className="flex items-center gap-2 pt-4 pr-4 pb-2 pl-6">
        <DialogTitle className="text-base font-medium text-popover-foreground">Notifications</DialogTitle>
        <p className="text-[13px] text-muted-foreground">{unread && unreadLine(unread)}</p>
        <div className="flex-1" />
        <DialogClose aria-label="Close" render={<Button variant="ghost" size="icon-sm" />}>
          <X className="size-4" />
        </DialogClose>
      </div>
      <div className="flex items-center gap-2 border-b border-input px-6 pb-3">
        <UnreadToggles unreadOnly={unreadOnly} onChange={setUnreadOnly} />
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
        <div className="flex-1" />
        {cluster === EVERY && (
          <Button variant="outline" size="sm" disabled={!unread?.total || sending} onClick={() => void markAllRead()}>
            Mark all as read
          </Button>
        )}
      </div>
      {error && (
        <p role="alert" className="border-b border-input px-6 py-2 text-xs text-destructive">
          <VisibleText text={error} />
        </p>
      )}
      <div className="flex min-h-0 flex-1">
        <NotificationList
          variant="inbox"
          className="w-85 shrink-0 overflow-y-auto border-r border-input"
          notifications={notifications}
          unreadOnly={unreadOnly}
          clusterID={clusterID}
          clusterNames={clusterNames}
          selectedID={selectedID}
          onPress={(n) => select(n.id)}
          scrollTo={details}
        />
        {selected ? (
          // A tab stop, since the pane may hold no control to scroll by.
          // oxlint-disable-next-line jsx-a11y/no-noninteractive-element-interactions -- its focus handlers only track where focus is
          <section
            ref={detailPane}
            // oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- focusable so the arrow and page keys reach the scroller
            tabIndex={0}
            aria-label="Notification details"
            onFocus={() => {
              paneFocused.current = true;
            }}
            onBlur={(event) => {
              if (event.relatedTarget !== null) paneFocused.current = false;
            }}
            className={`${DETAIL_PANE} outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset`}
          >
            <NotificationDetails
              notification={selected}
              clusterName={selectedClusterName}
              incident={incident}
              incidentLoading={incidentID !== null && incident === undefined}
              marking={marking.has(selected.id)}
              error={errors.get(selected.id)}
              onMarkRead={() => void markRead(selected.id)}
              onOpenIncident={() => incidentID !== null && openDialog('incidents', incidentID)}
              investigateHold={investigateHold}
              onInvestigate={() => {
                /* v8 ignore next -- the button is disabled without a context; this narrows its type */
                if (!selectedContext) return;
                setHandedOff(true);
                onOpenChange(false);
                investigate(selectedContext, investigationDraft(selected, selectedClusterName, incident));
              }}
            />
          </section>
        ) : (
          <div className={DETAIL_PANE}>
            {!listEmpty && <p className="m-auto text-sm text-muted-foreground">None selected</p>}
          </div>
        )}
      </div>
    </PanelDialog>
  );
}

/** Why Investigate in chat waits, or null. */
function holdOf({
  clusterLoading,
  clustersFailed,
  reachable,
  newChatIdle,
}: {
  clusterLoading: boolean;
  clustersFailed: boolean;
  reachable: boolean;
  newChatIdle: boolean;
}): string | null {
  if (clusterLoading) return clustersFailed ? 'Its cluster could not be loaded' : 'Loading its cluster…';
  if (!reachable) return 'No cluster to investigate on';
  if (!newChatIdle) return 'Finish the new chat’s message first';
  return null;
}
