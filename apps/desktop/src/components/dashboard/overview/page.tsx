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

// Dashboard → Overview: the tiles, then *Needs attention*, then the namespaces beside the
// recent warnings. Every number is `useOverview`'s; the sections wait for its first value,
// and a note says when it was refused.
// A problem pod's YAML dialog is the page's, so it stays open while a reconnect hides the
// sections.
import { useState } from 'react';

import { ObjectYamlDialog } from '@/components/dashboard/object-yaml-dialog';
import { SyncingIcon } from '@/components/primitives/syncing-icon';
import { useActiveCluster } from '@/lib/active-cluster';
import type { ObjectRef } from '@/lib/object-actions';
import { useOverview } from '@/lib/overview';

import { Namespaces } from './namespaces';
import { NeedsAttention } from './needs-attention';
import { RecentWarnings } from './recent-warnings';
import { Tiles } from './tiles';

export function OverviewPage() {
  const { active, syncing, live, failed, nodes, pods, problems, namespaces, warnings } = useOverview();
  // The pod whose YAML shows, bound to the cluster it was opened in: in another, its watch
  // would call it gone or show a namesake. An undefined ID is no cluster resolved yet.
  const { clusterID } = useActiveCluster();
  const [yamlOf, setYamlOf] = useState<{ object: ObjectRef; clusterID: string | undefined }>();
  if (yamlOf && clusterID !== undefined && yamlOf.clusterID !== clusterID) setYamlOf(undefined);
  const yamlDialog = <ObjectYamlDialog object={yamlOf?.object} onClose={() => setYamlOf(undefined)} />;
  if (!active) {
    return (
      <>
        <p className="text-sm text-muted-foreground">
          No synced cache for this cluster yet — the overview appears once syncing has started.
        </p>
        {yamlDialog}
      </>
    );
  }
  if (failed) {
    return (
      <>
        <p className="text-sm text-muted-foreground">The overview could not be loaded.</p>
        {yamlDialog}
      </>
    );
  }
  return (
    // The stack sits inside the scroller: as the scroller itself, a flex column would squeeze
    // the cards before it scrolled. The scroller is a container, so the layout follows the
    // page's width, which the right sidebar narrows to 320px.
    <div className="@container flex-1 overflow-y-auto">
      <div className="flex flex-col gap-3">
        {syncing && (
          <p className="flex items-center gap-1.5 text-xs/4.5 text-muted-foreground">
            <SyncingIcon className="size-3" />
            Still syncing — counts may be incomplete.
          </p>
        )}
        <Tiles nodes={nodes} pods={pods} namespaces={namespaces} warnings={warnings} live={live} />
        <NeedsAttention
          problems={problems}
          syncing={syncing}
          onViewYaml={(object) => setYamlOf({ object, clusterID })}
        />
        <div className="grid grid-cols-1 gap-3 @3xl:grid-cols-2">
          <Namespaces namespaces={namespaces} />
          <RecentWarnings warnings={warnings} syncing={syncing} />
        </div>
      </div>
      {yamlDialog}
    </div>
  );
}
