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

import { act, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect, useSyncExternalStore } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Incident, IncidentOccurrence, IncidentsRead, MonitorTarget } from '@/lib/incidents';
import { incidentRecord, monitorTargetRecord, occurrenceRecord } from '@/test-utils';

// The provider's hooks are its own test's; here they answer from `state`, and the
// feed records which incident it was asked for.
const { state, feedFor, markIncidentRead } = vi.hoisted(() => ({
  state: {
    targets: null as MonitorTarget[] | null,
    incidents: null as Incident[] | null,
    occurrences: [] as IncidentOccurrence[],
    occurrencesPhase: 'live',
    windowClusterID: undefined as string | undefined,
    reconnecting: false,
    // Whether the clusters list has landed, and whether its read failed before it did.
    whole: true,
    clustersFailed: false,
    // Whether a monitoring watch failed before its Bookmark.
    watchFailed: false,
    // Ids the reads cannot yet say are gone: a list one rests on is not live.
    undecided: [] as string[],
  },
  feedFor: vi.fn(),
  markIncidentRead: vi.fn(),
}));

// The hooks read `state` through a store, so a change re-renders its readers as the
// provider's would.
const { listeners } = vi.hoisted(() => ({ listeners: new Set<() => void>() }));
let version = 0;
function useStateVersion() {
  return useSyncExternalStore(
    (onChange) => {
      listeners.add(onChange);
      return () => listeners.delete(onChange);
    },
    () => version,
  );
}
function update(change: Partial<typeof state>) {
  Object.assign(state, change);
  act(() => {
    version += 1;
    listeners.forEach((notify) => notify());
  });
}
vi.mock('@/lib/incidents', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/incidents')>()),
  useMonitorTargets: () => {
    useStateVersion();
    return state.targets;
  },
  useIncidents: (targetID?: string): IncidentsRead => {
    useStateVersion();
    const incidents =
      targetID === undefined ? state.incidents : (state.incidents?.filter((i) => i.targetID === targetID) ?? null);
    const held = state.reconnecting ? 'reconnecting' : 'live';
    // The targets' and incidents' reads alone, as the provider's: a clusters failure is not theirs.
    let listPhase: IncidentsRead['phase'] = incidents === null ? 'connecting' : held;
    if (state.watchFailed) listPhase = 'failed';
    let phase = listPhase;
    if (state.clustersFailed) phase = 'failed';
    else if (!state.whole && phase === 'live') phase = 'connecting';
    // Per id, as the provider's: a verdict can land while the joined list is null.
    return {
      incidents,
      whole: state.whole,
      phase,
      listPhase,
      absent: (id) => !state.reconnecting && !state.undecided.includes(id),
    };
  },
  useMonitorSignals: () => new Map(),
  useIncidentOccurrenceEventFeed: (incidentID: string | undefined) => {
    feedFor(incidentID);
    return { occurrences: incidentID ? state.occurrences : [], phase: state.occurrencesPhase };
  },
}));
vi.mock('@/lib/active-cluster', () => ({ useActiveCluster: () => ({ clusterID: state.windowClusterID }) }));
vi.mock('@/lib/notifications', () => ({ useMarkIncidentNotificationsRead: markIncidentRead }));
// The triage section is its own test's.
vi.mock('./triage', () => ({ IncidentTriageSection: () => null }));

const { DialogProvider, useDialog } = await import('@/lib/dialog');
const { IncidentsDialog } = await import('./dialog');

const prod = monitorTargetRecord({ id: 't-prod', clusterID: 'id-prod', label: 'prod' });
const dev = monitorTargetRecord({ id: 't-dev', clusterID: 'id-dev', label: 'dev' });
const onProd = incidentRecord({ id: 'i-prod', targetID: 't-prod', subjectLabel: 'Deployment default/web' });
const onDev = incidentRecord({ id: 'i-dev', targetID: 't-dev', subjectLabel: 'Deployment default/api' });
const account = monitorTargetRecord({ id: 't-account', clusterID: null, label: 'account' });
const onAccount = incidentRecord({ id: 'i-account', targetID: 't-account', subjectLabel: 'Account default/key' });

