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

import { act, render, renderHook } from '@testing-library/react';
import type { ReactNode } from 'react';
import { CombinedError } from 'urql';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Cluster } from '@/lib/clusters';
import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import type {
  Incident,
  IncidentOccurrence,
  MonitorTarget,
  MonitorTargetEnabledSet,
  MonitoringTriageModelOff,
  IncidentTriageRequest,
} from '@/lib/incidents';
import { clusterRecord, incidentRecord, monitorTargetRecord, occurrenceRecord } from '@/test-utils';

// Stand in for useFoldedSubscription: keep each operation's reducer and accumulator, and
// fold frames through the reducer directly.
type Fold = {
  reduce: (prev: unknown, frames: unknown[]) => unknown;
  acc: unknown;
  args: Record<string, unknown>;
  error: CombinedError | undefined;
};
const { folds, useFoldedSubscriptionMock, useQueryMock, sendEnabled, state } = vi.hoisted(() => ({
  folds: new Map<string, Fold>(),
  useFoldedSubscriptionMock: vi.fn(),
  useQueryMock: vi.fn(),
  sendEnabled: vi.fn(),
  state: { clusters: null, clustersPhase: 'live', signals: undefined } as {
    clusters: Cluster[] | null;
    clustersPhase: SubscriptionPhase;
    signals: unknown;
  },
}));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
const { phaseOf } = await import('@/lib/graphql/use-folded-subscription');
vi.mock('urql', async (importOriginal) => ({
  ...(await importOriginal<typeof import('urql')>()),
  useQuery: useQueryMock,
  useMutation: () => [{}, sendEnabled],
}));
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: () => ({
    clusters: state.clusters,
    phase: state.clustersPhase,
    absent: (id: string) =>
      state.clustersPhase === 'live' && state.clusters !== null && !state.clusters.some((c) => c.id === id),
  }),
}));

const {
  IncidentsProvider,
  incidentOf,
  incidentState,
  targetStatus,
  useIncidentOccurrenceEventFeed,
  useIncidents,
  useMonitorSignals,
  useIncidentTriage,
  useMonitoringTriageModel,
  useMonitoringTriageModelOff,
  useMonitorTargetEnabledSet,
  useMonitorTargets,
} = await import('./incidents');

const operationName = (args: { query: { definitions: { name?: { value: string } }[] } }) =>
  args.query.definitions[0].name!.value;

beforeEach(() => {
  folds.clear();
  vi.clearAllMocks();
  state.clusters = [clusterRecord({ context: 'prod' })];
  state.clustersPhase = 'live';
  state.signals = {
    monitorSignalList: [
      { name: 'kubernetes.crash_loop', integration: 'Kubernetes', label: 'Crash loop', severity: 'Critical' },
    ],
  };
  useFoldedSubscriptionMock.mockImplementation((args, reduce) => {
    const name = operationName(args);
    const fold = folds.get(name) ?? { reduce, acc: undefined, args, error: undefined };
    fold.reduce = reduce;
    fold.args = args;
    folds.set(name, fold);
    return {
      data: fold.acc,
      connected: true,
      error: fold.error,
      phase: phaseOf(reduce, fold.acc, { connected: true, error: fold.error }),
      generation: 1,
    };
  });
  useQueryMock.mockImplementation(() => [{ data: state.signals }]);
});

// Folds frames into an operation's accumulator, under the field that operation reads.
function push(operation: string, field: string, ...frames: unknown[]) {
  const fold = folds.get(operation)!;
  act(() => {
    fold.acc = fold.reduce(
      fold.acc,
      frames.map((frame) => ({ [field]: frame })),
    );
  });
}

// A collection watch's frame names its item beside it, unless the test names it.
const withID = (field: string) => (frame: Record<string, unknown>) => ({
  id: (frame[field] as { id: string } | null)?.id,
  ...frame,
});
const pushTargets = (...frames: Record<string, unknown>[]) =>
  push('MonitorTargetCollectionWatch', 'monitorTargetCollectionWatch', ...frames.map(withID('target')));
const pushIncidents = (...frames: Record<string, unknown>[]) =>
  push('IncidentCollectionWatch', 'incidentCollectionWatch', ...frames.map(withID('incident')));
const pushOccurrences = (...frames: unknown[]) =>
  push('IncidentOccurrenceEventFeed', 'incidentOccurrenceEventFeed', ...frames);

