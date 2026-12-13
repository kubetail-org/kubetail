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

import { podContainers, podLastTermination, podReady, podResources, podRestarts } from './pod-detail';

describe('podReady', () => {
  it('counts the ready containers against the spec', () => {
    const b = { spec: { containers: [{}, {}] }, status: { containerStatuses: [{ ready: true }, { ready: false }] } };
    expect(podReady(b)).toEqual({ ready: 1, total: 2 });
  });

  it('reads the statuses when the spec lists none, and nothing with neither', () => {
    expect(podReady({ status: { containerStatuses: [{ ready: true }] } })).toEqual({ ready: 1, total: 1 });
    expect(podReady({})).toBeUndefined();
  });
});

describe('podRestarts', () => {
  it('sums the init and regular containers’ restarts', () => {
    const b = {
      status: { initContainerStatuses: [{ restartCount: 2 }], containerStatuses: [{ restartCount: 3 }, {}] },
    };
    expect(podRestarts(b)).toBe(5);
  });

  it('reads nothing before any status lands', () => {
    expect(podRestarts({})).toBeUndefined();
  });
});

describe('podLastTermination', () => {
  const ended = (finishedAt: string, reason?: string, exitCode?: number) => ({
    lastState: { terminated: { finishedAt, reason, exitCode } },
  });

  it('picks the newest, an init container’s included', () => {
    const b = {
      status: {
        initContainerStatuses: [ended('2026-11-22T09:20:00Z', 'Error', 1)],
        containerStatuses: [ended('2026-11-22T09:10:00Z', 'OOMKilled', 137), ended('2026-11-22T09:00:00Z')],
      },
    };
    expect(podLastTermination(b)).toEqual({ reason: 'Error', exitCode: 1, finishedAt: '2026-11-22T09:20:00Z' });
  });

  it('skips a termination with no time or one that does not parse', () => {
    const b = {
      status: {
        containerStatuses: [
          { lastState: { terminated: { reason: 'Error' } } },
          ended('soon'),
          ended('2026-11-22T09:00:00Z', 'Completed', 0),
        ],
      },
    };
    expect(podLastTermination(b)).toEqual({ reason: 'Completed', exitCode: 0, finishedAt: '2026-11-22T09:00:00Z' });
  });

  it('reads none for a pod whose containers never ended', () => {
    expect(podLastTermination({ status: { containerStatuses: [{ lastState: {} }] } })).toBeUndefined();
    expect(podLastTermination({})).toBeUndefined();
  });
});

describe('podContainers', () => {
  it('lists the containers, then the init containers, each joined by name to its status and its reading', () => {
    const b = {
      spec: {
        containers: [
          { name: 'app', image: 'app:1' },
          { name: 'proxy', image: 'envoy:1' },
        ],
        initContainers: [{ name: 'migrate', image: 'migrate:1' }],
      },
      status: {
        containerStatuses: [{ name: 'proxy', ready: true, restartCount: 2 }],
        initContainerStatuses: [{ name: 'migrate', restartCount: 1 }],
      },
    };
    const readings = [
      { name: 'migrate', init: true, label: 'Completed', verdict: 'Ok' as const },
      { name: 'proxy', init: false, label: 'Recovering · Starting', verdict: 'Failing' as const },
    ];
    expect(podContainers(b, readings)).toEqual([
      { name: 'app', image: 'app:1', init: false, state: undefined, restarts: undefined },
      {
        name: 'proxy',
        image: 'envoy:1',
        init: false,
        state: { label: 'Recovering · Starting', verdict: 'failing' },
        restarts: 2,
      },
      { name: 'migrate', image: 'migrate:1', init: true, state: { label: 'Completed', verdict: 'ok' }, restarts: 1 },
    ]);
  });

  it('joins a reading only to the list it names', () => {
    const b = { spec: { initContainers: [{ name: 'migrate' }] } };
    expect(
      podContainers(b, [{ name: 'migrate', init: false, label: 'Running', verdict: 'Ok' }])[0].state,
    ).toBeUndefined();
  });

  it('lists nothing for a pod with no spec, and names a nameless container empty', () => {
    expect(podContainers({}, null)).toEqual([]);
    expect(podContainers({ spec: { containers: [{}] } }, undefined)[0].name).toBe('');
  });
});

describe('podResources', () => {
  it('reads each side of each container, a dash for one unset', () => {
    const b = {
      spec: {
        containers: [
          {
            name: 'app',
            resources: { requests: { cpu: '100m', memory: '128Mi' }, limits: { cpu: '500m', memory: '256Mi' } },
          },
          { name: 'proxy', resources: { requests: { cpu: '50m' } } },
          {},
        ],
      },
    };
    expect(podResources(b)).toEqual([
      { name: 'app', cpu: '100m / 500m', memory: '128Mi / 256Mi' },
      { name: 'proxy', cpu: '50m / —', memory: '— / —' },
      { name: '', cpu: '— / —', memory: '— / —' },
    ]);
  });
});
