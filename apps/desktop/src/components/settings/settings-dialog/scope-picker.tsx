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

// The picker a scoped pane leads with, over useScope: every cluster, then the
// kubeconfig's clusters, then those no longer in it, then a picked cluster in neither.
// A cluster's name is its own text, so it is drawn through VisibleText.
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectSeparator,
  SelectTrigger,
  SelectValue,
} from '@kubetail/ui/elements/select';
import { useCallback, useId, useLayoutEffect, useRef } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import { EVERY, type Scope } from '@/lib/cluster-scope';
import { type Cluster, displayName } from '@/lib/clusters';

type Count = (scope: string) => number | undefined;

const noCount: Count = () => undefined;

export function ScopePicker({
  scope,
  picked,
  onPick,
  count = noCount,
  everyCluster = true,
}: {
  scope: Scope;
  /** The pane's pick, for a pane that holds one the scope lacks rather than fall back to every cluster. */
  picked?: string;
  onPick: (picked: string) => void;
  /** What a scope holds, shown beside its name. */
  count?: Count;
  /** Whether every cluster is a scope to pick, ahead of the clusters. */
  everyCluster?: boolean;
}) {
  const labelID = useId();
  // Whether the trigger takes focus when the select remounts. A pick returns focus to
  // the trigger, as Base UI does, and a trigger that held it keeps it.
  const refocusRef = useRef(false);
  const keepFocus = useCallback((kept: boolean) => {
    refocusRef.current ||= kept;
  }, []);
  const takeFocus = useCallback(() => {
    const kept = refocusRef.current;
    refocusRef.current = false;
    return kept;
  }, []);
  const { cluster } = scope;
  const unavailable = !cluster && picked !== undefined && picked !== EVERY;
  return (
    <div className="flex flex-col gap-1.5">
      <span id={labelID} className="text-xs text-muted-foreground">
        Applies to
      </span>
      {/* Remounted as a pick turns unavailable or available: Base UI resets a value its
          items lack to the first value it was given, which is every cluster. */}
      <ScopeSelect
        key={String(unavailable)}
        scope={scope}
        unavailable={unavailable}
        labelID={labelID}
        keepFocus={keepFocus}
        takeFocus={takeFocus}
        onPick={onPick}
        count={count}
        everyCluster={everyCluster}
      />
    </div>
  );
}

function ScopeSelect({
  scope: { present, archived, cluster },
  unavailable,
  labelID,
  keepFocus,
  takeFocus,
  onPick,
  count,
  everyCluster,
}: {
  scope: Scope;
  unavailable: boolean;
  labelID: string;
  keepFocus: (kept: boolean) => void;
  takeFocus: () => boolean;
  onPick: (picked: string) => void;
  count: Count;
  everyCluster: boolean;
}) {
  const triggerRef = useRef<HTMLButtonElement>(null);
  const popupID = useId();
  // The cleanup runs before the old trigger and popup leave the document. The popup is
  // portaled, so it is found by its id.
  useLayoutEffect(() => {
    const trigger = triggerRef.current;
    if (takeFocus()) trigger?.focus();
    return () => {
      const focused = document.activeElement;
      keepFocus(focused === trigger || !!document.getElementById(popupID)?.contains(focused));
    };
  }, [keepFocus, takeFocus, popupID]);

  const extra = cluster && !present.includes(cluster) && !archived.includes(cluster) ? cluster : undefined;
  let label = 'Every cluster';
  if (cluster) label = displayName(cluster);
  else if (unavailable) label = 'Unavailable cluster';
  return (
    <Select
      value={unavailable ? null : (cluster?.id ?? EVERY)}
      onValueChange={(next) => {
        // A pick remounts the select only from an unavailable one.
        if (unavailable) keepFocus(true);
        onPick(next as string);
      }}
    >
      <SelectTrigger ref={triggerRef} size="sm" aria-labelledby={labelID} className="w-50">
        <SelectValue>
          <VisibleText text={label} />
        </SelectValue>
      </SelectTrigger>
      <SelectContent id={popupID} alignItemWithTrigger={false}>
        {everyCluster && (
          <>
            <ScopeItem value={EVERY} name="Every cluster" count={count} />
            <SelectSeparator />
          </>
        )}
        <ScopeGroup label="Kubeconfig" clusters={present} count={count} />
        {archived.length > 0 && <ScopeGroup label="Archived" clusters={archived} count={count} />}
        {/* A pick in neither list, such as a disabled cluster, is an option of its own:
            Base UI resets a value its items lack. */}
        {extra && (
          <>
            <SelectSeparator />
            <ScopeItem value={extra.id} name={displayName(extra)} count={count} />
          </>
        )}
      </SelectContent>
    </Select>
  );
}

function ScopeGroup({ label, clusters, count }: { label: string; clusters: Cluster[]; count: Count }) {
  return (
    <SelectGroup>
      <SelectLabel>{label}</SelectLabel>
      {clusters.map((c) => (
        <ScopeItem key={c.id} value={c.id} name={displayName(c)} count={count} />
      ))}
    </SelectGroup>
  );
}

function ScopeItem({ value, name, count }: { value: string; name: string; count: Count }) {
  return (
    <SelectItem value={value}>
      <VisibleText text={name} />
      <span className="ml-auto text-xs text-muted-foreground">{count(value)}</span>
    </SelectItem>
  );
}
