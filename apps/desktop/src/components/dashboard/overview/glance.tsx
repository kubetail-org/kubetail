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

// A new chat's look at its cluster, under the composer: the cluster's name, with the
// namespace scope the counts are under, and a way to its Overview, the Overview's tiles, and a compact *Needs attention* whose Ask hands the
// caller a question for the draft. Nothing at all without a synced cache.
import { Link } from '@tanstack/react-router';

import { whyDraft } from '@/components/dashboard/ask-about-object';
import { SyncingIcon } from '@/components/primitives/syncing-icon';
import { VisibleText } from '@/components/primitives/visible-text';
import { useActiveCluster } from '@/lib/active-cluster';
import { displayName } from '@/lib/clusters';
import { useNamespaceScope } from '@/lib/namespace-scope';
import { useOverview } from '@/lib/overview';
import { visibleTitle } from '@/lib/visible-text';

import { CompactNeedsAttention } from './needs-attention';
import { Tiles } from './tiles';

type OverviewGlanceProps = {
  /** A row's Ask, with the question to put in the draft. It sends nothing. */
  onAsk: (draft: string) => void;
  /** Whether the draft takes a question now. */
  canAsk: boolean;
};

export function OverviewGlance({ onAsk, canAsk }: OverviewGlanceProps) {
  const { cluster } = useActiveCluster();
  const { namespace } = useNamespaceScope();
  const { active, syncing, live, failed, nodes, pods, problems, namespaces, warnings } = useOverview();
  if (!active) return null;
  return (
    // A container, so the compact tiles reflow by the column's width too.
    <div className="@container mt-2.5 flex flex-col gap-5">
      <div className="flex flex-col gap-2">
        <div className="flex h-5 items-center justify-between gap-3 px-1 text-xs text-muted-foreground">
          {/* The namespace keeps up to half the row, so a long cluster name never hides the scope. */}
          <div className="flex min-w-0 items-center gap-1">
            {cluster && (
              <span className="min-w-0 truncate" title={visibleTitle(displayName(cluster))}>
                <VisibleText text={displayName(cluster)} />
              </span>
            )}
            {namespace !== undefined && (
              <span className="max-w-1/2 shrink-0 truncate" title={visibleTitle(namespace)}>
                {'· '}
                <VisibleText text={namespace} />
              </span>
            )}
          </div>
          <Link
            to="/dashboard"
            search={(prev) => ({ ...prev, resource: 'overview' })}
            className="shrink-0 hover:text-foreground hover:underline"
          >
            Open Overview
          </Link>
        </div>
        <hr className="border-border" />
        {/* As on the Overview page: until the cache catches up, no count is final. */}
        {syncing && (
          <p className="flex items-center gap-1.5 px-1 text-xs/4.5 text-muted-foreground">
            <SyncingIcon className="size-3" />
            Still syncing — counts may be incomplete.
          </p>
        )}
      </div>
      {failed ? (
        <p className="px-1 text-xs text-muted-foreground">The overview could not be loaded.</p>
      ) : (
        <>
          <Tiles nodes={nodes} pods={pods} namespaces={namespaces} warnings={warnings} live={live} compact />
          <CompactNeedsAttention
            problems={problems}
            syncing={syncing}
            canAsk={canAsk}
            onAsk={(pod) => onAsk(whyDraft(pod))}
          />
        </>
      )}
    </div>
  );
}