// Each frame as its watch sends it, over the record `@/test-utils` builds.
const targetAdded = (over: Partial<MonitorTarget>) => ({ type: 'Added', target: monitorTargetRecord(over) });
const incidentAdded = (over: Partial<Incident>) => ({ type: 'Added', incident: incidentRecord(over) });
function occurrenceFrame(over: Partial<IncidentOccurrence>) {
  const occurrence = occurrenceRecord(over);
  return { type: 'Occurrence', incidentID: occurrence.incidentID, occurrence };
}
const occurrenceBookmark = (incidentID: string) => ({ type: 'Bookmark', incidentID, occurrence: null });

const wrapper = ({ children }: { children: ReactNode }) => <IncidentsProvider>{children}</IncidentsProvider>;

function renderProviderHooks(targetID?: string) {
  return renderHook(() => ({ targets: useMonitorTargets(), ...useIncidents(targetID), signals: useMonitorSignals() }), {
    wrapper,
  });
}

// The watch's error as useFoldedSubscription reports it; undefined is its next healthy frame.
function setError(operation: string, message: string | undefined) {
  const fold = folds.get(operation)!;
  act(() => {
    fold.error = message === undefined ? undefined : new CombinedError({ graphQLErrors: [{ message }] });
  });
}

function bookmarkBoth() {
  pushTargets({ type: 'Bookmark', target: null });
  pushIncidents({ type: 'Bookmark', incident: null });
}

