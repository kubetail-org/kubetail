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

import { act, renderHook, waitFor } from '@testing-library/react';
import { type ReactNode, useReducer } from 'react';
import { CombinedError } from 'urql';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';
import type { Incident, IncidentsRead } from '@/lib/incidents';
import type { Notification } from '@/lib/notifications';
import { incidentDestination, incidentRecord, mockTauriCore, notificationRecord } from '@/test-utils';

// Stand in for useFoldedSubscription: keep each operation's reducer and accumulator, and
// fold frames through the reducer directly, redrawing its consumer.
type Fold = {
  reduce: { (prev: unknown, frames: unknown[]): unknown; restart?: (last: unknown) => unknown };
  acc: unknown;
  options: unknown;
  redraw: () => void;
  connected?: boolean;
  error?: CombinedError;
};
const { folds, useFoldedSubscriptionMock, sends, listenMock, openDialog, state } = vi.hoisted(() => ({
  folds: new Map<string, Fold>(),
  useFoldedSubscriptionMock: vi.fn(),
  sends: new Map<string, ReturnType<typeof vi.fn>>(),
  listenMock: vi.fn(),
  openDialog: vi.fn(),
  // `undecided`: the incidents the reads cannot say are gone: a list one rests on is not live.
  // `clustersFailed`: the clusters read failed, so the lists are not whole.
  state: { incidents: null as Incident[] | null, undecided: new Set<string>(), clustersFailed: false },
}));
const { invokeMock, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());
vi.mock('@tauri-apps/api/webviewWindow', () => ({ getCurrentWebviewWindow: () => ({ listen: listenMock }) }));
vi.mock('@/lib/dialog', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/dialog')>()),
  useDialogHost: () => ({ openDialog }),
}));
vi.mock('@/lib/incidents', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/incidents')>()),
  useIncidents: (): IncidentsRead => {
    const listPhase: IncidentsRead['phase'] = state.incidents === null ? 'connecting' : 'live';
    const phase = state.clustersFailed ? 'failed' : listPhase;
    return {
      incidents: state.incidents,
      whole: !state.clustersFailed,
      phase,
      listPhase,
      absent: (id) => state.incidents !== null && !state.undecided.has(id),
    };
  },
}));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
type Doc = { definitions: { name?: { value: string } }[] };
const operationName = (query: Doc) => query.definitions[0].name!.value;
vi.mock('urql', async (importOriginal) => ({
  ...(await importOriginal<typeof import('urql')>()),
  useMutation: (query: Doc) => [{}, sends.get(operationName(query))],
}));

const { phaseOf } = await import('@/lib/graphql/use-folded-subscription');
const {
  NotificationsProvider,
  incidentIDOf,
  loudestUnread,
  countUnread,
  summaryLine,
  unreadLine,
  useMarkIncidentNotificationsRead,
  useNotificationMarkAllRead,
  useNotificationMarkRead,
  useNotifications,
  useNotificationSettings,
  useNotificationsPhase,
  useOpenNotificationDetails,
  useOSNotificationPress,
  usePressedNotificationDetails,
  useUnreadNotifications,
} = await import('./notifications');

const refused = new CombinedError({
  graphQLErrors: [{ message: 'refused', extensions: { code: 'KUBETAIL_VALIDATION_ERROR' } }],
});

beforeEach(() => {
  folds.clear();
  vi.clearAllMocks();
  state.incidents = null;
  state.undecided = new Set();
  state.clustersFailed = false;
  invokeMock.mockResolvedValue(null);
  listenMock.mockResolvedValue(() => {});
  for (const name of [
    'NotificationMarkRead',
    'NotificationMarkAllRead',
    'NotificationOSEnabledSet',
    'NotificationRetentionDaysSet',
  ]) {
    sends.set(name, vi.fn().mockResolvedValue({}));
  }
  useFoldedSubscriptionMock.mockImplementation((args: { query: Doc }, reduce, options) => {
    const name = operationName(args.query);
    const [, redraw] = useReducer((n: number) => n + 1, 0);
    const fold: Fold = folds.get(name) ?? { reduce, acc: undefined, options, redraw };
    fold.reduce = reduce;
    fold.redraw = redraw;
    folds.set(name, fold);
    const connected = fold.connected ?? true;
    const { error } = fold;
    return { data: fold.acc, connected, error, phase: phaseOf(reduce, fold.acc, { connected, error }), generation: 1 };
  });
});

