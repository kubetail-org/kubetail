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
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Incident, IncidentsRead } from '@/lib/incidents';
import type { FollowTarget, Notification } from '@/lib/notifications';
import { incidentDestination, incidentRecord, notificationRecord } from '@/test-utils';

const { state } = vi.hoisted(() => ({ state: { incidents: null as Incident[] | null, authoritative: true } }));
vi.mock('@/lib/incidents', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/incidents')>()),
  useIncidents: (): IncidentsRead => ({
    incidents: state.incidents,
    whole: true,
    phase: state.incidents === null ? 'connecting' : 'live',
    listPhase: state.incidents === null ? 'connecting' : 'live',
    absent: () => state.incidents !== null && state.authoritative,
  }),
}));

const { useFollowNotification } = await import('./follow');

const kept = notificationRecord({ id: 'kept', destination: incidentDestination('i1') });
const gone = notificationRecord({ id: 'gone', destination: incidentDestination('i-gone') });
const plain = notificationRecord({ id: 'plain', destination: null });

type Props = { notifications: Notification[] | null; onFollow: (target: FollowTarget) => void; active?: boolean };
const onFollow = vi.fn();
const follower = (notifications: Notification[] | null = [kept, gone, plain]) =>
  renderHook<ReturnType<typeof useFollowNotification>, Props>(
    (props) => useFollowNotification(props.notifications, props.onFollow, props.active ?? true),
    {
      initialProps: { notifications, onFollow },
    },
  );

beforeEach(() => {
  vi.clearAllMocks();
  state.incidents = [incidentRecord({ id: 'i1' })];
  state.authoritative = true;
});

describe('useFollowNotification', () => {
  it('follows an incident the lists hold to the Incidents dialog, and others to their details', () => {
    const { result } = follower();
    act(() => result.current.follow(kept));
    expect(onFollow).toHaveBeenLastCalledWith({ kind: 'incident', incidentID: 'i1' });
    act(() => result.current.follow(gone));
    expect(onFollow).toHaveBeenLastCalledWith({ kind: 'details', notificationID: 'gone' });
    act(() => result.current.follow(plain));
    expect(onFollow).toHaveBeenLastCalledWith({ kind: 'details', notificationID: 'plain' });
    expect(result.current.waitingID).toBeNull();
  });

  it('follows a row with no destination without waiting for the incidents', () => {
    state.incidents = null;
    const { result } = follower();
    act(() => result.current.follow(plain));
    expect(onFollow).toHaveBeenCalledWith({ kind: 'details', notificationID: 'plain' });
  });

  it('waits for the incidents before it decides a press, then follows once', () => {
    state.incidents = null;
    const { result, rerender } = follower();
    act(() => result.current.follow(kept));
    expect(result.current.waitingID).toBe('kept');
    expect(onFollow).not.toHaveBeenCalled();

    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender({ notifications: [kept, gone, plain], onFollow });
    expect(onFollow).toHaveBeenCalledTimes(1);
    expect(onFollow).toHaveBeenCalledWith({ kind: 'incident', incidentID: 'i1' });
    expect(result.current.waitingID).toBeNull();

    // A redraw with a new handler follows nothing again.
    const next = vi.fn();
    rerender({ notifications: [kept, gone, plain], onFollow: next });
    expect(next).not.toHaveBeenCalled();
  });

  it('follows to the details once the incidents land without its incident, never while they load', () => {
    state.incidents = null;
    const { result, rerender } = follower();
    act(() => result.current.follow(gone));
    expect(onFollow).not.toHaveBeenCalled();
    state.incidents = [];
    rerender({ notifications: [kept, gone, plain], onFollow });
    expect(onFollow).toHaveBeenCalledWith({ kind: 'details', notificationID: 'gone' });
  });

  it('drops a waiting press once a later press supersedes it', () => {
    state.incidents = null;
    const { result, rerender } = follower();
    act(() => result.current.follow(kept));
    act(() => result.current.follow(plain));
    expect(result.current.waitingID).toBeNull();
    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender({ notifications: [kept, gone, plain], onFollow });
    expect(onFollow).toHaveBeenCalledTimes(1);
    expect(onFollow).toHaveBeenCalledWith({ kind: 'details', notificationID: 'plain' });
  });

  it('drops a waiting press once its row leaves the list, though it comes back', () => {
    state.incidents = null;
    const { result, rerender } = follower();
    act(() => result.current.follow(kept));
    rerender({ notifications: [plain], onFollow });
    expect(result.current.waitingID).toBeNull();

    rerender({ notifications: [kept, gone, plain], onFollow });
    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender({ notifications: [kept, gone, plain], onFollow });
    expect(onFollow).not.toHaveBeenCalled();
  });

  it('drops a waiting press once it stops being active, and follows nothing', () => {
    state.incidents = null;
    const { result, rerender } = follower();
    act(() => result.current.follow(kept));
    rerender({ notifications: [kept, gone, plain], onFollow, active: false });
    expect(result.current.waitingID).toBeNull();

    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender({ notifications: [kept, gone, plain], onFollow, active: false });
    expect(onFollow).not.toHaveBeenCalled();
  });

  // The press waits until its row is known, though the incidents have landed.
  it('keeps waiting while the list is unknown, and follows once it is back', () => {
    state.incidents = null;
    const { result, rerender } = follower();
    act(() => result.current.follow(kept));
    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender({ notifications: null, onFollow });
    expect(result.current.waitingID).toBe('kept');
    expect(onFollow).not.toHaveBeenCalled();

    rerender({ notifications: [kept, gone, plain], onFollow });
    expect(onFollow).toHaveBeenCalledTimes(1);
    expect(onFollow).toHaveBeenCalledWith({ kind: 'incident', incidentID: 'i1' });
  });

  it('follows nothing for a pressed row gone before the incidents land', () => {
    state.incidents = null;
    const { result, rerender } = follower();
    act(() => result.current.follow(kept));
    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender({ notifications: [plain], onFollow });
    expect(onFollow).not.toHaveBeenCalled();
    expect(result.current.waitingID).toBeNull();
  });

  it('waits on an incident a list that is not authoritative lacks, then follows to the details', () => {
    state.authoritative = false;
    const { result, rerender } = follower();
    act(() => result.current.follow(gone));
    expect(onFollow).not.toHaveBeenCalled();
    expect(result.current.waitingID).toBe('gone');

    state.authoritative = true;
    rerender({ notifications: [kept, gone, plain], onFollow });
    expect(onFollow).toHaveBeenCalledExactlyOnceWith({ kind: 'details', notificationID: 'gone' });
  });
});