describe('IncidentsProvider', () => {
  it("holds nothing until both watches have their snapshots, and a cluster's target until the clusters list", () => {
    state.clusters = null;
    state.clustersPhase = 'connecting';
    const { result, rerender } = renderProviderHooks();
    pushTargets(targetAdded({ id: 't1', clusterID: 'id-prod' }));
    pushTargets({ type: 'Bookmark', target: null });
    rerender();
    expect(result.current.targets).toBeNull();
    expect(result.current.incidents).toBeNull();

    pushIncidents({ type: 'Bookmark', incident: null });
    rerender();
    expect(result.current.targets).toEqual([]);
    expect(result.current.incidents).toEqual([]);
    expect(result.current.whole).toBe(false);
    expect(result.current.phase).toBe('connecting');

    state.clusters = [clusterRecord({ context: 'prod' })];
    state.clustersPhase = 'live';
    rerender();
    expect(result.current.targets?.map((t) => t.id)).toEqual(['t1']);
    expect(result.current.incidents).toEqual([]);
    expect(result.current.whole).toBe(true);
    expect(result.current.phase).toBe('live');
  });

  it('lists an incident on a target with no cluster while the clusters read is failed', () => {
    state.clusters = null;
    state.clustersPhase = 'failed';
    const { result, rerender } = renderProviderHooks();
    pushTargets(
      targetAdded({ id: 't1', clusterID: 'id-prod', label: 'prod' }),
      targetAdded({ id: 't2', clusterID: null, label: 'account' }),
    );
    pushIncidents(incidentAdded({ id: 'i1', targetID: 't1' }), incidentAdded({ id: 'i2', targetID: 't2' }));
    bookmarkBoth();
    rerender();
    expect(result.current.targets?.map((t) => t.id)).toEqual(['t2']);
    expect(result.current.incidents?.map((i) => i.id)).toEqual(['i2']);
    expect(result.current.phase).toBe('failed');
    expect(incidentOf(result.current, 'i2')?.id).toBe('i2');
    // The cluster's incident waits for the list: it may yet be kept.
    expect(incidentOf(result.current, 'i1')).toBeUndefined();
  });

  it('tells a failed incident watch from a loading one, until a later snapshot clears its error', () => {
    const { result, rerender } = renderProviderHooks();
    pushTargets({ type: 'Bookmark', target: null });
    rerender();
    expect(result.current.incidents).toBeNull();
    expect(result.current.phase).toBe('connecting');

    setError('IncidentCollectionWatch', 'incident store unreadable');
    rerender();
    expect(result.current.incidents).toBeNull();
    expect(result.current.phase).toBe('failed');

    setError('IncidentCollectionWatch', undefined);
    pushIncidents({ type: 'Bookmark', incident: null });
    rerender();
    expect(result.current.incidents).toEqual([]);
    expect(result.current.phase).toBe('live');
  });

  it('says an incident is gone only once its own reads are live without it', () => {
    const { result, rerender } = renderProviderHooks();
    expect(result.current.absent('gone')).toBe(false);
    bookmarkBoth();
    rerender();
    expect(result.current.absent('gone')).toBe(true);

    // A row the watch names but could not read is not gone.
    pushIncidents({ type: 'Added', id: 'i9', incident: null });
    rerender();
    expect(result.current.absent('i9')).toBe(false);

    state.clustersPhase = 'reconnecting';
    rerender();
    expect(result.current.absent('gone')).toBe(true);
  });

  it('answers each incident apart from another one the watches could not read', () => {
    const { result, rerender } = renderProviderHooks();
    bookmarkBoth();
    pushTargets({ type: 'Added', id: 't9', target: null });
    pushIncidents({ type: 'Added', id: 'i9', incident: null });
    rerender();
    expect(result.current.absent('gone')).toBe(true);
    expect(result.current.absent('i9')).toBe(false);
  });

  it('says an incident is gone with its target or its cluster', () => {
    const { result, rerender } = renderProviderHooks();
    bookmarkBoth();
    pushTargets(targetAdded({ id: 't1', clusterID: 'id-prod' }));
    pushIncidents(incidentAdded({ id: 'i1', targetID: 't1' }), incidentAdded({ id: 'i2', targetID: 't2' }));
    rerender();
    expect(result.current.absent('i1')).toBe(false);
    // `t2` is neither held nor named.
    expect(result.current.absent('i2')).toBe(true);

    // Its target, unresolved, may yet hold it.
    pushTargets({ type: 'Added', id: 't2', target: null });
    rerender();
    expect(result.current.absent('i2')).toBe(false);

    state.clusters = [];
    rerender();
    expect(result.current.absent('i1')).toBe(true);
    state.clustersPhase = 'reconnecting';
    rerender();
    expect(result.current.absent('i1')).toBe(false);
  });

  it('fails with the target watch or the clusters list it waits on', () => {
    const { result, rerender } = renderProviderHooks();
    setError('MonitorTargetCollectionWatch', 'target store unreadable');
    rerender();
    expect(result.current.phase).toBe('failed');

    setError('MonitorTargetCollectionWatch', undefined);
    rerender();
    expect(result.current.phase).toBe('connecting');

    state.clusters = null;
    state.clustersPhase = 'failed';
    rerender();
    expect(result.current.phase).toBe('failed');
  });

  it("leaves out a cluster's target once its cluster leaves the list, and lists a target with no cluster always", () => {
    const { result, rerender } = renderProviderHooks();
    pushTargets(
      targetAdded({ id: 't1', clusterID: 'id-prod', label: 'prod' }),
      targetAdded({ id: 't2', clusterID: null, label: 'account' }),
    );
    pushIncidents(incidentAdded({ id: 'i1', targetID: 't1' }), incidentAdded({ id: 'i2', targetID: 't2' }));
    bookmarkBoth();
    rerender();
    expect(result.current.targets?.map((t) => t.id)).toEqual(['t2', 't1']);

    state.clusters = [];
    rerender();
    expect(result.current.targets?.map((t) => t.id)).toEqual(['t2']);
    expect(result.current.incidents?.map((i) => i.id)).toEqual(['i2']);
  });

  it('keeps the last row of a frame whose item is null, and folds each change by id', () => {
    const { result, rerender } = renderProviderHooks();
    pushTargets(targetAdded({ id: 't1', clusterID: 'id-prod', label: 'prod' }));
    bookmarkBoth();
    pushTargets(
      { type: 'Modified', target: monitorTargetRecord({ id: 't1', clusterID: 'id-prod', label: 'renamed' }) },
      { type: 'Modified', id: 't1', target: null },
    );
    pushIncidents({ type: 'Added', id: 'i1', incident: null });
    rerender();
    expect(result.current.targets?.map((t) => t.label)).toEqual(['renamed']);
    expect(result.current.incidents).toEqual([]);
  });

  it("returns one target's incidents, open first by severity then newest start, then ended by newest last sighting", () => {
    const { result, rerender } = renderProviderHooks('t1');
    pushTargets(targetAdded({ id: 't1', clusterID: 'id-prod' }), targetAdded({ id: 't2', clusterID: null }));
    pushIncidents(
      incidentAdded({
        id: 'ended-old',
        targetID: 't1',
        open: false,
        lastSeenAt: '2026-11-01T00:00:00Z',
        lastEndReason: 'Resolved',
      }),
      incidentAdded({
        id: 'info',
        targetID: 't1',
        severity: 'Info',
        lastStartedAt: '2026-11-05T00:00:00Z',
      }),
      incidentAdded({
        id: 'warning-old',
        targetID: 't1',
        severity: 'Warning',
        lastStartedAt: '2026-11-02T00:00:00Z',
      }),
      incidentAdded({
        id: 'ended-new',
        targetID: 't1',
        open: false,
        lastSeenAt: '2026-11-03T00:00:00Z',
        lastEndReason: 'Stale',
      }),
      incidentAdded({
        id: 'warning-new',
        targetID: 't1',
        severity: 'Warning',
        lastStartedAt: '2026-11-04T00:00:00Z',
      }),
      incidentAdded({
        id: 'critical',
        targetID: 't1',
        severity: 'Critical',
        lastStartedAt: '2026-11-01T00:00:00Z',
      }),
      incidentAdded({ id: 'elsewhere', targetID: 't2' }),
    );
    bookmarkBoth();
    rerender();
    expect(result.current.incidents?.map((i) => i.id)).toEqual([
      'critical',
      'warning-new',
      'warning-old',
      'info',
      'ended-new',
      'ended-old',
    ]);
  });

  it('keeps the signals by name', () => {
    const { result } = renderProviderHooks();
    expect(result.current.signals.get('kubernetes.crash_loop')?.label).toBe('Crash loop');
  });

  it('keeps no signals until the list answers', () => {
    state.signals = undefined;
    const { result } = renderProviderHooks();
    expect(result.current.signals.size).toBe(0);
  });

  it('refuses to work outside its provider', () => {
    expect(() => renderHook(() => useMonitorTargets())).toThrow(/inside <IncidentsProvider>/);
    expect(() => renderHook(() => useMonitorTargetEnabledSet())).toThrow(/inside <IncidentsProvider>/);
  });
});

