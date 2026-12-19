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

// The Settings dialog's Memory tab: the custom instructions and memories of one
// scope, every cluster or one.
import { Button } from '@kubetail/ui/elements/button';
import { Spinner } from '@kubetail/ui/elements/spinner';
import { Plus } from 'lucide-react';
import { type ReactNode, useState } from 'react';

import { CustomInstructions } from '@/components/cluster/custom-instructions';
import { MemoryList } from '@/components/cluster/memory-list';
import { Dialog } from '@/components/primitives/dialog';
import { VisibleText } from '@/components/primitives/visible-text';
import { useActiveCluster } from '@/lib/active-cluster';
import { EVERY, useScope } from '@/lib/cluster-scope';
import { displayName, useClusters } from '@/lib/clusters';
import { useDialogHost } from '@/lib/dialog';
import { hasSnapshot, snapshotState } from '@/lib/graphql/use-folded-subscription';
import { type Memory, useMemories } from '@/lib/memories';
import { useMemoryWrites } from '@/lib/memory-writes';

import { ScopePicker } from './scope-picker';

// Placeholder: awaits a count field on `Cluster`, or a `memoryCounts` query.
const memoryCount = (_scope: string): number | undefined => undefined;

export function MemorySettings() {
  const { clusters, phase: clustersPhase } = useClusters();
  const { clusterID: activeID } = useActiveCluster();
  // The scope the dialog was opened on (a chat's cluster, from its Context panel), else
  // every cluster.
  const host = useDialogHost();
  const [picked, setPicked] = useState(() => host?.settingsClusterId ?? EVERY);
  // The scope the confirm was opened for; undefined while it is closed.
  const [clearTarget, setClearTarget] = useState<string | null>();
  const [clearBusy, setClearBusy] = useState(false);
  const [clearRefusal, setClearRefusal] = useState<string | null>(null);
  const { clear } = useMemoryWrites();

  const listed = useScope(picked);
  // A picked cluster resolves by ID among every record, so a disabled one, in neither of
  // the scope's lists, still opens here and stays until the user picks another.
  const cluster = listed.cluster ?? clusters?.find((c) => c.id === picked);
  const scope = { ...listed, cluster };
  const name = cluster && displayName(cluster);
  const clusterID = cluster?.id ?? null;
  // A picked cluster the scope lacks, not yet resolved or gone, is never read as every
  // cluster: that would open every cluster's instructions for editing. It stays picked
  // until the user picks another.
  const unavailable = picked !== EVERY && !cluster;

  // Every cluster's memories ride on any cluster's watch.
  const watchID = cluster?.id ?? activeID ?? clusters?.[0]?.id;
  const { memories, phase } = useMemories(watchID);
  const scopeMemories = memories.filter((m) => m.clusterID === clusterID);
  // A reconnecting watch's count may be stale: the clear deletes the rows as they are now.
  const live = phase === 'live';
  // The count is given only from a live list: one not live may hold too few or none.
  const count = live
    ? `${scopeMemories.length} ${scopeMemories.length === 1 ? 'memory' : 'memories'}`
    : `${cluster ? 'its' : 'the'} memories`;

  // The confirm closes once its scope is gone, so a vanished cluster's clear
  // never falls through to every cluster's.
  if (clearTarget !== undefined && clearTarget !== clusterID) setClearTarget(undefined);

  // A reopened confirm shows no earlier refusal. A clear in flight holds it
  // open, so its answer lands where the user is looking.
  const setConfirmOpen = (open: boolean) => {
    if (clearBusy) return;
    setClearTarget(open ? clusterID : undefined);
    setClearRefusal(null);
  };

  // The watch drops each cleared memory; the instructions are asked again.
  const onClear = async (target: string | null) => {
    setClearBusy(true);
    const refusal = await clear(target);
    setClearBusy(false);
    setClearRefusal(refusal);
    if (!refusal) setClearTarget(undefined);
  };

  let pending;
  if (unavailable && hasSnapshot(clustersPhase)) {
    pending = <p className="text-xs text-muted-foreground">This cluster is no longer available.</p>;
  } else if (!watchID && clusters !== null) {
    pending = <p className="text-xs text-muted-foreground">Kubetail has not reached a cluster yet.</p>;
  } else if ((unavailable || !watchID) && snapshotState(clustersPhase) === 'failed') {
    // The memories watch waits on a cluster to name.
    pending = <p className="text-xs text-muted-foreground">The clusters could not be loaded.</p>;
  } else if (unavailable || !watchID) {
    pending = <Spinner />;
  } else {
    switch (snapshotState(phase)) {
      case 'loading':
        pending = <Spinner />;
        break;
      case 'failed':
        pending = <p className="text-xs text-muted-foreground">The memories could not be loaded.</p>;
        break;
      case 'held':
        break;
    }
  }

  return (
    <>
      <div className="flex items-end justify-between gap-3">
        <ScopePicker scope={scope} picked={picked} onPick={setPicked} count={memoryCount} />
        {/* Held until the memories are live: the confirm counts what it deletes. */}
        <Button
          variant="ghost"
          size="sm"
          className="text-destructive"
          disabled={!!pending || !live}
          onClick={() => setConfirmOpen(true)}
        >
          Clear memory
        </Button>
      </div>
      {/* Keyed on the scope, so no instructions or open editor carry over to another. */}
      {unavailable ? (
        pending
      ) : (
        <ScopeMemory
          key={clusterID}
          scope={name ?? 'every cluster'}
          clusterID={clusterID}
          memories={scopeMemories}
          pending={pending}
        />
      )}
      <Dialog
        open={clearTarget !== undefined}
        onOpenChange={setConfirmOpen}
        title={<>Clear memory for {name ? <VisibleText text={name} /> : 'every cluster'}?</>}
        description={
          cluster
            ? `This deletes its custom instructions and ${count}. Other clusters aren't affected.`
            : `This deletes the custom instructions and ${count} for every cluster. Each cluster's own are kept.`
        }
      >
        {clearRefusal && (
          <p role="alert" className="text-xs text-destructive">
            {clearRefusal}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button variant="outline" disabled={clearBusy} onClick={() => setConfirmOpen(false)}>
            Cancel
          </Button>
          <Button variant="destructive" disabled={clearBusy || !live} onClick={() => void onClear(clearTarget ?? null)}>
            Clear
          </Button>
        </div>
      </Dialog>
    </>
  );
}

// One scope's custom instructions and memories. `pending` stands in for the
// list until the memories arrive.
function ScopeMemory({
  scope,
  clusterID,
  memories,
  pending,
}: {
  scope: string;
  clusterID: string | null;
  memories: Memory[];
  pending: ReactNode;
}) {
  const { save, remove } = useMemoryWrites();
  const [adding, setAdding] = useState(false);

  return (
    <>
      <CustomInstructions clusterID={clusterID} description="Given to every chat." />
      <section className="flex flex-col gap-2.5">
        <div className="flex items-end justify-between gap-3">
          <div className="flex flex-col gap-0.5">
            <h4 className="text-sm font-medium">Memories</h4>
            <p className="text-xs text-muted-foreground">
              Read at the start of each chat. You can edit or remove any memory.
            </p>
          </div>
          <Button variant="outline" size="sm" disabled={adding || !!pending} onClick={() => setAdding(true)}>
            <Plus aria-hidden />
            Add memory
          </Button>
        </div>
        {pending ?? (
          <MemoryList
            scope={scope}
            memories={memories}
            adding={adding}
            onSave={(memory, name, body) => save({ id: memory?.id ?? null, clusterID, name, body })}
            onAddDone={() => setAdding(false)}
            onDelete={remove}
          />
        )}
      </section>
    </>
  );
}
