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

// The engine behind every per-cache collection watch (`useClusterDataKinds`/`Events`/
// `Objects`): `collectionWatchReducer`, plus the correctness-critical provenance guard. A
// frame whose provenance ≠ `currentProvenance` is dropped (a straggler from a superseded
// subscription), and the accumulator restarts when the current provenance changes. The
// provenance string must carry EVERY dimension the watch is keyed on (cacheID for
// kinds/events; cacheID + apiVersion + resource for objects) — miss one and that
// dimension's stragglers mis-attribute. Transport reconnects (same provenance, full replay)
// are handled underneath by `useFoldedSubscription`.
// See docs/read-contracts/README.md, *Collection watch*.
//
// Items are returned in insertion order; sorting stays with the caller.
import { useCallback, useMemo } from 'react';
import type { AnyVariables, UseSubscriptionArgs } from 'urql';

import {
  collectionDelivery,
  collectionWatchReducer,
  isAbsent,
  restartCollectionWatch,
} from '@/lib/graphql/collection-watch';
import type { CollectionChange, CollectionState } from '@/lib/graphql/collection-watch';
import { phaseOf, useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import type {
  SubscriptionOptions,
  SubscriptionPhase,
  SubscriptionReducer,
} from '@/lib/graphql/use-folded-subscription';

// The reduced set, tagged with the provenance its items were folded under. A refused replay
// and a provenance change fold from nothing, which drops the followed item.
type CollectionSnapshot<T> = CollectionState<T> & { provenance: string };

// One frame as `select`ed: its change, and the frame's own provenance (built off the same
// dimensions as `currentProvenance`).
export type CacheCollectionChange<T> = CollectionChange<T> & { provenance: string };

// Joins provenance dimensions into one opaque key. The separator is the unit
// separator rather than anything a dimension could contain — written as an escape,
// since a literal control byte would make git read this file as binary.
export function joinProvenance(...parts: string[]): string {
  return parts.join('\u001f');
}

// Folds the frames of `currentProvenance` alone onto a set folded under it.
function provenanceReducer<Data, T>(
  select: (data: Data) => CacheCollectionChange<T>,
  currentProvenance: string,
  follow: string | undefined,
): SubscriptionReducer<Data, CollectionSnapshot<T>> {
  const fold = collectionWatchReducer((change: CacheCollectionChange<T>) => change, follow);
  const reduce: SubscriptionReducer<Data, CollectionSnapshot<T>> = (prev, frames) => {
    // Fold onto nothing when the current provenance changed under us (cache swap / kind switch).
    const base = prev && prev.provenance === currentProvenance ? prev : undefined;
    // Drop stragglers from a superseded subscription.
    const current = frames.map(select).filter((change) => change.provenance === currentProvenance);
    return { ...fold(base, current), provenance: currentProvenance };
  };
  // A reconnect keeps the last whole set on show; the fold drops it if its provenance moved.
  reduce.restart = restartCollectionWatch;
  reduce.delivery = collectionDelivery;
  return reduce;
}

// Runs a per-cache collection watch; returns reduced items (insertion order), whether the
// item an id names does not exist (`absent`, as `isAbsent`), `phase`, and `followed`, the
// list on show's last item for the id `follow` names, deleted or not.
// Liveness (`active`) stays with the caller, which derived `pause` from it.
export function useCacheCollectionWatch<Data, T>(
  args: UseSubscriptionArgs<AnyVariables, Data>,
  opts: {
    // Extract the change type, id, item, and frame provenance from a raw frame.
    select: (data: Data) => CacheCollectionChange<T>;
    // The active subscription's provenance — built off the same dimensions `select` reads.
    currentProvenance: string;
    // The id of one item to follow through its deletion, on an `unshared` watch: a shared
    // fold runs one consumer's reducer for all. Fixed for the watch's life.
    follow?: string;
  } & SubscriptionOptions,
): {
  items: T[];
  absent: (id: string) => boolean;
  phase: SubscriptionPhase;
  followed: T | undefined;
} {
  const { select, currentProvenance, follow, unshared } = opts;

  const reduce = provenanceReducer(select, currentProvenance, follow);
  const { data, connected, error, phase } = useFoldedSubscription(args, reduce, { unshared });

  // Read only a set tagged for the current provenance: on a swap/switch the accumulator
  // still holds the previous one's set for the render in which `currentProvenance` flips,
  // before the resubscribe clears it. Feeds both items and phase.
  const active = data && data.provenance === currentProvenance ? data : undefined;
  const activeItems = active?.items;
  const items = useMemo(() => (activeItems ? [...activeItems.values()] : []), [activeItems]);
  const activePhase = active ? phase : phaseOf(reduce, undefined, { connected, error });
  const absent = useCallback((id: string) => isAbsent(active, activePhase, id), [active, activePhase]);

  return { items, absent, phase: activePhase, followed: active?.followed };
}
