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

// An open object in full, in the column beside the list: a header that stays put over the
// kind's cards, which scroll.
import { Button } from '@kubetail/ui/elements/button';
import { ScrollText } from 'lucide-react';

import { ActionsMenu } from '@/components/dashboard/actions-menu';
import { Age } from '@/components/dashboard/age';
import { DetailPane } from '@/components/dashboard/detail-pane';
import { IncidentMarker } from '@/components/dashboard/incident-marker';
import { ObjectStatusPill } from '@/components/dashboard/object-status-pill';
import { VisibleText } from '@/components/primitives/visible-text';
import { useClusterCachedDataEvents } from '@/lib/cluster-cached-data-events';
import type { ClusterCachedDataObject } from '@/lib/cluster-cached-data-objects';
import { useHeldRow } from '@/lib/graphql/use-held-row';
import type { GVR } from '@/lib/gvr';
import type { Incident } from '@/lib/incidents';
import { HEADER_MENU_ITEMS, logsSourceKind } from '@/lib/object-actions';
import type { ObjectAction } from '@/lib/object-actions';
import type { ObjectIncidents } from '@/lib/object-incidents';
import { ownerOf } from '@/lib/object-owner';
import { timestampMs } from '@/lib/timestamp-format';
import { visibleTitle } from '@/lib/visible-text';

import { ObjectCards } from './cards';
import type { EventsWatch } from './cards';
import type { Status } from './columns';

type ObjectDetailProps = {
  // The open object's uid.
  uid: string;
  gvr: GVR;
  // The kind's name, for the pane's label and the subtitle.
  kind: string;
  namespaced: boolean;
  // The open object as the rows hold it now: absent once it is gone, or while a reconnect
  // masks the rows.
  object: ClusterCachedDataObject | undefined;
  // The rows are the cache's whole present, after its snapshot's Bookmark: an absent object
  // is gone.
  settled: boolean;
  // The kind's status, for a kind with a status column.
  statusOf?: (o: ClusterCachedDataObject) => Status | undefined;
  // Each object's open monitor incidents, marked beside its status.
  incidentsOf?: ObjectIncidents;
  onAction: (action: ObjectAction, object: ClusterCachedDataObject) => void;
  // The actions that cannot run yet, drawn disabled.
  disabledActions: readonly ObjectAction[];
  onClose: () => void;
  className?: string;
};

// One events watch serves every object opened while the detail shows, so moving between
// objects reads no fresh snapshot. The pane under it is keyed on the uid, so what it holds is
// that object's.
export function ObjectDetail({ uid, ...props }: ObjectDetailProps) {
  const { events, phase } = useClusterCachedDataEvents({ unshared: true });
  return <OpenObject key={uid} {...props} events={{ events, phase }} />;
}

function OpenObject({
  gvr,
  kind,
  namespaced,
  object,
  settled,
  statusOf,
  incidentsOf,
  onAction,
  disabledActions,
  onClose,
  className,
  events,
}: Omit<ObjectDetailProps, 'uid'> & { events: EventsWatch }) {
  const { shown, gone } = useHeldRow(object, settled);
  return (
    <DetailPane
      label={kind}
      title={
        shown && (
          <Title
            kind={kind}
            object={shown}
            status={statusOf?.(shown)}
            // A gone object's name may already be another's.
            incidents={gone ? undefined : incidentsOf?.(shown)}
          />
        )
      }
      // An object gone may come back under the same name as another, which a log view would follow.
      actions={
        shown &&
        !gone && <Actions gvr={gvr} kind={kind} object={shown} disabled={disabledActions} onAction={onAction} />
      }
      closeLabel={shown ? `Close ${visibleTitle(shown.name)}` : 'Close'}
      note={gone ? 'This object no longer exists.' : undefined}
      onClose={onClose}
      className={className}
    >
      {shown && !gone && <ObjectCards gvr={gvr} object={shown} namespaced={namespaced} events={events} />}
    </DetailPane>
  );
}

function Title({
  kind,
  object,
  status,
  incidents,
}: {
  kind: string;
  object: ClusterCachedDataObject;
  status?: Status;
  incidents?: readonly Incident[];
}) {
  const owner = ownerOf(object.rawJSON);
  const created = timestampMs(object.creationTimestamp);
  return (
    <>
      <div className="flex min-w-0 items-center gap-2">
        <h2 className="truncate font-mono text-base/5.5 font-medium text-foreground" title={visibleTitle(object.name)}>
          <VisibleText text={object.name} />
        </h2>
        {incidents && <IncidentMarker incidents={incidents} />}
      </div>
      {/* The subtitle truncates before the pill does. */}
      <div className="mt-0.5 flex h-5 min-w-0 items-center gap-2">
        {status && <ObjectStatusPill label={status.label} verdict={status.verdict} />}
        <p className="min-w-0 truncate text-xs/4.5 text-muted-foreground">
          <VisibleText text={kind} />
          {owner && (
            <>
              {' · '}
              <VisibleText text={owner} />
            </>
          )}
          {!Number.isNaN(created) && (
            <>
              {' · created '}
              <Age timestamp={object.creationTimestamp} className="" /> ago
            </>
          )}
        </p>
      </div>
    </>
  );
}

function Actions({
  gvr,
  kind,
  object,
  disabled,
  onAction,
}: {
  gvr: GVR;
  kind: string;
  object: ClusterCachedDataObject;
  disabled: readonly ObjectAction[];
  onAction: (action: ObjectAction, object: ClusterCachedDataObject) => void;
}) {
  return (
    <>
      {logsSourceKind(gvr) && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-label={`Logs for ${visibleTitle(object.name)}`}
          disabled={disabled.includes('logs')}
          onClick={() => onAction('logs', object)}
        >
          <ScrollText aria-hidden />
          Logs
        </Button>
      )}
      <ActionsMenu
        items={HEADER_MENU_ITEMS}
        kind={kind}
        name={object.name}
        disabled={disabled}
        onAction={(action) => onAction(action, object)}
      />
      <div aria-hidden className="h-4.5 w-px bg-border" />
    </>
  );
}
