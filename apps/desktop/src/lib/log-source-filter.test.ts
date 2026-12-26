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

import { act, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { LogsViewAction } from '@/lib/logs-view';

const { useFoldedSubscriptionMock } = vi.hoisted(() => ({ useFoldedSubscriptionMock: vi.fn() }));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));

import {
  chosen,
  facetValues,
  groupsOf,
  keeps,
  streamId,
  streamOfId,
  summaryOf,
  toggled,
  useListedStreams,
  useLogsStreamCollectionWatch,
  useWideEnough,
  type ScopeStream,
} from './log-source-filter';

const stream = (podName: string, containerName: string, over: Partial<ScopeStream> = {}): ScopeStream => ({
  namespace: 'prod',
  podName,
  containerName,
  source: 0,
  place: { nodeName: 'n1', region: 'eu', zone: 'eu-1a', os: 'linux', arch: 'arm64' },
  ...over,
});

describe('filters over streams', () => {
  const web1 = stream('web-1', 'app');
  const web2 = stream('web-2', 'app', { place: { ...web1.place, nodeName: 'n2', zone: '' } });

  it('names a stream namespace/pod/container, and reads one back', () => {
    expect(streamId(web1)).toBe('prod/web-1/app');
    expect(streamOfId('prod/web-1/app', 2)).toEqual({
      namespace: 'prod',
      podName: 'web-1',
      containerName: 'app',
      source: 2,
      place: { nodeName: '', region: '', zone: '', os: '', arch: '' },
    });
  });

  it('keeps a stream every filter keeps, by any of its values', () => {
    expect(keeps(web1, [])).toBe(true);
    expect(keeps(web1, [{ field: 'Node', values: ['n2', 'n1'] }])).toBe(true);
    expect(
      keeps(web1, [
        { field: 'Stream', values: ['prod/web-1/app'] },
        { field: 'Os', values: ['linux'] },
      ]),
    ).toBe(true);
    expect(
      keeps(web1, [
        { field: 'Stream', values: ['prod/web-1/app'] },
        { field: 'Zone', values: ['eu-1b'] },
      ]),
    ).toBe(false);
    expect(keeps(web2, [{ field: 'Region', values: ['us'] }])).toBe(false);
    expect(keeps(web2, [{ field: 'Arch', values: ['arm64'] }])).toBe(true);
  });

  it('checks and unchecks values, one filter a field, in the order the panel draws them', () => {
    let filters = toggled([], 'Zone', ['eu-1a'], true);
    filters = toggled(filters, 'Stream', ['a/b/c', 'a/b/d'], true);
    filters = toggled(filters, 'Stream', ['a/b/c'], true);
    expect(filters).toEqual([
      { field: 'Stream', values: ['a/b/c', 'a/b/d'] },
      { field: 'Zone', values: ['eu-1a'] },
    ]);
    expect(chosen(filters, 'Stream')).toEqual(['a/b/c', 'a/b/d']);
    expect(chosen(filters, 'Node')).toEqual([]);
    filters = toggled(filters, 'Stream', ['a/b/c', 'a/b/d'], false);
    expect(filters).toEqual([{ field: 'Zone', values: ['eu-1a'] }]);
  });

  it("counts a facet's values over the streams, leaving out an empty one", () => {
    expect(facetValues([web1, web2, stream('web-3', 'app')], 'Node')).toEqual([
      { value: 'n1', count: 2 },
      { value: 'n2', count: 1 },
    ]);
    expect(facetValues([web2], 'Zone')).toEqual([]);
  });

  it('groups streams by source in order, then by pod, each by name', () => {
    const groups = groupsOf([
      stream('web-2', 'app', { source: 1 }),
      stream('web-1', 'sidecar'),
      stream('web-1', 'app'),
      stream('api-1', 'app', { namespace: 'dev' }),
    ]);
    expect(
      groups.map(({ source, pods }) => [
        source,
        pods.map((pod) => [pod.namespace, pod.podName, pod.streams.map((s) => s.containerName)]),
      ]),
    ).toEqual([
      [
        0,
        [
          ['dev', 'api-1', ['app']],
          ['prod', 'web-1', ['app', 'sidecar']],
        ],
      ],
      [1, [['prod', 'web-2', ['app']]]],
    ]);
  });

  it('says how many containers the filters keep, and nothing for no filter or no list', () => {
    expect(summaryOf([web1, web2], [{ field: 'Node', values: ['n2'] }])).toEqual({ shown: 1, total: 2 });
    expect(summaryOf([web1, web2], [])).toBeNull();
    expect(summaryOf(null, [{ field: 'Node', values: ['n2'] }])).toBeNull();
  });
});

