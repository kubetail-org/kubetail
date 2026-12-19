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

// The Incidents dialog: the filter's target lines and incidents beside one incident's
// detail. The selection and the filter are its own state, so each window keeps its
// own and both start over at each opening. A filter whose target leaves the
// provider's lists is dropped in the render that sees it, a selection once the reads
// know its incident gone. An incident opened on that the lists lack waits until they
// bring it or know it absent, or until the user picks. The panes draw only whole
// lists, which hold every cluster's target.
import { Button } from '@kubetail/ui/elements/button';
import { X } from 'lucide-react';
import { useMemo, useState } from 'react';

import { DialogClose, DialogTitle, PanelDialog } from '@/components/primitives/dialog';
import { useActiveCluster } from '@/lib/active-cluster';
import { type AppDialogProps, useDialogHost } from '@/lib/dialog';
import { snapshotState } from '@/lib/graphql/use-folded-subscription';
import { incidentOf, useIncidents, useMonitorTargets } from '@/lib/incidents';

import { MonitorTargetStatus } from '../target-status';
import { IncidentDetail } from './detail';
import { ALL_TARGETS, TargetFilter } from './filter';
import { IncidentList } from './list';

export function IncidentsDialog({ open, onOpenChange }: AppDialogProps) {
  const host = useDialogHost();
  return (
    <PanelDialog
      open={open}
      onOpenChange={onOpenChange}
      className="h-160 w-220 flex-col bg-popover shadow-2xl sm:max-w-[calc(100%-2rem)]"
    >
      <div className="flex items-center gap-3 border-b py-3 pr-4 pl-6">
        <DialogTitle className="flex-1 text-base font-medium text-popover-foreground">Incidents</DialogTitle>
        <DialogClose aria-label="Close" render={<Button variant="ghost" size="icon" className="size-7 rounded-md" />}>
          <X className="size-4" />
        </DialogClose>
      </div>
      {/* An open while open chooses its filter and selection afresh; a reconnect keeps them. */}
      <IncidentsBody key={host?.openSeq} open={open} />
    </PanelDialog>
  );
}

// Holds the opening's state through a lost snapshot, so what was opened on or picked
// outlives the lists.
function IncidentsBody({ open }: { open: boolean }) {
  const host = useDialogHost();
  const { clusterID } = useActiveCluster();
  const targets = useMonitorTargets();
  const read = useIncidents();
  const { incidents, whole, phase } = read;
  // The incident opened on, until the lists bring it, the reads know it gone or the
  // user picks: a press can name one newer than the lists.
  const [awaitedID, setAwaitedID] = useState(host?.incidentID ?? null);
  // A target's id, or ALL_TARGETS; null until it is chosen, against whole lists.
  const [filter, setFilter] = useState<string | null>(null);
  const [selectedID, setSelectedID] = useState<string | null>(null);
  const targetsByID = useMemo(() => new Map(targets?.map((t) => [t.id, t])), [targets]);

  // An incident is forgotten only once the reads know it gone, which they can say of
  // one id while a list is missing. One they cannot yet speak for is kept.
  const awaited = incidentOf(read, awaitedID);
  if (awaited === null) setAwaitedID(null);
  if (incidentOf(read, selectedID) === null) setSelectedID(null);
  if (!targets || !incidents || !whole) {
    // Without whole lists only the incident opened on, else the one selected, is drawn,
    // if they hold it.
    const alone = awaited ?? incidentOf(read, selectedID);
    const aloneTarget = alone && targetsByID.get(alone.targetID);
    let waiting = aloneTarget ? 'The other incidents are loading…' : 'Loading…';
    if (snapshotState(phase) === 'failed') waiting = 'The incidents could not be loaded.';
    return (
      <div className="flex min-w-0 flex-1 flex-col gap-4 overflow-y-auto px-6 py-4">
        <p className="text-sm text-muted-foreground">{waiting}</p>
        {alone && aloneTarget && <IncidentDetail incident={alone} target={aloneTarget} open={open} />}
      </div>
    );
  }

  if (awaited) {
    setAwaitedID(null);
    setFilter(awaited.targetID);
    setSelectedID(awaited.id);
  } else if (filter === null) {
    setFilter(targets.find((t) => clusterID !== undefined && t.clusterID === clusterID)?.id ?? ALL_TARGETS);
  } else if (filter !== ALL_TARGETS && !targetsByID.has(filter)) {
    // Dropped for good: a target that returns is not picked again.
    setFilter(ALL_TARGETS);
  }

  const filterTarget = filter === null ? undefined : targetsByID.get(filter);
  const shownIncidents = filterTarget ? incidents.filter((i) => i.targetID === filterTarget.id) : incidents;
  // From the list shown, so the detail never draws a row the list does not. A filter
  // that hides the selection hides its detail until a filter shows it again.
  const selected = shownIncidents.find((i) => i.id === selectedID);

  const pickFilter = (next: string) => {
    setAwaitedID(null);
    setFilter(next);
  };
  const pickIncident = (id: string) => {
    setAwaitedID(null);
    setSelectedID(id);
  };
  const selectedTarget = selected && targetsByID.get(selected.targetID);

  return (
    <div className="flex min-h-0 flex-1">
      <div className="flex w-96 min-w-56 shrink flex-col gap-3 overflow-y-auto border-r px-4 py-3">
        <TargetFilter targets={targets} value={filter ?? ALL_TARGETS} onPick={pickFilter} />
        <div className="flex flex-col gap-1.5 px-2">
          {(filterTarget ? [filterTarget] : targets).map((t) => (
            <MonitorTargetStatus key={t.id} target={t} />
          ))}
        </div>
        {shownIncidents.length === 0 ? (
          <p className="px-2 text-sm text-muted-foreground">Nothing found</p>
        ) : (
          <IncidentList
            incidents={shownIncidents}
            targets={targetsByID}
            selectedID={selectedID}
            onSelect={pickIncident}
          />
        )}
      </div>
      <div className="min-w-0 flex-1 overflow-y-auto px-6 py-4">
        {selected && selectedTarget ? (
          <IncidentDetail incident={selected} target={selectedTarget} open={open} />
        ) : (
          <p className="text-sm text-muted-foreground">Select an incident to see its occurrences.</p>
        )}
      </div>
    </div>
  );
}
