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

// An object's body as YAML, the way `kubectl get -o yaml` prints it, and the hook that
// follows one object's body live.
import { useMemo } from 'react';
import { stringify } from 'yaml';

import { useClusterCachedDataObjects } from '@/lib/cluster-cached-data-objects';
import type { ObjectRef } from '@/lib/object-actions';

// kubectl's order for the top-level keys; the rest keep the body's own.
const LEADING = ['apiVersion', 'kind', 'metadata', 'spec', 'status'];

export function objectYaml(body: unknown): string {
  if (typeof body !== 'object' || body === null || Array.isArray(body)) return stringify(body ?? null);
  const fields = body as Record<string, unknown>;
  const ordered = Object.fromEntries([
    ...LEADING.filter((k) => k in fields).map((k): [string, unknown] => [k, fields[k]]),
    ...Object.entries(fields).filter(([k]) => !LEADING.includes(k)),
  ]);
  // A long value stays on its line: folding it would change what the user copies.
  return stringify(ordered, { lineWidth: 0 });
}

// What `useObjectYaml` has for an object: the state of its watch, and the last body seen as
// YAML, held through a reconnect and once the object is gone. `loading` and `reconnecting`
// are a watch that cannot yet say the object is gone, without a body and with one; `missing`
// and `deleted` are a live watch that lacks the object, likewise. `failed` is a refused
// watch, which holds no body.
export type ObjectYaml = {
  state: 'no-cache' | 'loading' | 'reconnecting' | 'failed' | 'live' | 'missing' | 'deleted';
  yaml: string | undefined;
};

// One object's body as YAML, live, on a connection of its own: its kind's page may already
// hold the same watch, and a second shared consumer would never see the snapshot. The
// caller keys it on the object's uid, so it never holds another object's body.
export function useObjectYaml(object: ObjectRef): ObjectYaml {
  const { objects, absent, active, phase, followed } = useClusterCachedDataObjects(object, {
    unshared: true,
    follow: object.uid,
  });
  const current = objects.find((o) => o.uid === object.uid);
  // `followed` outlives the object's deletion, not a refused replay or another cache's watch.
  const shown = current ?? followed;
  const yaml = useMemo(() => (shown ? objectYaml(shown.rawJSON) : undefined), [shown]);

  if (!active) return { state: 'no-cache', yaml: undefined };
  if (phase === 'failed') return { state: 'failed', yaml: undefined };
  if (current && phase === 'live') return { state: 'live', yaml };
  if (absent(object.uid)) return { state: yaml === undefined ? 'missing' : 'deleted', yaml };
  return { state: yaml === undefined ? 'loading' : 'reconnecting', yaml };
}