const wrapper = ({ children }: { children: ReactNode }) => <NotificationsProvider>{children}</NotificationsProvider>;

function push(operation: string, field: string, ...frames: unknown[]) {
  const fold = folds.get(operation)!;
  act(() => {
    fold.acc = fold.reduce(
      fold.acc,
      frames.map((frame) => ({ [field]: frame })),
    );
    fold.redraw();
  });
}
const pushNotifications = (...frames: unknown[]) =>
  push('NotificationCollectionWatch', 'notificationCollectionWatch', ...frames);
function added(over: Partial<Notification>) {
  const notification = notificationRecord(over);
  return { type: 'Added', id: notification.id, notification };
}
const bookmark = { type: 'Bookmark', notification: null };

describe('useNotifications', () => {
  it('is null until the Bookmark, then every notification newest first, by createdAt then id', () => {
    const { result } = renderHook(() => useNotifications(), { wrapper });
    pushNotifications(
      added({ id: 'a', createdAt: '2026-11-01T00:00:00Z' }),
      added({ id: 'c', createdAt: '2026-11-02T00:00:00Z' }),
      added({ id: 'b', createdAt: '2026-11-02T00:00:00Z' }),
    );
    expect(result.current).toBeNull();
    pushNotifications(bookmark);
    expect(result.current!.map((n) => n.id)).toEqual(['c', 'b', 'a']);
  });

  it('holds the last map through a reconnect, until the new snapshot lands', () => {
    const { result } = renderHook(() => useNotifications(), { wrapper });
    pushNotifications(added({ id: 'a' }), bookmark);
    act(() => {
      const fold = folds.get('NotificationCollectionWatch')!;
      fold.acc = fold.reduce.restart!(fold.acc);
      fold.redraw();
    });
    pushNotifications(added({ id: 'b' }));
    expect(result.current!.map((n) => n.id)).toEqual(['a']);
    pushNotifications(bookmark);
    expect(result.current!.map((n) => n.id)).toEqual(['b']);
  });

  it('gives its read as failed, not loading, when it is refused before the Bookmark', () => {
    const { result } = renderHook(() => ({ notifications: useNotifications(), phase: useNotificationsPhase() }), {
      wrapper,
    });
    expect(result.current).toEqual({ notifications: null, phase: 'connecting' });
    act(() => {
      const fold = folds.get('NotificationCollectionWatch')!;
      fold.error = refused;
      fold.redraw();
    });
    expect(result.current).toEqual({ notifications: null, phase: 'failed' });
  });

  it('is shared through the provider alone', () => {
    expect(() => renderHook(() => useNotifications())).toThrow(/NotificationsProvider/);
    expect(() => renderHook(() => useNotificationMarkRead())).toThrow(/NotificationsProvider/);
    expect(() => renderHook(() => useOSNotificationPress())).toThrow(/NotificationsProvider/);
  });
});

describe('useUnreadNotifications', () => {
  it('is null until the Bookmark, then counts the unread in all and by severity', () => {
    const { result } = renderHook(() => useUnreadNotifications(), { wrapper });
    pushNotifications(
      added({ id: 'c', severity: 'Critical' }),
      added({ id: 'w', severity: 'Warning' }),
      added({ id: 'i', severity: 'Info' }),
      added({ id: 'r', severity: 'Critical', readAt: '2026-11-03T00:00:00Z' }),
    );
    expect(result.current).toBeNull();
    pushNotifications(bookmark);
    expect(result.current).toEqual({ total: 3, critical: 1, warning: 1, info: 1 });
  });
});