function Harness({ on }: { on?: string }) {
  const { openDialog, activeDialog, closeDialog } = useDialog();
  useEffect(() => openDialog('incidents', on), [openDialog, on]);
  return activeDialog === 'incidents' && <IncidentsDialog open onOpenChange={() => closeDialog()} />;
}

// Mounts the dialog as the app does, through its exit animation, with a way to close
// it from inside a test's batch.
function MountedHarness({ on }: { on?: string }) {
  const { openDialog, activeDialog, mountedDialog, closeDialog } = useDialog();
  useEffect(() => openDialog('incidents', on), [openDialog, on]);
  return (
    <>
      <button type="button" onClick={closeDialog}>
        Close from host
      </button>
      {mountedDialog === 'incidents' && (
        <IncidentsDialog open={activeDialog === 'incidents'} onOpenChange={() => closeDialog()} />
      )}
    </>
  );
}

const tree = (on?: string) => (
  <DialogProvider>
    <Harness on={on} />
  </DialogProvider>
);

function renderDialog(on?: string) {
  const view = render(tree(on));
  return {
    ...view,
    rerenderOn: (next?: string) => view.rerender(tree(next)),
  };
}

// Renders the dialog and waits for its open, which the harness makes in an effect.
async function openIncidentsDialog(on?: string) {
  const view = renderDialog(on);
  await screen.findByRole('dialog', { name: 'Incidents' });
  return view;
}

// Renders the dialog as the app mounts it, and returns the host's close.
async function openMountedIncidentsDialog(on?: string) {
  render(
    <DialogProvider>
      <MountedHarness on={on} />
    </DialogProvider>,
  );
  await screen.findByRole('dialog', { name: 'Incidents' });
  return screen.getByRole('button', { name: 'Close from host', hidden: true });
}

const rows = () => within(screen.getByRole('list', { name: 'Incidents' })).queryAllByRole('button');
const filter = () => screen.getByRole('combobox', { name: 'Target' });

beforeEach(() => {
  vi.clearAllMocks();
  state.targets = [dev, prod];
  state.incidents = [onProd, onDev];
  state.occurrences = [];
  state.occurrencesPhase = 'live';
  state.windowClusterID = 'id-prod';
  state.reconnecting = false;
  state.whole = true;
  state.clustersFailed = false;
  state.watchFailed = false;
  state.undecided = [];
});

