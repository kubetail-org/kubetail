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

import { renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Incident, IncidentsRead, MonitorTarget } from '@/lib/incidents';
import { incidentRecord, monitorTargetRecord } from '@/test-utils';

const { reads } = vi.hoisted(() => ({
  reads: {
    clusterID: undefined as string | undefined,
    serverUID: undefined as string | undefined,
    targets: null as MonitorTarget[] | null,
    incidents: null as Incident[] | null,
  },
}));
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => ({
    clusterID: reads.clusterID,
    cluster: { activeCache: reads.serverUID === undefined ? null : { spec: { serverUid: reads.serverUID } } },
  }),
}));
vi.mock('@/lib/incidents', () => ({
  useMonitorTargets: () => reads.targets,
  useIncidents: (): IncidentsRead => ({
    incidents: reads.incidents,
    whole: true,
    phase: reads.incidents === null ? 'connecting' : 'live',
    listPhase: reads.incidents === null ? 'connecting' : 'live',
    absent: () => reads.incidents !== null,
  }),
}));

const { useObjectIncidents } = await import('./object-incidents');

const WEB = { apiVersion: 'apps/v1', kind: 'Deployment', namespace: 'default', name: 'web' };

// An incident on a subject, its attributes as `kubesignals.subjectOf` gives them.
function on(
  subject: { apiGroup: string; kind: string; namespace: string; name: string },
  over: Partial<Incident> = {},
) {
  return incidentRecord({
    subjectAttributes: Object.entries(subject).map(([label, value]) => ({ label, value })),
    ...over,
  });
}
const onWeb = (over: Partial<Incident> = {}) =>
  on({ apiGroup: 'apps', kind: 'Deployment', namespace: 'default', name: 'web' }, over);

function incidentsOf(object: typeof WEB) {
  const { result } = renderHook(() => useObjectIncidents());
  return result.current(object).map((i) => i.id);
}

beforeEach(() => {
  reads.clusterID = 'id-prod';
  reads.serverUID = 'uid-1';
  reads.targets = [monitorTargetRecord()];
  reads.incidents = [];
});

describe('useObjectIncidents', () => {
  it('joins an open incident onto the object its subject names', () => {
    reads.incidents = [onWeb()];
    expect(incidentsOf(WEB)).toEqual(['i1']);
  });

  it('matches a core kind by the empty group, and a cluster-scoped one by the empty namespace', () => {
    reads.incidents = [on({ apiGroup: '', kind: 'Node', namespace: '', name: 'node-1' })];
    expect(incidentsOf({ apiVersion: 'v1', kind: 'Node', namespace: '', name: 'node-1' })).toEqual(['i1']);
  });

  it('reads a subject with no group or namespace attribute as the empty one', () => {
    reads.incidents = [
      incidentRecord({
        subjectAttributes: [
          { label: 'kind', value: 'Node' },
          { label: 'name', value: 'node-1' },
        ],
      }),
    ];
    expect(incidentsOf({ apiVersion: 'v1', kind: 'Node', namespace: '', name: 'node-1' })).toEqual(['i1']);
  });

  it.each([
    ['another name', { ...WEB, name: 'api' }],
    ['another namespace', { ...WEB, namespace: 'shop' }],
    ['another kind', { ...WEB, kind: 'StatefulSet' }],
    ['another group', { ...WEB, apiVersion: 'extensions/v1beta1' }],
  ])('leaves out an object of %s', (_, object) => {
    reads.incidents = [onWeb()];
    expect(incidentsOf(object)).toEqual([]);
  });

  it('holds an object’s open incidents in the list’s order', () => {
    reads.incidents = [onWeb({ id: 'i2' }), onWeb({ id: 'i1' })];
    expect(incidentsOf(WEB)).toEqual(['i2', 'i1']);
  });

  it('lets an incident go when it ends', () => {
    reads.incidents = [onWeb()];
    const { result, rerender } = renderHook(() => useObjectIncidents());
    expect(result.current(WEB)).toHaveLength(1);
    reads.incidents = [onWeb({ open: false, lastEndReason: 'Resolved' })];
    rerender();
    expect(result.current(WEB)).toHaveLength(0);
  });

  it('leaves out an incident that ended', () => {
    reads.incidents = [onWeb({ open: false, lastEndReason: 'Resolved' })];
    expect(incidentsOf(WEB)).toEqual([]);
  });

  it('leaves out another cluster’s incidents, and has none with no cluster', () => {
    reads.incidents = [onWeb()];
    reads.targets = [monitorTargetRecord({ clusterID: 'id-dev' })];
    expect(incidentsOf(WEB)).toEqual([]);
    reads.targets = [monitorTargetRecord()];
    reads.clusterID = undefined;
    expect(incidentsOf(WEB)).toEqual([]);
  });

  it('marks nothing on a cluster whose monitoring is off', () => {
    reads.incidents = [onWeb()];
    reads.targets = [monitorTargetRecord({ enabled: false })];
    expect(incidentsOf(WEB)).toEqual([]);
  });

  it('leaves out an incident opened on another server than the cluster reaches now', () => {
    reads.incidents = [onWeb({ targetUID: 'uid-0' })];
    expect(incidentsOf(WEB)).toEqual([]);
  });

  it('marks the server the active cache holds, while the monitor still names the one before', () => {
    // Both servers have a Deployment default/web; the context switches from uid-1 to uid-2.
    reads.incidents = [onWeb()];
    const { result, rerender } = renderHook(() => useObjectIncidents());
    expect(result.current(WEB).map((i) => i.id)).toEqual(['i1']);

    reads.serverUID = 'uid-2';
    rerender();
    expect(result.current(WEB)).toEqual([]);

    reads.targets = [monitorTargetRecord({ currentUID: 'uid-2' })];
    reads.incidents = [onWeb({ id: 'i2', targetUID: 'uid-2' })];
    rerender();
    expect(result.current(WEB).map((i) => i.id)).toEqual(['i2']);
  });

  it('has none with no active cache', () => {
    reads.incidents = [onWeb()];
    reads.serverUID = undefined;
    expect(incidentsOf(WEB)).toEqual([]);
  });

  it('leaves out a subject that names no kind or no name', () => {
    reads.incidents = [incidentRecord({ subjectAttributes: [{ label: 'kind', value: 'Deployment' }] })];
    expect(incidentsOf(WEB)).toEqual([]);
  });

  it('has none before the monitoring reads land', () => {
    reads.targets = null;
    reads.incidents = null;
    expect(incidentsOf(WEB)).toEqual([]);
  });
});
