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

// The open monitor incidents on an object: the incidents watch joined onto a page's objects
// in the webview, by the subject's attributes (`kubesignals.subjectOf`). An incident marks
// its object beside the status, never in place of it.
import { useCallback, useMemo } from 'react';

import { useActiveCluster } from '@/lib/active-cluster';
import type { ClusterCachedDataObject } from '@/lib/cluster-cached-data-objects';
import { useIncidents, useMonitorTargets } from '@/lib/incidents';
import type { Incident } from '@/lib/incidents';

export type ObjectIncidents = (
  o: Pick<ClusterCachedDataObject, 'apiVersion' | 'kind' | 'namespace' | 'name'>,
) => readonly Incident[];

const NONE: readonly Incident[] = [];

// The API group of an apiVersion: "" for the core group's `v1`.
function apiGroupOf(apiVersion: string): string {
  const slash = apiVersion.indexOf('/');
  return slash === -1 ? '' : apiVersion.slice(0, slash);
}

const subjectKey = (apiGroup: string, kind: string, namespace: string, name: string) =>
  JSON.stringify([apiGroup, kind, namespace, name]);

/**
 * The active cluster's open incidents on an object, in the incident list's order; empty
 * until the monitoring reads land, and for a cluster whose monitoring is off.
 */
export function useObjectIncidents(): ObjectIncidents {
  const { cluster, clusterID } = useActiveCluster();
  const serverUID = cluster?.activeCache?.spec.serverUid;
  const targets = useMonitorTargets();
  const { incidents } = useIncidents();

  const bySubject = useMemo(() => {
    const index = new Map<string, Incident[]>();
    // An incident opened on another server than the one the page shows names another
    // cluster's object. The page shows the active cache's server as soon as the context
    // switches; the monitor target names the old server until its next reading.
    const targetIDs = new Set(
      (targets ?? [])
        .filter((t) => t.clusterID === clusterID && t.enabled && t.currentUID === serverUID)
        .map((t) => t.id),
    );
    for (const incident of incidents ?? []) {
      if (!incident.open || incident.targetUID !== serverUID || !targetIDs.has(incident.targetID)) continue;
      const attribute = new Map(incident.subjectAttributes.map((a) => [a.label, a.value]));
      const kind = attribute.get('kind');
      const name = attribute.get('name');
      if (!kind || !name) continue;
      // A subject is named, not identified by UID: an object deleted and created again under
      // the same name carries the old object's incident until it ends.
      const key = subjectKey(attribute.get('apiGroup') ?? '', kind, attribute.get('namespace') ?? '', name);
      const list = index.get(key);
      if (list) list.push(incident);
      else index.set(key, [incident]);
    }
    return index;
  }, [clusterID, serverUID, targets, incidents]);

  return useCallback(
    (o) => bySubject.get(subjectKey(apiGroupOf(o.apiVersion), o.kind, o.namespace, o.name)) ?? NONE,
    [bySubject],
  );
}