describe('IncidentsDialog', () => {
  it("opens filtered to its window's cluster's target, with nothing selected", async () => {
    await openIncidentsDialog();
    expect(filter()).toHaveTextContent('prod');
    expect(rows().map((r) => r.textContent)).toEqual([expect.stringContaining('Deployment default/web')]);
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();
  });

  it('opens on All targets in a window with no cluster target', async () => {
    state.windowClusterID = undefined;
    await openIncidentsDialog();
    expect(filter()).toHaveTextContent('All targets');
    expect(rows()).toHaveLength(2);
  });

  it('opens on an incident filtered to its target, whichever cluster the window is on', async () => {
    await openIncidentsDialog('i-dev');
    expect(filter()).toHaveTextContent('dev');
    expect(rows()[0]).toHaveAttribute('aria-pressed', 'true');
    expect(feedFor).toHaveBeenLastCalledWith('i-dev');
  });

  it('marks the notifications of the incident it draws read, and of no other', async () => {
    await openIncidentsDialog('i-dev');
    expect(markIncidentRead).toHaveBeenCalledWith('i-dev');
    expect(markIncidentRead).not.toHaveBeenCalledWith('i-prod');
  });

  it("opens on its window's filter, with nothing selected, when no incident has the id it was opened on", async () => {
    await openIncidentsDialog('i-gone');
    expect(filter()).toHaveTextContent('prod');
    expect(rows()[0]).toHaveAttribute('aria-pressed', 'false');
  });

  it('says Loading, and lists nothing, before the snapshots', async () => {
    state.targets = null;
    state.incidents = null;
    renderDialog();
    expect(await screen.findByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByRole('list', { name: 'Incidents' })).not.toBeInTheDocument();
  });

  it("says Nothing found under its target's line", async () => {
    state.incidents = [];
    state.targets = [{ ...prod, readState: 'Failed', unknownSignals: [{ name: 'x', reason: 'PermissionDenied' }] }];
    await openIncidentsDialog();
    expect(screen.getByText(/cannot be read: access denied/)).toBeInTheDocument();
    expect(screen.getByText('Nothing found')).toBeInTheDocument();
  });

  it('draws the clusterless incident it opened on alone while the clusters load, then while they failed', async () => {
    update({ whole: false, targets: [account], incidents: [onAccount] });
    await openIncidentsDialog('i-account');
    expect(screen.getByText('The other incidents are loading…')).toBeInTheDocument();
    expect(screen.getByRole('region', { name: 'Incident' })).toHaveTextContent('Account default/key');
    expect(feedFor).toHaveBeenLastCalledWith('i-account');
    expect(markIncidentRead).toHaveBeenCalledWith('i-account');
    expect(screen.queryByRole('combobox', { name: 'Target' })).not.toBeInTheDocument();
    expect(screen.queryByRole('list', { name: 'Incidents' })).not.toBeInTheDocument();

    update({ clustersFailed: true });
    expect(screen.getByText('The incidents could not be loaded.')).toBeInTheDocument();
    expect(screen.getByRole('region', { name: 'Incident' })).toHaveTextContent('Account default/key');
  });

  it('keeps the incident it opened on drawn when the clusters land and the panes open', async () => {
    update({ whole: false, targets: [account], incidents: [onAccount] });
    await openIncidentsDialog('i-account');
    update({ whole: true, targets: [account, dev, prod], incidents: [onProd, onDev, onAccount] });
    expect(filter()).toHaveTextContent('account');
    expect(rows()[0]).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByRole('region', { name: 'Incident' })).toHaveTextContent('Account default/key');
  });

  it('draws only Loading, or that the incidents could not be loaded, while the lists lack the clusters', async () => {
    update({ whole: false, targets: [account], incidents: [onAccount] });
    await openIncidentsDialog();
    expect(screen.getByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByRole('combobox', { name: 'Target' })).not.toBeInTheDocument();

    update({ clustersFailed: true });
    expect(screen.getByText('The incidents could not be loaded.')).toBeInTheDocument();
    expect(screen.queryByRole('list', { name: 'Incidents' })).not.toBeInTheDocument();
  });

  it('keeps drawing a selected clusterless incident through a refused clusters replay', async () => {
    const user = userEvent.setup();
    update({ targets: [account, dev, prod], incidents: [onProd, onDev, onAccount] });
    await openIncidentsDialog();
    await user.click(filter());
    await user.click(await screen.findByRole('option', { name: 'account' }));
    await user.click(rows()[0]);

    update({ whole: false, clustersFailed: true, targets: [account], incidents: [onAccount], undecided: ['i-prod'] });
    expect(screen.getByText('The incidents could not be loaded.')).toBeInTheDocument();
    expect(screen.getByRole('region', { name: 'Incident' })).toHaveTextContent('Account default/key');

    update({
      whole: true,
      clustersFailed: false,
      targets: [account, dev, prod],
      incidents: [onProd, onDev, onAccount],
    });
    expect(filter()).toHaveTextContent('account');
    expect(rows()[0]).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByRole('region', { name: 'Incident' })).toHaveTextContent('Account default/key');
  });

  it('says the incidents could not be loaded when a monitoring watch failed while the clusters connect', async () => {
    update({ whole: false, watchFailed: true, targets: null, incidents: null });
    await openIncidentsDialog();
    expect(screen.getByText('The incidents could not be loaded.')).toBeInTheDocument();
    expect(screen.queryByText(/clusters could not/)).not.toBeInTheDocument();
  });

  it('keeps the filter the user picks through a refused clusters replay', async () => {
    const user = userEvent.setup();
    await openIncidentsDialog();
    await user.click(filter());
    await user.click(await screen.findByRole('option', { name: 'dev' }));

    // The refused replay holds no clusters list, so every cluster's target and incident
    // leaves the lists, though the reads cannot say they are gone.
    update({ whole: false, clustersFailed: true, targets: [], incidents: [], undecided: ['i-prod', 'i-dev'] });
    expect(screen.getByText('The incidents could not be loaded.')).toBeInTheDocument();
    expect(screen.queryByRole('combobox', { name: 'Target' })).not.toBeInTheDocument();

    update({ whole: true, clustersFailed: false, targets: [dev, prod], incidents: [onProd, onDev], undecided: [] });
    expect(filter()).toHaveTextContent('dev');
    expect(rows().map((r) => r.textContent)).toEqual([expect.stringContaining('Deployment default/api')]);
  });

  it('shows a line per target on All targets', async () => {
    state.windowClusterID = undefined;
    state.targets = [
      { ...dev, enabled: false },
      { ...prod, readState: 'NeverRead' },
    ];
    await openIncidentsDialog();
    expect(screen.getByText(/Monitoring is off for/)).toBeInTheDocument();
    expect(screen.getByText(/has not been read yet/)).toBeInTheDocument();
  });

  it('drops the filter and the selection at once when their target leaves, cancelling the feed', async () => {
    await openIncidentsDialog('i-prod');
    expect(feedFor).toHaveBeenLastCalledWith('i-prod');

    // The cluster's delete hides its target; the incident's own Deleted is held back.
    // The detail unmounts, which cancels its feed: nothing asks for it again.
    feedFor.mockClear();
    update({ targets: [dev], incidents: [onDev] });
    expect(filter()).toHaveTextContent('All targets');
    expect(rows()[0]).toHaveAttribute('aria-pressed', 'false');
    expect(screen.queryByRole('region', { name: 'Incident' })).not.toBeInTheDocument();
    expect(feedFor).not.toHaveBeenCalled();
  });

  it('keeps what the user picked through a reconnect', async () => {
    const user = userEvent.setup();
    await openIncidentsDialog('i-prod');
    await user.click(filter());
    await user.click(await screen.findByRole('option', { name: 'All targets' }));
    await user.click(rows()[1]);

    // The provider holds its lists through a reconnect.
    update({ reconnecting: true });
    update({ reconnecting: false });
    expect(filter()).toHaveTextContent('All targets');
    expect(rows()[1]).toHaveAttribute('aria-pressed', 'true');
  });

  it('hides the detail of a selection the picked filter leaves out', async () => {
    const user = userEvent.setup();
    await openIncidentsDialog('i-prod');
    await user.click(filter());
    await user.click(await screen.findByRole('option', { name: 'dev' }));
    expect(screen.queryByRole('region', { name: 'Incident' })).not.toBeInTheDocument();
  });

  it('closes the detail when its incident is deleted', async () => {
    renderDialog('i-prod');
    await screen.findByRole('region', { name: 'Incident' });
    update({ incidents: [onDev] });
    expect(screen.queryByRole('region', { name: 'Incident' })).not.toBeInTheDocument();
  });

  it("lists every target's incidents on All targets, and selects the one pressed", async () => {
    const user = userEvent.setup();
    await openIncidentsDialog();
    await user.click(filter());
    await user.click(await screen.findByRole('option', { name: 'All targets' }));
    expect(rows()).toHaveLength(2);

    await user.click(rows()[1]);
    expect(rows()[1]).toHaveAttribute('aria-pressed', 'true');
    expect(feedFor).toHaveBeenLastCalledWith('i-dev');
  });

  it('marks an incident from a server its target no longer reaches, and reads a stale one as Last seen', async () => {
    state.incidents = [
      incidentRecord({
        id: 'old',
        targetID: 't-prod',
        targetUID: 'uid-old',
        open: false,
        lastSeenAt: '2026-11-01T00:00:00Z',
        lastEndReason: 'Stale',
      }),
    ];
    await openIncidentsDialog();
    expect(rows()[0]).toHaveTextContent('On a server this target no longer reaches');
    expect(rows()[0]).toHaveTextContent(/Last seen/);
    expect(rows()[0]).not.toHaveTextContent(/Resolved/);
  });

  it('marks an incident its triage dismissed and keeps it listed', async () => {
    const triage = incidentRecord().triage;
    state.incidents = [
      incidentRecord({ id: 'dismissed', targetID: 't-prod', triage: { ...triage, state: 'Done', verdict: 'Dismiss' } }),
      incidentRecord({
        id: 'attention',
        targetID: 't-prod',
        triage: { ...triage, state: 'Done', verdict: 'Attention' },
      }),
    ];
    await openIncidentsDialog();
    expect(rows()).toHaveLength(2);
    expect(rows()[0]).toHaveTextContent('Dismissed by triage');
    expect(rows()[1]).not.toHaveTextContent('Dismissed by triage');
  });

  it('draws a subject label, its attributes and an occurrence detail as visible text', async () => {
    state.incidents = [
      incidentRecord({
        id: 'i-prod',
        targetID: 't-prod',
        subjectLabel: 'Deployment default/‮web',
        subjectAttributes: [{ label: 'name', value: 'we\u001b[31mb' }],
      }),
    ];
    state.occurrences = [occurrenceRecord({ detail: [{ label: 'reason', value: 'Crash​Loop' }] })];
    renderDialog('i-prod');
    const detail = await screen.findByRole('region', { name: 'Incident' });
    expect(within(detail).getByText('\\u{202E}')).toBeInTheDocument();
    expect(within(detail).getByText('\\u{1B}')).toBeInTheDocument();
    expect(within(detail).getByText('\\u{200B}')).toBeInTheDocument();
  });

  it('lists occurrences by seq, says ongoing or how one ended, and says when it shows the newest 100', async () => {
    state.incidents = [{ ...onProd, occurrenceCount: 140 }];
    state.occurrences = [
      occurrenceRecord({ id: 'o2', seq: 2, startedAt: '2026-11-01T00:00:00Z' }),
      occurrenceRecord({
        id: 'o1',
        seq: 1,
        startedAt: '2026-11-02T00:00:00Z',
        endedAt: '2026-11-02T00:05:00Z',
        endReason: 'Stopped',
      }),
    ];
    renderDialog('i-prod');
    const detail = await screen.findByRole('region', { name: 'Incident' });
    const items = within(within(detail).getByRole('list', { name: 'Occurrences' })).getAllByRole('listitem');
    expect(items.map((i) => i.textContent)).toEqual([
      expect.stringMatching(/#2.*ongoing/),
      expect.stringMatching(/#1.*5m.*Stopped/),
    ]);
    expect(detail).toHaveTextContent('Showing the newest 100 of 140 occurrences.');
  });

  it('spells out an occurrence start it cannot read', async () => {
    state.occurrences = [occurrenceRecord({ startedAt: 'soon\u202e' })];
    renderDialog('i-prod');
    const detail = await screen.findByRole('region', { name: 'Incident' });
    expect(within(within(detail).getByRole('list', { name: 'Occurrences' })).getByRole('listitem')).toHaveTextContent(
      'soon\\u{202E}',
    );
  });

  it('says how long an ended occurrence lasted when it carries no end reason', async () => {
    state.occurrences = [occurrenceRecord({ endedAt: '2026-11-01T00:02:00Z', endReason: null })];
    renderDialog('i-prod');
    const detail = await screen.findByRole('region', { name: 'Incident' });
    expect(within(within(detail).getByRole('list', { name: 'Occurrences' })).getByRole('listitem')).toHaveTextContent(
      /#1.*2m$/,
    );
  });

  it('shows the detail loading until its Bookmark', async () => {
    state.occurrencesPhase = 'connecting';
    renderDialog('i-prod');
    const detail = await screen.findByRole('region', { name: 'Incident' });
    expect(within(detail).getByText('Loading occurrences…')).toBeInTheDocument();
  });

  it('says the occurrences could not be loaded when the feed is refused before its Bookmark', async () => {
    state.occurrencesPhase = 'failed';
    renderDialog('i-prod');
    const detail = await screen.findByRole('region', { name: 'Incident' });
    expect(within(detail).getByText('The occurrences could not be loaded.')).toBeInTheDocument();
    expect(within(detail).queryByText('Loading occurrences…')).not.toBeInTheDocument();
  });

  it('selects the incident of an open that arrives while it is open', async () => {
    const { rerenderOn } = await openIncidentsDialog('i-prod');
    expect(screen.getByRole('button', { name: /default\/web/, pressed: true })).toBeInTheDocument();
    rerenderOn('i-dev');
    await act(async () => {});
    expect(filter()).toHaveTextContent('dev');
    expect(screen.getByRole('button', { name: /default\/api/, pressed: true })).toBeInTheDocument();
  });

  it('selects a pressed incident the held lists lack once the live lists bring it', async () => {
    const { rerenderOn } = await openIncidentsDialog('i-prod');
    update({ reconnecting: true });
    rerenderOn('i-new');
    await act(async () => {});
    expect(filter()).toHaveTextContent('prod');
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();

    const fresh = incidentRecord({ id: 'i-new', targetID: 't-dev', subjectLabel: 'Deployment default/jobs' });
    update({ reconnecting: false, incidents: [onProd, onDev, fresh] });
    expect(filter()).toHaveTextContent('dev');
    expect(screen.getByRole('button', { name: /default\/jobs/, pressed: true })).toBeInTheDocument();
  });

  it('opens on an incident the held lists hold, or on none, at once while they are held', async () => {
    const { rerenderOn } = await openIncidentsDialog('i-prod');
    update({ reconnecting: true });
    rerenderOn('i-dev');
    await act(async () => {});
    expect(filter()).toHaveTextContent('dev');
    expect(screen.getByRole('button', { name: /default\/api/, pressed: true })).toBeInTheDocument();

    rerenderOn(undefined);
    await act(async () => {});
    update({ reconnecting: false });
    expect(filter()).toHaveTextContent('prod');
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();
  });

  it('drops a pressed incident once the live lists lack it too', async () => {
    const { rerenderOn } = await openIncidentsDialog('i-prod');
    update({ reconnecting: true });
    rerenderOn('i-gone');
    await act(async () => {});
    update({ reconnecting: false });

    update({ reconnecting: true });
    const late = incidentRecord({ id: 'i-gone', targetID: 't-dev', subjectLabel: 'Deployment default/jobs' });
    update({ reconnecting: false, incidents: [onProd, onDev, late] });
    expect(filter()).toHaveTextContent('prod');
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();
  });

  it('selects a pressed incident the live lists lack and then bring in the same batch', async () => {
    const { rerenderOn } = await openIncidentsDialog('i-prod');
    update({ reconnecting: true });
    rerenderOn('i-new');
    await act(async () => {});

    const fresh = incidentRecord({ id: 'i-new', targetID: 't-dev', subjectLabel: 'Deployment default/jobs' });
    act(() => {
      update({ reconnecting: false });
      update({ incidents: [onProd, onDev, fresh] });
    });
    expect(filter()).toHaveTextContent('dev');
    expect(screen.getByRole('button', { name: /default\/jobs/, pressed: true })).toBeInTheDocument();
    expect(markIncidentRead).toHaveBeenCalledWith('i-new');
  });

  it('waits on an incident the lists lack while the reads cannot say it is gone, and selects it when the row arrives', async () => {
    state.undecided = ['i-awaited'];
    await openIncidentsDialog('i-awaited');
    expect(filter()).toHaveTextContent('prod');
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();

    const fresh = incidentRecord({ id: 'i-awaited', targetID: 't-dev', subjectLabel: 'Deployment default/jobs' });
    update({ undecided: [], incidents: [onProd, onDev, fresh] });
    expect(filter()).toHaveTextContent('dev');
    expect(screen.getByRole('button', { name: /default\/jobs/, pressed: true })).toBeInTheDocument();
  });

  it('keeps the incident the user picks while it waits, when the awaited row arrives', async () => {
    const user = userEvent.setup();
    state.undecided = ['i-awaited'];
    await openIncidentsDialog('i-awaited');
    await user.click(rows()[0]);

    const fresh = incidentRecord({ id: 'i-awaited', targetID: 't-prod', subjectLabel: 'Deployment default/jobs' });
    update({ undecided: [], incidents: [onProd, onDev, fresh] });
    expect(screen.getByRole('button', { name: /default\/web/, pressed: true })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /default\/jobs/, pressed: false })).toBeInTheDocument();
    expect(markIncidentRead).not.toHaveBeenCalledWith('i-awaited');
  });

  it('keeps the filter the user picks while it waits, when the awaited row arrives', async () => {
    const user = userEvent.setup();
    state.undecided = ['i-awaited'];
    await openIncidentsDialog('i-awaited');
    await user.click(filter());
    await user.click(await screen.findByRole('option', { name: 'dev' }));

    const fresh = incidentRecord({ id: 'i-awaited', targetID: 't-prod', subjectLabel: 'Deployment default/jobs' });
    update({ undecided: [], incidents: [onProd, onDev, fresh] });
    expect(filter()).toHaveTextContent('dev');
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();
    expect(markIncidentRead).not.toHaveBeenCalledWith('i-awaited');
  });

  it("filters to the awaited incident's target when the same update drops the filter's target", async () => {
    state.undecided = ['i-awaited'];
    await openIncidentsDialog('i-awaited');
    expect(filter()).toHaveTextContent('prod');

    const fresh = incidentRecord({ id: 'i-awaited', targetID: 't-dev', subjectLabel: 'Deployment default/jobs' });
    update({ undecided: [], targets: [dev], incidents: [onDev, fresh] });
    expect(filter()).toHaveTextContent('dev');
    expect(screen.getByRole('button', { name: /default\/jobs/, pressed: true })).toBeInTheDocument();
  });

  it('does not take an incident it dropped as absent again after its lists are lost and return', async () => {
    await openIncidentsDialog('i-gone');
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();

    update({ incidents: null });
    expect(screen.getByText('Loading…')).toBeInTheDocument();

    const late = incidentRecord({ id: 'i-gone', targetID: 't-dev', subjectLabel: 'Deployment default/jobs' });
    update({ incidents: [onProd, onDev, late] });
    expect(filter()).toHaveTextContent('prod');
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();
  });

  it('keeps the incident the user picks when the same batch loses a list', async () => {
    state.undecided = ['i-awaited', 'i-prod'];
    await openIncidentsDialog('i-awaited');
    act(() => {
      rows()[0].click();
      update({ incidents: null });
    });
    expect(screen.getByText('Loading…')).toBeInTheDocument();

    const fresh = incidentRecord({ id: 'i-awaited', targetID: 't-prod', subjectLabel: 'Deployment default/jobs' });
    update({ undecided: [], incidents: [onProd, onDev, fresh] });
    expect(screen.getByRole('button', { name: /default\/web/, pressed: true })).toBeInTheDocument();
    expect(markIncidentRead).not.toHaveBeenCalledWith('i-awaited');
  });

  it('keeps the filter the user picks when the same batch loses a list', async () => {
    const user = userEvent.setup();
    state.undecided = ['i-awaited'];
    await openIncidentsDialog('i-awaited');
    await user.click(filter());
    const devOption = await screen.findByRole('option', { name: 'dev' });
    act(() => {
      devOption.click();
      update({ incidents: null });
    });
    expect(screen.getByText('Loading…')).toBeInTheDocument();

    const fresh = incidentRecord({ id: 'i-awaited', targetID: 't-prod', subjectLabel: 'Deployment default/jobs' });
    update({ undecided: [], incidents: [onProd, onDev, fresh] });
    expect(filter()).toHaveTextContent('dev');
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();
    expect(markIncidentRead).not.toHaveBeenCalledWith('i-awaited');
  });

  it('drops an incident the reads know absent while a list is missing', async () => {
    state.undecided = ['i-awaited'];
    await openIncidentsDialog('i-awaited');
    update({ targets: null, incidents: null });
    update({ undecided: [] });
    expect(screen.getByText('Loading…')).toBeInTheDocument();

    const late = incidentRecord({ id: 'i-awaited', targetID: 't-dev', subjectLabel: 'Deployment default/jobs' });
    update({ targets: [dev, prod], incidents: [onProd, onDev, late] });
    expect(filter()).toHaveTextContent('prod');
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();
    expect(markIncidentRead).not.toHaveBeenCalledWith('i-awaited');
  });

  it('marks nothing read when it closes as the awaited row arrives', async () => {
    state.undecided = ['i-awaited'];
    const close = await openMountedIncidentsDialog('i-awaited');

    const fresh = incidentRecord({ id: 'i-awaited', targetID: 't-dev', subjectLabel: 'Deployment default/jobs' });
    act(() => {
      close.click();
      update({ undecided: [], incidents: [onProd, onDev, fresh] });
    });
    expect(markIncidentRead).not.toHaveBeenCalledWith('i-awaited');
  });

  it('marks nothing read for a row pressed in the batch that closes it', async () => {
    const close = await openMountedIncidentsDialog();
    act(() => {
      rows()[0].click();
      close.click();
    });
    expect(markIncidentRead).not.toHaveBeenCalledWith('i-prod');
  });

  it('marks nothing read for a drawn detail its lists return in the batch that closes it', async () => {
    const close = await openMountedIncidentsDialog();
    act(() => rows()[0].click());
    expect(markIncidentRead).toHaveBeenCalledWith('i-prod');
    markIncidentRead.mockClear();

    update({ undecided: ['i-prod'], incidents: null });
    act(() => {
      close.click();
      update({ undecided: [], incidents: [onProd, onDev] });
    });
    expect(markIncidentRead).not.toHaveBeenCalled();
  });

  it('keeps a selection a whole list lacks while the reads cannot say it is gone, and draws it once held', async () => {
    const user = userEvent.setup();
    await openIncidentsDialog();
    await user.click(rows()[0]);
    update({ undecided: ['i-prod'], incidents: null });
    update({ incidents: [onDev] });
    expect(screen.queryByRole('region', { name: 'Incident' })).not.toBeInTheDocument();

    update({ undecided: [], incidents: [onProd, onDev] });
    expect(rows()[0]).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByRole('region', { name: 'Incident' })).toBeInTheDocument();
  });

  it('draws no detail, and marks nothing read, for a selection the picked filter hides', async () => {
    const user = userEvent.setup();
    await openIncidentsDialog();
    await user.click(rows()[0]);
    update({ undecided: ['i-prod'], incidents: null });
    update({ incidents: [onDev] });
    await user.click(filter());
    await user.click(await screen.findByRole('option', { name: 'dev' }));
    markIncidentRead.mockClear();

    update({ undecided: [], incidents: [onProd, onDev] });
    expect(screen.queryByRole('region', { name: 'Incident' })).not.toBeInTheDocument();
    expect(markIncidentRead).not.toHaveBeenCalled();

    // Widening the filter shows the selection again.
    await user.click(filter());
    await user.click(await screen.findByRole('option', { name: 'All targets' }));
    expect(screen.getByRole('button', { name: /default\/web/, pressed: true })).toBeInTheDocument();
    expect(markIncidentRead).toHaveBeenCalledWith('i-prod');
  });

  it('drops a selection the reads know absent while a list is missing', async () => {
    const user = userEvent.setup();
    await openIncidentsDialog();
    await user.click(rows()[0]);
    update({ targets: null, incidents: null });
    update({ targets: [dev, prod], incidents: [onProd, onDev] });
    expect(rows()[0]).toHaveAttribute('aria-pressed', 'false');
    expect(screen.getByText('Select an incident to see its occurrences.')).toBeInTheDocument();
  });

  it('keeps a selection the reads cannot yet say of while a list is missing', async () => {
    const user = userEvent.setup();
    await openIncidentsDialog();
    await user.click(rows()[0]);
    update({ undecided: ['i-prod'], targets: null, incidents: null });
    update({ undecided: [], targets: [dev, prod], incidents: [onProd, onDev] });
    expect(rows()[0]).toHaveAttribute('aria-pressed', 'true');
  });

  it("reopens after a close on its window's filter, with nothing selected", async () => {
    const user = userEvent.setup();
    const { rerenderOn } = await openIncidentsDialog('i-dev');
    await user.keyboard('{Escape}');
    rerenderOn(undefined);
    await act(async () => {});
    expect(filter()).toHaveTextContent('prod');
    expect(rows()[0]).toHaveAttribute('aria-pressed', 'false');
  });
});