describe('useListedStreams', () => {
  it('keeps a checked stream that left the list, as it was last listed', () => {
    const app = stream('web-1', 'app', { source: 1 });
    const other = stream('web-2', 'app');
    const checked = [{ field: 'Stream' as const, values: ['prod/web-1/app', 'prod/gone/app'] }];
    const { result, rerender } = renderHook(({ streams }) => useListedStreams(streams, checked), {
      initialProps: { streams: [app, other] as ScopeStream[] | null },
    });
    expect(result.current).toEqual([app, other, streamOfId('prod/gone/app', 0)]);
    rerender({ streams: [other] });
    expect(result.current).toEqual([other, app, streamOfId('prod/gone/app', 0)]);
    rerender({ streams: null });
    expect(result.current).toEqual([app, streamOfId('prod/gone/app', 0)]);
  });

  it('answers the list itself while every checked stream is in it', () => {
    const streams = [stream('web-1', 'app')];
    const { result } = renderHook(() => useListedStreams(streams, []));
    expect(result.current).toBe(streams);
  });
});

describe('useWideEnough', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('turns wide from 900px and narrow again only below 860px, telling each widening', () => {
    let width = 850;
    let resized = () => {};
    const disconnect = vi.fn();
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(callback: () => void) {
          resized = callback;
        }

        observe() {}

        disconnect = disconnect;
      },
    );
    const el = document.createElement('div');
    el.getBoundingClientRect = () => DOMRect.fromRect({ width });
    const onWiden = vi.fn();
    const { result } = renderHook(() => useWideEnough(onWiden));
    expect(result.current[0]).toBe(false);

    let cleanup: (() => void) | undefined;
    act(() => {
      cleanup = result.current[1](el);
    });
    expect(result.current[0]).toBe(false);
    const resize = (to: number) => {
      width = to;
      act(() => resized());
      return result.current[0];
    };
    expect([resize(899), resize(900), resize(870), resize(860), resize(859), resize(880), resize(950)]).toEqual([
      false,
      true,
      true,
      true,
      false,
      false,
      true,
    ]);
    expect(onWiden).toHaveBeenCalledTimes(2);
    cleanup?.();
    expect(disconnect).toHaveBeenCalledOnce();
    expect(result.current[1](null)).toBeUndefined();
  });
});

describe('useLogsStreamCollectionWatch', () => {
  type Reducer = (prev: unknown, frames: unknown[]) => { items: Map<string, ScopeStream>; snapshotComplete: boolean };
  const view: LogsViewAction = {
    sources: [
      {
        namespace: 'prod',
        kind: 'Deployment',
        name: 'web',
        containers: [],
        allContainers: false,
        previous: false,
        uid: '',
      },
    ],
    filters: [{ field: 'Node', values: ['n1'] }],
    grep: 'error',
    anchor: { kind: 'Tail', at: null },
    pinToEnd: true,
    resolvedAt: '2026-10-08T14:04:00Z',
  };
  const wire = (type: string, id: string | null, item: ScopeStream | null) => ({
    logsStreamCollectionWatch: {
      type,
      id,
      stream: item && { __typename: 'LogsScopeStream', ...item, place: { __typename: 'LogPlace', ...item.place } },
    },
  });

  it('watches the sources alone, on a connection of its own, and lists nothing until the list is whole', () => {
    let acc: ReturnType<Reducer> | undefined;
    let reducer: Reducer | undefined;
    useFoldedSubscriptionMock.mockImplementation((args: unknown, reduce: Reducer, options: unknown) => {
      expect(args).toMatchObject({ variables: { id: 'k1', scope: { filters: [], grep: '' } } });
      expect(options).toEqual({ unshared: true });
      reducer = reduce;
      return { data: acc };
    });
    const { result, rerender } = renderHook(() => useLogsStreamCollectionWatch('k1', view));
    expect(result.current).toBeNull();

    const web = stream('web-1', 'app');
    acc = reducer!(undefined, [wire('Added', streamId(web), web)]);
    rerender();
    expect(result.current).toBeNull();
    acc = reducer!(acc, [wire('Bookmark', null, null)]);
    rerender();
    expect(result.current).toEqual([web]);
  });
});
