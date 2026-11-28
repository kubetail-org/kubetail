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

import { render } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import type { ClusterCachedDataObject } from '@/lib/cluster-cached-data-objects';

import type { ObjectColumn } from './common';
import { columnsForKind, toneForKind } from './registry';
import { cellText, objectWith } from './testutil';

// A pod as the sidecar sends it: its status read when it was stored.
function podWithStatus(label: string, tone: 'Ok' | 'Pending' | 'Failing', rawJSON: unknown = {}) {
  return { ...objectWith(rawJSON), status: { label, tone } } as ClusterCachedDataObject;
}

describe('pod status', () => {
  const status = columnsForKind({ apiVersion: 'v1', resource: 'pods' })[0];

  it('draws the status the sidecar read, in its tone', () => {
    for (const [label, tone, drawn] of [
      ['Running', 'Ok', 'ok'],
      ['Init:1/2', 'Pending', 'pending'],
      ['CrashLoopBackOff', 'Failing', 'failing'],
    ] as const) {
      const pod = podWithStatus(label, tone);
      expect(cellText(status, pod)).toBe(label);
      const { container } = render(<>{status.cell(pod)}</>);
      expect(container.querySelector('[data-tone]')).toHaveAttribute('data-tone', drawn);
    }
  });

  it('draws a dash for a pod with no status yet', () => {
    expect(cellText(status, objectWith({ status: { phase: 'Running' } }))).toBe('—');
  });
});

describe('pod columns hidden by default', () => {
  const columns = columnsForKind({ apiVersion: 'v1', resource: 'pods' }).filter((c) => c.hiddenByDefault);
  const pod = objectWith({
    metadata: { ownerReferences: [{ kind: 'StatefulSet', name: 'db', controller: true }] },
    spec: {
      serviceAccountName: 'api',
      priorityClassName: 'high',
      containers: [
        { name: 'web', image: 'web:1' },
        { name: 'proxy', image: 'proxy:2' },
      ],
    },
    status: { podIP: '10.0.0.5', hostIP: '192.168.1.2', qosClass: 'Burstable', startTime: '2026-07-20T10:00:00Z' },
  });
  const byHeader = (h: string) => columns.find((c) => c.header === h)!;

  it('offers kubectl’s wide columns and more of the pod’s fields', () => {
    expect(columns.map((c) => c.header)).toEqual([
      'IP',
      'Host IP',
      'Containers',
      'Images',
      'QoS class',
      'Service account',
      'Priority class',
      'Controlled by',
      'Started',
    ]);
  });

  it('reads each from the pod, and sorts by it', () => {
    const texts = [
      'IP',
      'Host IP',
      'Containers',
      'Images',
      'QoS class',
      'Service account',
      'Priority class',
      'Controlled by',
    ];
    expect(texts.map((h) => cellText(byHeader(h), pod))).toEqual([
      '10.0.0.5',
      '192.168.1.2',
      'web, proxy',
      'web:1, proxy:2',
      'Burstable',
      'api',
      'high',
      'statefulset/db',
    ]);
    expect(byHeader('IP').sortValue?.(pod)).toBe('10.0.0.5');
    expect(byHeader('Controlled by').sortValue?.(pod)).toBe('statefulset/db');
    expect(byHeader('Started').sortValue?.(pod)).toBe(-Date.parse('2026-07-20T10:00:00Z'));
  });

  it('dashes a field the pod lacks', () => {
    const empty = objectWith({});
    expect(columns.map((c) => cellText(c, empty))).toEqual(columns.map(() => '—'));
    expect(byHeader('IP').sortValue?.(empty)).toBeUndefined();
    expect(byHeader('Started').sortValue?.(empty)).toBeUndefined();
  });
});

describe('sort values', () => {
  const sortOf = (c: ObjectColumn, o: ClusterCachedDataObject) => c.sortValue?.(o);

  it('sorts a pod by its status, its share of ready containers, restarts and node', () => {
    const [status, ready, restarts, node] = columnsForKind({ apiVersion: 'v1', resource: 'pods' });
    const pod = podWithStatus('Running', 'Pending', {
      spec: { nodeName: 'pool-a-1', containers: [{}, {}] },
      status: { phase: 'Running', containerStatuses: [{ ready: true, restartCount: 4 }, { ready: false }] },
    });
    expect([status, ready, restarts, node].map((c) => sortOf(c, pod))).toEqual(['Running', 0.5, 4, 'pool-a-1']);
    expect(restarts.descFirst).toBe(true);
    expect(sortOf(ready, objectWith({}))).toBeUndefined();
  });
});

describe('toneForKind', () => {
  const tone = toneForKind({ apiVersion: 'v1', resource: 'pods' })!;

  it('reads a pod’s tone off the status the sidecar read', () => {
    expect(tone(podWithStatus('Running', 'Ok'))).toBe('ok');
    expect(tone(podWithStatus('Running', 'Pending'))).toBe('pending');
    expect(tone(podWithStatus('Failed', 'Failing'))).toBe('failing');
  });

  it('counts a pod with no status yet among the pending', () => {
    expect(tone(objectWith({}))).toBe('pending');
  });
});