describe('the list order', () => {
  it('puts an ended incident with no last sighting after those with one', () => {
    const { result, rerender } = renderProviderHooks();
    pushTargets({ type: 'Added', target: monitorTargetRecord({ id: 't1', clusterID: 'id-prod' }) });
    pushIncidents(
      {
        type: 'Added',
        incident: incidentRecord({ id: 'unseen', open: false, lastSeenAt: null, lastEndReason: 'Stopped' }),
      },
      {
        type: 'Added',
        incident: incidentRecord({
          id: 'seen',
          open: false,
          lastSeenAt: '2026-11-01T00:00:00Z',
          lastEndReason: 'Stopped',
        }),
      },
    );
    bookmarkBoth();
    rerender();
    expect(result.current.incidents?.map((i) => i.id)).toEqual(['seen', 'unseen']);
  });
});

describe('useIncidentOccurrenceEventFeed', () => {
  it('opens no feed without an incident, and an unshared one for an incident', () => {
    const { rerender } = renderHook(({ id }) => useIncidentOccurrenceEventFeed(id), {
      initialProps: { id: undefined as string | undefined },
    });
    const call = () => useFoldedSubscriptionMock.mock.lastCall!;
    expect(call()[0]).toMatchObject({ pause: true });

    rerender({ id: 'i1' });
    expect(call()[0]).toMatchObject({ pause: false, variables: { incidentID: 'i1' } });
    expect(call()[2]).toEqual({ unshared: true });
  });

  it('holds back its occurrences until its own Bookmark, ordered by seq whatever their starts', () => {
    const { result, rerender } = renderHook(() => useIncidentOccurrenceEventFeed('i1'));
    pushOccurrences(
      occurrenceFrame({ id: 'o1', seq: 1, startedAt: '2026-11-05T00:00:00Z' }),
      occurrenceFrame({ id: 'o2', seq: 2, startedAt: '2026-11-01T00:00:00Z' }),
    );
    rerender();
    expect(result.current.snapshotComplete).toBe(false);

    pushOccurrences(occurrenceBookmark('i1'));
    rerender();
    expect(result.current.snapshotComplete).toBe(true);
    expect(result.current.occurrences.map((o) => o.seq)).toEqual([2, 1]);

    pushOccurrences(occurrenceFrame({ id: 'o2', seq: 2, endedAt: '2026-11-02T00:00:00Z', endReason: 'Resolved' }));
    rerender();
    expect(result.current.occurrences.map((o) => o.endReason)).toEqual(['Resolved', null]);
  });

  it("drops another incident's frames, its Bookmark included, and shows none of the last incident's", () => {
    const { result, rerender } = renderHook(({ id }) => useIncidentOccurrenceEventFeed(id), {
      initialProps: { id: 'i1' },
    });
    pushOccurrences(occurrenceFrame({ id: 'o1', incidentID: 'i1' }), occurrenceBookmark('i1'));
    rerender({ id: 'i2' });
    expect(result.current.occurrences).toEqual([]);
    expect(result.current.snapshotComplete).toBe(false);

    pushOccurrences(occurrenceFrame({ id: 'o9', incidentID: 'i1' }), occurrenceBookmark('i1'));
    rerender({ id: 'i2' });
    expect(result.current.occurrences).toEqual([]);
    expect(result.current.snapshotComplete).toBe(false);

    pushOccurrences(occurrenceBookmark('i2'));
    rerender({ id: 'i2' });
    expect(result.current.snapshotComplete).toBe(true);
  });

  it('keeps the newest 100', () => {
    const { result, rerender } = renderHook(() => useIncidentOccurrenceEventFeed('i1'));
    pushOccurrences(
      ...Array.from({ length: 101 }, (_, i) => occurrenceFrame({ id: `o${i + 1}`, seq: i + 1 })),
      occurrenceBookmark('i1'),
    );
    rerender();
    expect(result.current.occurrences).toHaveLength(100);
    expect(result.current.occurrences.at(-1)?.seq).toBe(2);
  });
});