describe('countUnread', () => {
  it('counts the unread alone, in all and by severity', () => {
    expect(
      countUnread([
        notificationRecord({ id: 'c', severity: 'Critical' }),
        notificationRecord({ id: 'i', severity: 'Info' }),
        notificationRecord({ id: 'r', severity: 'Warning', readAt: '2026-11-03T00:00:00Z' }),
      ]),
    ).toEqual({ total: 2, critical: 1, warning: 0, info: 1 });
  });
});

describe('summaryLine', () => {
  it('names the unread total and each severity with any, and says when there are none', () => {
    expect(summaryLine({ total: 4, critical: 1, warning: 0, info: 3 })).toBe('4 unread · 1 critical · 3 info');
    expect(summaryLine({ total: 2, critical: 0, warning: 2, info: 0 })).toBe('2 unread · 2 warning');
    expect(summaryLine({ total: 0, critical: 0, warning: 0, info: 0 })).toBe('No unread notifications');
  });
});

describe('unreadLine', () => {
  it('names the unread total alone, and says when there are none', () => {
    expect(unreadLine({ total: 4, critical: 1, warning: 0, info: 3 })).toBe('4 unread');
    expect(unreadLine({ total: 0, critical: 0, warning: 0, info: 0 })).toBe('No unread notifications');
  });
});

describe('loudestUnread', () => {
  it('is the loudest severity among the unread, or null with none', () => {
    expect(loudestUnread({ total: 4, critical: 1, warning: 0, info: 3 })).toBe('Critical');
    expect(loudestUnread({ total: 4, critical: 0, warning: 1, info: 3 })).toBe('Warning');
    expect(loudestUnread({ total: 3, critical: 0, warning: 0, info: 3 })).toBe('Info');
    expect(loudestUnread({ total: 0, critical: 0, warning: 0, info: 0 })).toBeNull();
  });
});

describe('incidentIDOf', () => {
  it('is the incident a destination names, or null for none', () => {
    expect(incidentIDOf(notificationRecord({ destination: incidentDestination('i9') }))).toBe('i9');
    expect(incidentIDOf(notificationRecord({ destination: null }))).toBeNull();
  });
});

describe('useNotificationMarkRead', () => {
  it('sends the notification’s id, and holds its refusal', async () => {
    sends.get('NotificationMarkRead')!.mockResolvedValue({ error: refused });
    const { result } = renderHook(() => useNotificationMarkRead(), { wrapper });
    await act(() => result.current.markRead('a'));
    expect(sends.get('NotificationMarkRead')).toHaveBeenCalledWith({ id: 'a' });
    expect(result.current.errors.get('a')).toBeTruthy();
  });
});

describe('useNotificationMarkAllRead', () => {
  it('sends the mutation, and holds its refusal until the next send', async () => {
    const send = sends.get('NotificationMarkAllRead')!;
    send.mockResolvedValueOnce({ error: refused });
    const { result } = renderHook(() => useNotificationMarkAllRead(), { wrapper });
    await act(() => result.current.markAllRead());
    expect(send).toHaveBeenCalledTimes(1);
    expect(result.current.error).toBeTruthy();
    await act(() => result.current.markAllRead());
    expect(result.current.error).toBeNull();
    expect(result.current.sending).toBe(false);
  });
});

