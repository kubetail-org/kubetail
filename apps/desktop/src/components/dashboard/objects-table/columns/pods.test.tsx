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

import { describe, expect, it } from 'vitest';

import type { ClusterCachedDataObject } from '@/lib/cluster-cached-data-objects';

import type { ObjectColumn } from './common';
import { columnsForKind, verdictForKind } from './registry';
import { cellText, objectWith, objectWithStatus, pillVerdict } from './testutil';

// The Local Server reads a pod's status as kubectl's printPod does, and sends it beside the body.
const withStatus = objectWithStatus;

describe('pod status', () => {
  const status = columnsForKind({ apiVersion: 'v1', resource: 'pods' })[0];

  it('draws the status the server sends, with its verdict', () => {
    const pod = withStatus({ verdict: 'Failing', label: 'CrashLoopBackOff' });
    expect(cellText(status, pod)).toBe('CrashLoopBackOff');
    expect(pillVerdict(status, pod)).toBe('failing');
    expect(pillVerdict(status, withStatus({ verdict: 'Ok', label: 'Running' }))).toBe('ok');
    expect(pillVerdict(status, withStatus({ verdict: 'Pending', label: 'Running' }))).toBe('pending');
  });

  // A body that would read Running is not read: the Local Server's reading is the one.
  it('dashes a pod with no status yet, whatever its body', () => {
    expect(cellText(status, withStatus(null, { status: { phase: 'Running' } }))).toBe('—');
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
    const pod = withStatus(
      { verdict: 'Pending', label: 'Running' },
      {
        spec: { nodeName: 'pool-a-1', containers: [{}, {}] },
        status: { phase: 'Running', containerStatuses: [{ ready: true, restartCount: 4 }, { ready: false }] },
      },
    );
    expect([status, ready, restarts, node].map((c) => sortOf(c, pod))).toEqual(['Running', 0.5, 4, 'pool-a-1']);
    expect(restarts.descFirst).toBe(true);
    expect(sortOf(ready, objectWith({}))).toBeUndefined();
  });
});

describe('verdictForKind', () => {
  const verdict = verdictForKind({ apiVersion: 'v1', resource: 'pods' })!;

  it('reads a pod’s verdict off the status the server sends', () => {
    expect(verdict(withStatus({ verdict: 'Ok', label: 'Running' }))).toBe('ok');
    expect(verdict(withStatus({ verdict: 'Pending', label: 'Running' }))).toBe('pending');
    expect(verdict(withStatus({ verdict: 'Failing', label: 'Failed' }))).toBe('failing');
  });

  // The Pending tab counts it, as it counts any object with no status.
  it('reads a pod with no status yet as pending', () => {
    expect(verdict(withStatus(null))).toBe('pending');
  });
});