describe('targetStatus', () => {
  it('says off alone for a target that is off, whatever its last reading', () => {
    expect(targetStatus(monitorTargetRecord({ enabled: false, readState: 'Failed' }))).toEqual({ kind: 'off' });
  });

  it('names each reason a failed reading gave, once', () => {
    const target = monitorTargetRecord({
      readState: 'Failed',
      unknownSignals: [
        { name: 'a', reason: 'PermissionDenied' },
        { name: 'b', reason: 'PermissionDenied' },
        { name: 'c', reason: 'Unavailable' },
      ],
    });
    expect(targetStatus(target)).toEqual({ kind: 'failed', reasons: ['PermissionDenied', 'Unavailable'] });
  });

  it('says a target was never read', () => {
    expect(targetStatus(monitorTargetRecord({ readState: 'NeverRead' }))).toEqual({ kind: 'never-read' });
  });

  it('names the signals a partial reading could not judge', () => {
    const unknownSignals = [{ name: 'a', reason: 'NotReady' as const }];
    expect(targetStatus(monitorTargetRecord({ readState: 'Partial', unknownSignals }))).toEqual({
      kind: 'partial',
      unknownSignals,
    });
  });

  it('says nothing of a target that is on and judged everything', () => {
    expect(targetStatus(monitorTargetRecord({ readState: 'Ok' }))).toBeNull();
  });
});

describe('incidentState', () => {
  it('reads an open incident from its newest start', () => {
    expect(incidentState(incidentRecord({ lastStartedAt: '2026-11-01T00:00:00Z' }))).toEqual({
      label: 'Started',
      at: '2026-11-01T00:00:00Z',
    });
  });

  it('reads Resolved only for an incident that resolved, and Last seen for one stopped or stale', () => {
    const ended = { open: false, lastSeenAt: '2026-11-02T00:00:00Z' };
    expect(incidentState(incidentRecord({ ...ended, lastEndReason: 'Resolved' })).label).toBe('Resolved, last seen');
    expect(incidentState(incidentRecord({ ...ended, lastEndReason: 'Stale' }))).toEqual({
      label: 'Last seen',
      at: '2026-11-02T00:00:00Z',
    });
    expect(incidentState(incidentRecord({ ...ended, lastEndReason: 'Stopped' })).label).toBe('Last seen');
  });
});

