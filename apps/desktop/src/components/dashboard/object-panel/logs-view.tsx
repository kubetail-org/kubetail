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

// The object panel's Logs tab: the object's logs from the newest line, following, in the
// log viewer the chat's views use. A workload reads the pods it runs; every container is
// read, each line naming its own. The read is bound to the object's uid, so one recreated
// under its name is not read in its place.
import { useState } from 'react';

import { LogViewer } from '@/components/logs/log-viewer';
import { useActiveCluster } from '@/lib/active-cluster';
import { createLogViewportHandle } from '@/lib/log-viewport';
import { objectLogsAction } from '@/lib/logs-view';
import type { FocusedObject } from '@/lib/object-view';

// The viewer keeps the grep its toolbar applies for as long as it is mounted; nothing
// outside the tab reads it.
const ignoreGrep = () => {};

export function ObjectLogsView({ object }: { object: FocusedObject }) {
  const { clusterID } = useActiveCluster();
  // Nothing reads it yet: the dashboard's chat sends no snapshot of a view.
  const [viewport] = useState(createLogViewportHandle);
  const query = objectLogsAction(object);

  /* v8 ignore next -- the panel offers the tab only for a log kind, under a known cluster */
  if (!clusterID || !query) return null;
  return (
    <LogViewer
      clusterId={clusterID}
      query={query}
      openAt={query.anchor}
      pinToEnd
      viewport={viewport}
      onGrepApplied={ignoreGrep}
    />
  );
}