describe('useMarkIncidentNotificationsRead', () => {
  it('marks read each unread notification that leads to the incident, and no other', () => {
    renderHook(() => useMarkIncidentNotificationsRead('i1'), { wrapper });
    pushNotifications(
      added({ id: 'mine', destination: incidentDestination('i1') }),
      added({ id: 'read', destination: incidentDestination('i1'), readAt: '2026-11-03T00:00:00Z' }),
      added({ id: 'other', destination: incidentDestination('i2') }),
      added({ id: 'none', destination: null }),
      bookmark,
    );
    const send = sends.get('NotificationMarkRead')!;
    expect(send).toHaveBeenCalledTimes(1);
    expect(send).toHaveBeenCalledWith({ id: 'mine' });
  });

  it('sends each once while the incident is drawn, so a refused one is not resent on the next frame', async () => {
    sends.get('NotificationMarkRead')!.mockResolvedValue({ error: refused });
    const { rerender } = renderHook(({ id }) => useMarkIncidentNotificationsRead(id), {
      wrapper,
      initialProps: { id: 'i1' },
    });
    pushNotifications(added({ id: 'mine', destination: incidentDestination('i1') }), bookmark);
    pushNotifications(added({ id: 'other', destination: incidentDestination('i2') }));
    const send = sends.get('NotificationMarkRead')!;
    expect(send).toHaveBeenCalledTimes(1);

    await act(async () => {}); // the refusal lands
    rerender({ id: 'i2' });
    expect(send).toHaveBeenLastCalledWith({ id: 'other' });
    await act(async () => {});
    rerender({ id: 'i1' });
    expect(send).toHaveBeenCalledTimes(3);
  });

  it('sends nothing before the snapshot', () => {
    renderHook(() => useMarkIncidentNotificationsRead('i1'), { wrapper });
    pushNotifications(added({ id: 'mine', destination: incidentDestination('i1') }));
    expect(sends.get('NotificationMarkRead')).not.toHaveBeenCalled();
  });
});

describe('useNotificationSettings', () => {
  it('is undefined until the first frame, then each frame, on a stream of its own', () => {
    const { result } = renderHook(() => useNotificationSettings());
    expect(result.current.settings).toBeUndefined();
    expect(result.current.live).toBe(false);
    expect(folds.get('NotificationSettingsStateWatch')!.options).toEqual({ unshared: true });
    push('NotificationSettingsStateWatch', 'notificationSettingsStateWatch', { osEnabled: false, retentionDays: 7 });
    expect(result.current.settings).toEqual({ osEnabled: false, retentionDays: 7 });
    expect(result.current.live).toBe(true);
  });

  it('is not live while the watch reconnects', () => {
    const { result, rerender } = renderHook(() => useNotificationSettings());
    push('NotificationSettingsStateWatch', 'notificationSettingsStateWatch', { osEnabled: true, retentionDays: 30 });
    folds.get('NotificationSettingsStateWatch')!.connected = false;
    rerender();
    expect(result.current.settings).toEqual({ osEnabled: true, retentionDays: 30 });
    expect(result.current.live).toBe(false);
  });

  it('sends each setting by its own mutation alone, and holds each refusal apart', async () => {
    sends.get('NotificationRetentionDaysSet')!.mockResolvedValue({ error: refused });
    const { result } = renderHook(() => useNotificationSettings());
    await act(() => result.current.osEnabled.run(false));
    expect(sends.get('NotificationOSEnabledSet')).toHaveBeenCalledWith({ enabled: false }, SHOWS_OWN_ERROR);
    expect(sends.get('NotificationRetentionDaysSet')).not.toHaveBeenCalled();

    await act(() => result.current.retentionDays.run(400));
    expect(sends.get('NotificationRetentionDaysSet')).toHaveBeenCalledWith({ days: 400 }, SHOWS_OWN_ERROR);
    expect(sends.get('NotificationOSEnabledSet')).toHaveBeenCalledTimes(1);
    expect(result.current.retentionDays.error).toBeTruthy();
    expect(result.current.osEnabled.error).toBeNull();
  });
});