describe('useIncidentTriage', () => {
  const pick = { model: { providerID: 'anthropic', id: 'claude' }, effort: 'high' };

  it('asks for the triage and holds the incident in flight until the mutation answers', async () => {
    let answer!: (result: unknown) => void;
    // The one mock answers every mutation of this module.
    sendEnabled.mockReturnValueOnce(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    const { result } = renderHook(() => useIncidentTriage(), { wrapper });

    act(() => void result.current.triage('i1', pick, false));
    act(() => void result.current.triage('i1', pick, false));
    expect(sendEnabled).toHaveBeenCalledTimes(1);
    expect(sendEnabled).toHaveBeenCalledWith(
      { id: 'i1', providerID: 'anthropic', modelID: 'claude', effort: 'high', always: false },
      SHOWS_OWN_ERROR,
    );
    expect(result.current.sending).toEqual(new Set(['i1']));

    await act(async () => answer({}));
    expect(result.current.sending).toEqual(new Set());
    expect(result.current.errors).toEqual(new Map());
  });

  it('keeps a refusal until the incident’s next press, and sends no effort for a model with none', async () => {
    sendEnabled.mockResolvedValueOnce({ error: { graphQLErrors: [{ message: 'Validation error' }], message: 'x' } });
    const { result } = renderHook(() => useIncidentTriage(), { wrapper });

    await act(async () => result.current.triage('i1', pick, false));
    expect(result.current.errors).toEqual(new Map([['i1', 'Validation error']]));

    sendEnabled.mockResolvedValueOnce({});
    await act(async () => result.current.triage('i1', { ...pick, effort: '' }, true));
    expect(sendEnabled).toHaveBeenLastCalledWith(
      { id: 'i1', providerID: 'anthropic', modelID: 'claude', effort: null, always: true },
      SHOWS_OWN_ERROR,
    );
    expect(result.current.errors).toEqual(new Map());
  });

  it('keeps a refusal while no dialog is drawn', async () => {
    let answer!: (result: unknown) => void;
    sendEnabled.mockReturnValueOnce(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    let request!: IncidentTriageRequest;
    function Triage() {
      request = useIncidentTriage();
      return null;
    }
    const { rerender } = render(
      <IncidentsProvider>
        <Triage />
      </IncidentsProvider>,
    );

    act(() => void request.triage('i1', pick, false));
    rerender(<IncidentsProvider>{null}</IncidentsProvider>);
    await act(async () => answer({ error: { graphQLErrors: [{ message: 'Validation error' }], message: 'x' } }));
    rerender(
      <IncidentsProvider>
        <Triage />
      </IncidentsProvider>,
    );
    expect(request.errors).toEqual(new Map([['i1', 'Validation error']]));
  });
});

describe('useMonitoringTriageModel', () => {
  it('is undefined until the first frame, then the setting as each frame has it, null while off', () => {
    const { result, rerender } = renderHook(() => useMonitoringTriageModel());
    expect(result.current).toEqual({ setting: undefined, live: false });

    push('MonitoringTriageModelStateWatch', 'monitoringTriageModelStateWatch', null);
    rerender();
    expect(result.current).toEqual({ setting: null, live: true });
    const model = { providerID: 'anthropic', modelID: 'claude', effort: 'high' };
    push('MonitoringTriageModelStateWatch', 'monitoringTriageModelStateWatch', model);
    rerender();
    expect(result.current).toEqual({ setting: model, live: true });
  });
});

describe('useMonitoringTriageModelOff', () => {
  it('unsets the model, and keeps a refusal until the next write', async () => {
    const { result } = renderHook(() => useMonitoringTriageModelOff(), { wrapper });
    sendEnabled.mockResolvedValueOnce({ error: { graphQLErrors: [{ message: 'Validation error' }], message: 'x' } });
    await act(async () => result.current.turnOff());
    expect(sendEnabled).toHaveBeenLastCalledWith({ model: null }, SHOWS_OWN_ERROR);
    expect(result.current.error).toBe('Validation error');

    sendEnabled.mockResolvedValueOnce({});
    await act(async () => result.current.turnOff());
    expect(result.current.error).toBeNull();
  });

  it('keeps a refusal while no Settings tab is drawn', async () => {
    let answer!: (result: unknown) => void;
    sendEnabled.mockReturnValueOnce(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    let off!: MonitoringTriageModelOff;
    function TurnOff() {
      off = useMonitoringTriageModelOff();
      return null;
    }
    const { rerender } = render(
      <IncidentsProvider>
        <TurnOff />
      </IncidentsProvider>,
    );

    act(() => void off.turnOff());
    rerender(<IncidentsProvider>{null}</IncidentsProvider>);
    await act(async () => answer({ error: { graphQLErrors: [{ message: 'Validation error' }], message: 'x' } }));
    rerender(
      <IncidentsProvider>
        <TurnOff />
      </IncidentsProvider>,
    );
    expect(off.error).toBe('Validation error');
  });
});

describe('useMonitorTargetEnabledSet', () => {
  // A mutation answer the test releases.
  function staged() {
    let answer!: (result: unknown) => void;
    sendEnabled.mockReturnValueOnce(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    return (result: unknown = {}) => act(async () => answer(result));
  }
  const refused = (message: string) => ({ error: { graphQLErrors: [{ message }], message } });

  it('sends the switch and holds the target in flight until the mutation answers', async () => {
    const answer = staged();
    const { result } = renderHook(() => useMonitorTargetEnabledSet(), { wrapper });

    act(() => void result.current.set('t1', false));
    expect(sendEnabled).toHaveBeenCalledWith({ id: 't1', enabled: false }, SHOWS_OWN_ERROR);
    expect(result.current.changing).toEqual(new Set(['t1']));

    await answer();
    expect(result.current.changing).toEqual(new Set());
  });

  it('sends nothing for a target already in flight', async () => {
    const answer = staged();
    const { result } = renderHook(() => useMonitorTargetEnabledSet(), { wrapper });

    act(() => {
      void result.current.set('t1', false);
      void result.current.set('t1', true);
    });
    expect(sendEnabled).toHaveBeenCalledTimes(1);

    await answer();
    sendEnabled.mockResolvedValueOnce({});
    await act(() => result.current.set('t1', true));
    expect(sendEnabled).toHaveBeenCalledTimes(2);
  });

  it("keeps a refusal on its own target until that target's next press", async () => {
    sendEnabled.mockResolvedValueOnce(refused('Record not found')).mockResolvedValueOnce(refused('Unreachable'));
    const { result } = renderHook(() => useMonitorTargetEnabledSet(), { wrapper });

    await act(() => result.current.set('t1', false));
    await act(() => result.current.set('t2', false));
    expect(result.current.errors).toEqual(
      new Map([
        ['t1', 'Record not found'],
        ['t2', 'Unreachable'],
      ]),
    );

    const answer = staged();
    act(() => void result.current.set('t1', false));
    expect(result.current.errors).toEqual(new Map([['t2', 'Unreachable']]));
    // An answer that took brings back no refusal.
    await answer();
    expect(result.current.errors).toEqual(new Map([['t2', 'Unreachable']]));
  });

  it('keeps a switch in flight and its refusal while no switch is drawn', async () => {
    const answer = staged();
    let enabledSet!: MonitorTargetEnabledSet;
    function Switches() {
      enabledSet = useMonitorTargetEnabledSet();
      return null;
    }
    const { rerender } = render(
      <IncidentsProvider>
        <Switches />
      </IncidentsProvider>,
    );

    act(() => void enabledSet.set('t1', false));
    rerender(<IncidentsProvider>{null}</IncidentsProvider>);
    rerender(
      <IncidentsProvider>
        <Switches />
      </IncidentsProvider>,
    );
    expect(enabledSet.changing).toEqual(new Set(['t1']));
    act(() => void enabledSet.set('t1', false));
    expect(sendEnabled).toHaveBeenCalledTimes(1);

    rerender(<IncidentsProvider>{null}</IncidentsProvider>);
    await answer(refused('Unreachable'));
    rerender(
      <IncidentsProvider>
        <Switches />
      </IncidentsProvider>,
    );
    expect(enabledSet.changing).toEqual(new Set());
    expect(enabledSet.errors).toEqual(new Map([['t1', 'Unreachable']]));
  });

  it('keeps the same set across renders', () => {
    const { result, rerender } = renderHook(() => useMonitorTargetEnabledSet(), { wrapper });
    const { set } = result.current;
    rerender();
    expect(result.current.set).toBe(set);
  });
});

describe('incidentOf', () => {
  const kept = incidentRecord({ id: 'i1' });

  const gone = (id: string) => id === 'gone';
  const unknown = () => false;

  it('is the incident the id names', () => {
    expect(incidentOf({ incidents: [kept], absent: unknown }, 'i1')).toBe(kept);
  });

  it('is null only once the reads say it is gone', () => {
    expect(incidentOf({ incidents: [kept], absent: gone }, 'gone')).toBeNull();
    expect(incidentOf({ incidents: [kept], absent: unknown }, 'gone')).toBeUndefined();
    expect(incidentOf({ incidents: null, absent: unknown }, 'i1')).toBeUndefined();
  });

  it('is undefined for no id', () => {
    expect(incidentOf({ incidents: [kept], absent: gone }, null)).toBeUndefined();
  });
});
