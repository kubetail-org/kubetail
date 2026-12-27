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

// The picker's list: one row per switchable context, the window's first, each with
// its record's health. Names and summaries are cluster data, drawn as text. A
// filter appears once the list is long enough to need one.
import { Check } from 'lucide-react';
import { useState } from 'react';
import type { RefObject } from 'react';

import { ClusterDot } from '@/components/cluster/cluster-dot';
import { UnverifiedTLSBadge } from '@/components/cluster/unverified-tls-badge';
import { Input } from '@/components/primitives/text-entry';
import { VisibleText } from '@/components/primitives/visible-text';
import { clusterHealth } from '@/lib/cluster-health';
import { type Cluster, displayName } from '@/lib/clusters';
import type { KubeContextInfo } from '@/lib/kube-config';
import { visibleTitle } from '@/lib/visible-text';

// From this many contexts the list grows a filter.
const FILTER_FROM = 6;

export function ClusterList({
  contexts,
  currentID,
  clusters,
  onSelect,
  filterRef,
  held = false,
}: {
  contexts: KubeContextInfo[];
  // The window's cluster, while it is ready; a window waiting on its record marks none.
  currentID: string | undefined;
  // null until the clusters snapshot lands; every context then reads as not reached.
  clusters: Cluster[] | null;
  onSelect: (clusterID: string) => void;
  // The popup focuses the filter on open, when there is one.
  filterRef: RefObject<HTMLInputElement | null>;
  // The rows are a held list's, which a replay may yet take a row from: none can be picked.
  held?: boolean;
}) {
  const [query, setQuery] = useState('');
  const needle = query.toLowerCase();
  const ordered = [
    ...contexts.filter((c) => c.clusterID === currentID),
    ...contexts.filter((c) => c.clusterID !== currentID),
  ];
  const recordOf = (c: KubeContextInfo) => clusters?.find((record) => record.id === c.clusterID);
  // A row matches by its context or by the name the omnibox's trigger draws for it, each as
  // stored or as spelled out on screen.
  const visible = ordered.filter((c) => {
    const record = recordOf(c);
    return [c.name, record ? displayName(record) : '']
      .flatMap((name) => [name, visibleTitle(name)])
      .some((name) => name.toLowerCase().includes(needle));
  });

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2">
      {contexts.length >= FILTER_FROM && (
        <Input
          ref={filterRef}
          placeholder="Filter clusters"
          aria-label="Filter clusters"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && visible.length > 0 && !held) onSelect(visible[0].clusterID);
          }}
        />
      )}
      {visible.length === 0 ? (
        <p className="px-3 py-2 text-sm text-muted-foreground">No cluster matches.</p>
      ) : (
        <ul className="flex min-h-0 flex-col overflow-y-auto">
          {visible.map((c) => {
            const health = clusterHealth(recordOf(c));
            const isCurrent = c.clusterID === currentID;
            return (
              <li key={c.clusterID}>
                <button
                  type="button"
                  aria-current={isCurrent ? 'true' : undefined}
                  disabled={held}
                  onClick={() => onSelect(c.clusterID)}
                  className="flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left hover:bg-accent focus-visible:bg-accent focus-visible:outline-hidden disabled:hover:bg-transparent"
                >
                  <ClusterDot tone={health.tone} syncing={health.syncing} />
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span data-testid="cluster-name" className="truncate text-sm">
                      <VisibleText text={c.name} />
                    </span>
                    <span className="truncate text-xs text-muted-foreground">{health.summary}</span>
                  </span>
                  <UnverifiedTLSBadge entry={c.clusterEntry} hasClientCertificate={c.hasClientCertificate} />
                  {isCurrent && <Check aria-hidden className="size-4 shrink-0" />}
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
