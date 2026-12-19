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

// A new chat's look at its cluster, under the composer: the *Needs attention* pill, whose rows
// hand the caller a question for the draft. Nothing at all without a synced cache.
import { Link } from '@tanstack/react-router';

import { whyDraft } from '@/components/dashboard/ask-about-object';
import { useNamespaceScope } from '@/lib/namespace-scope';
import { useOverview } from '@/lib/overview';

import { AttentionPill } from './attention-pill';

type OverviewGlanceProps = {
  /** A row's Ask, with the question to put in the draft. It sends nothing. */
  onAsk: (draft: string) => void;
  /** Whether the draft takes a question now. */
  canAsk: boolean;
};

export function OverviewGlance({ onAsk, canAsk }: OverviewGlanceProps) {
  const { namespace } = useNamespaceScope();
  const { active, syncing, failed, pods, problems } = useOverview();
  if (!active) return null;
  if (failed) {
    return (
      <p className="flex items-center justify-center gap-3 text-xs text-muted-foreground">
        The overview could not be loaded.
        <Link
          to="/dashboard"
          search={(prev) => ({ ...prev, resource: 'overview' })}
          className="hover:text-foreground hover:underline"
        >
          Open Overview
        </Link>
      </p>
    );
  }
  // Until the first reading the pill's place is kept, so the composer above it does not move when
  // it lands.
  if (pods === undefined) return <div aria-hidden className="h-7" />;
  // A cache can be paused, disconnected or behind, so an empty reading claims no all-clear: the
  // pill names only problems the cache saw. A replay holding an empty reading has no problems
  // section, and keeps the link.
  if (problems === undefined || problems.count === 0) {
    return (
      <p className="flex h-7 items-center justify-center text-xs text-muted-foreground">
        <Link
          to="/dashboard"
          search={(prev) => ({ ...prev, resource: 'overview' })}
          className="hover:text-foreground hover:underline"
        >
          Open Overview
        </Link>
      </p>
    );
  }
  return (
    <AttentionPill
      problems={problems}
      pods={pods}
      syncing={syncing}
      canAsk={canAsk}
      onAsk={(pod) => onAsk(whyDraft(pod))}
      namespace={namespace}
    />
  );
}