describe('an OS notification press', () => {
  // The host's answers to os_notification_press_take, in turn; null once none waits.
  const pressesWaiting = (...presses: ({ notificationID: string | null } | null)[]) =>
    invokeMock.mockImplementation((cmd: string) =>
      Promise.resolve(cmd === 'os_notification_press_take' ? (presses.shift() ?? null) : undefined),
    );
  const press = () =>
    renderHook(() => ({ outcome: useOSNotificationPress(), ...usePressedNotificationDetails() }), { wrapper });
  const taken = () => waitFor(() => expect(invokeMock).toHaveBeenCalledWith('os_notification_press_take'));
  const incidentsLand = (incidents: Incident[], rerender: () => void) => {
    state.incidents = incidents;
    rerender();
  };

  it('waits on a cold start for the notifications and the incidents, then opens the Incidents dialog once', async () => {
    pressesWaiting({ notificationID: 'n1' });
    const { result, rerender } = press();
    await taken();
    expect(listenMock).toHaveBeenCalledWith('os-notification-press-waiting', expect.any(Function));
    pushNotifications(added({ id: 'n1', destination: incidentDestination('i1') }), bookmark);
    expect(result.current.outcome).toBeNull();

    incidentsLand([incidentRecord({ id: 'i1' })], rerender);
    expect(result.current.outcome).toEqual({ kind: 'incident', incidentID: 'i1' });
    await waitFor(() => expect(openDialog).toHaveBeenCalledWith('incidents', 'i1'));
    rerender();
    expect(openDialog).toHaveBeenCalledTimes(1);
    expect(sends.get('NotificationMarkRead')).not.toHaveBeenCalled();
  });

  it('opens the inbox for a notification the live map lacks', async () => {
    pressesWaiting({ notificationID: 'gone' });
    const { result } = press();
    await taken();
    pushNotifications(added({ id: 'n1' }), bookmark);
    await waitFor(() => expect(openDialog).toHaveBeenCalledWith('notifications'));
    expect(result.current.outcome).toEqual({ kind: 'inbox' });
    expect(result.current.details).toBeNull();
  });

  it('waits for a notification a list that is not live lacks, then opens the inbox once it is', async () => {
    pressesWaiting({ notificationID: 'gone' });
    const { result, rerender } = press();
    await taken();
    // A held list lacks whatever was raised since.
    folds.get('NotificationCollectionWatch')!.connected = false;
    pushNotifications(added({ id: 'n1' }), bookmark);
    expect(result.current.outcome).toBeNull();

    folds.get('NotificationCollectionWatch')!.connected = true;
    rerender();
    expect(result.current.outcome).toEqual({ kind: 'inbox' });
  });

  it('waits on an incident the reads cannot say is gone, then opens the details', async () => {
    state.undecided = new Set(['i-new']);
    pressesWaiting({ notificationID: 'n1' });
    const { result, rerender } = press();
    await taken();
    pushNotifications(added({ id: 'n1', destination: incidentDestination('i-new') }), bookmark);
    incidentsLand([], rerender);
    expect(result.current.outcome).toBeNull();

    state.undecided = new Set();
    rerender();
    expect(result.current.outcome).toEqual({ kind: 'details', notificationID: 'n1' });
  });

  it('opens the Incidents dialog on an incident listed while the clusters read is failed', async () => {
    state.clustersFailed = true;
    pressesWaiting({ notificationID: 'n1' });
    const { result, rerender } = press();
    await taken();
    pushNotifications(added({ id: 'n1', destination: incidentDestination('i-clusterless') }), bookmark);
    incidentsLand([incidentRecord({ id: 'i-clusterless' })], rerender);
    expect(result.current.outcome).toEqual({ kind: 'incident', incidentID: 'i-clusterless' });
    await waitFor(() => expect(openDialog).toHaveBeenCalledWith('incidents', 'i-clusterless'));
  });

  it("waits on a cluster's incident the lists lack while the clusters read is failed", async () => {
    state.clustersFailed = true;
    state.undecided = new Set(['i-cluster']);
    pressesWaiting({ notificationID: 'n1' });
    const { result, rerender } = press();
    await taken();
    pushNotifications(added({ id: 'n1', destination: incidentDestination('i-cluster') }), bookmark);
    incidentsLand([incidentRecord({ id: 'i-clusterless' })], rerender);
    expect(result.current.outcome).toBeNull();
  });

  it('opens the details of a deleted incident while the clusters read is failed', async () => {
    state.clustersFailed = true;
    state.undecided = new Set(['i-cluster']);
    pressesWaiting({ notificationID: 'n1' });
    const { result, rerender } = press();
    await taken();
    pushNotifications(added({ id: 'n1', destination: incidentDestination('i-deleted') }), bookmark);
    incidentsLand([incidentRecord({ id: 'i-clusterless' })], rerender);
    expect(result.current.outcome).toEqual({ kind: 'details', notificationID: 'n1' });
  });

  it('opens the details of one whose incident is gone while another is unread', async () => {
    state.undecided = new Set(['i-other']);
    pressesWaiting({ notificationID: 'n1' });
    const { result, rerender } = press();
    await taken();
    pushNotifications(added({ id: 'n1', destination: incidentDestination('i-gone') }), bookmark);
    incidentsLand([], rerender);
    expect(result.current.outcome).toEqual({ kind: 'details', notificationID: 'n1' });
  });

  it('opens the inbox with the details of one whose incident the live lists lack, and lets them go', async () => {
    pressesWaiting({ notificationID: 'n1' });
    const { result, rerender } = press();
    await taken();
    pushNotifications(added({ id: 'n1', destination: incidentDestination('i-gone') }), bookmark);
    incidentsLand([], rerender);
    await waitFor(() => expect(openDialog).toHaveBeenCalledWith('notifications'));
    expect(result.current.details).toEqual({ kind: 'details', notificationID: 'n1' });
    expect(openDialog).toHaveBeenCalledTimes(1);

    act(() => result.current.releaseDetails());
    expect(result.current.details).toBeNull();
  });

  it('opens the details of one with no destination without waiting for the incidents', async () => {
    pressesWaiting({ notificationID: 'n1' });
    const { result } = press();
    await taken();
    pushNotifications(added({ id: 'n1', destination: null }), bookmark);
    expect(result.current.details).toEqual({ kind: 'details', notificationID: 'n1' });
  });

  it('opens the inbox at once on a press with no id, then takes each press it is told of', async () => {
    const unlisten = vi.fn();
    listenMock.mockResolvedValue(unlisten);
    pressesWaiting({ notificationID: null }, { notificationID: null });
    const { result, unmount } = press();
    await waitFor(() => expect(openDialog).toHaveBeenCalledTimes(1));
    const first = result.current.outcome;
    expect(first).toEqual({ kind: 'inbox' });

    const waiting = listenMock.mock.calls[0][1] as () => void;
    act(() => waiting());
    await waitFor(() => expect(openDialog).toHaveBeenNthCalledWith(2, 'notifications'));
    expect(result.current.outcome).not.toBe(first);

    unmount();
    expect(unlisten).toHaveBeenCalled();
  });

  it('opens the inbox on the details the popup asks for, as a press does, and lets them go', () => {
    const { result } = renderHook(
      () => ({
        outcome: useOSNotificationPress(),
        openDetails: useOpenNotificationDetails(),
        ...usePressedNotificationDetails(),
      }),
      { wrapper },
    );
    act(() => result.current.openDetails('n1'));
    expect(result.current.details).toEqual({ kind: 'details', notificationID: 'n1' });
    expect(openDialog).toHaveBeenCalledWith('notifications');
    expect(result.current.outcome).toBeNull();

    const first = result.current.details;
    act(() => result.current.openDetails('n1'));
    expect(result.current.details).not.toBe(first);

    act(() => result.current.releaseDetails());
    expect(result.current.details).toBeNull();
  });

  it('drops a listen that lands after the provider unmounts, and takes nothing', async () => {
    const unlisten = vi.fn();
    let land!: (fn: () => void) => void;
    listenMock.mockReturnValue(
      new Promise((resolve) => {
        land = resolve;
      }),
    );
    const { unmount } = press();
    await waitFor(() => expect(listenMock).toHaveBeenCalled());
    unmount();
    land(unlisten);
    await waitFor(() => expect(unlisten).toHaveBeenCalled());
    expect(invokeMock).not.toHaveBeenCalledWith('os_notification_press_take');
  });
});
