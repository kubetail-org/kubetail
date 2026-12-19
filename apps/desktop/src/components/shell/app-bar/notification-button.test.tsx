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

import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { PAGE_SIZE } from '@/components/shell/notifications/list';
import type { Cluster } from '@/lib/clusters';
import type { Incident, IncidentsRead } from '@/lib/incidents';
import type { Notification, PressOutcome, UnreadNotifications } from '@/lib/notifications';
import { clusterRecord, incidentDestination, incidentRecord, notificationRecord } from '@/test-utils';

const { state, incidentsListeners, notificationsListeners, openDialog, openDetails, markRead, markAllRead } =
  vi.hoisted(() => ({
    state: {
      notifications: null as Notification[] | null,
      unread: null as UnreadNotifications | null,
      notificationsPhase: 'live',
      incidents: null as Incident[] | null,
      clusters: null as Cluster[] | null,
      allError: null as string | null,
      press: null as PressOutcome | null,
    },
    incidentsListeners: new Set<() => void>(),
    notificationsListeners: new Set<() => void>(),
    openDialog: vi.fn(),
    openDetails: vi.fn(),
    markRead: vi.fn(),
    markAllRead: vi.fn(),
  }));
vi.mock('@/lib/notifications', async (importOriginal) => {
  const { useSyncExternalStore } = await import('react');
  const subscribe = (listener: () => void) => {
    notificationsListeners.add(listener);
    return () => notificationsListeners.delete(listener);
  };
  return {
    ...(await importOriginal<typeof import('@/lib/notifications')>()),
    // Re-renders what reads it when `landNotifications` runs, as the real watch does.
    useNotifications: () => useSyncExternalStore(subscribe, () => state.notifications),
    useUnreadNotifications: () => state.unread,
    useNotificationsPhase: () => state.notificationsPhase,
    useNotificationMarkRead: () => ({ marking: new Set(), errors: new Map(), markRead }),
    useNotificationMarkAllRead: () => ({ sending: false, error: state.allError, markAllRead }),
    useOSNotificationPress: () => state.press,
    useOpenNotificationDetails: () => openDetails,
  };
});
vi.mock('@/lib/incidents', async (importOriginal) => {
  const { useSyncExternalStore } = await import('react');
  const subscribe = (listener: () => void) => {
    incidentsListeners.add(listener);
    return () => incidentsListeners.delete(listener);
  };
  return {
    ...(await importOriginal<typeof import('@/lib/incidents')>()),
    // Re-renders what reads it when `landIncidents` runs, as the real watch does.
    useIncidents: (): IncidentsRead => {
      const incidents = useSyncExternalStore(subscribe, () => state.incidents);
      return {
        incidents,
        whole: true,
        phase: incidents === null ? 'connecting' : 'live',
        listPhase: incidents === null ? 'connecting' : 'live',
        absent: () => incidents !== null,
      };
    },
  };
});
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: () => ({ clusters: state.clusters, phase: state.clusters === null ? 'connecting' : 'live' }),
}));
vi.mock('@/lib/dialog', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/dialog')>()),
  useDialog: () => ({ openDialog }),
}));

const { NotificationButton } = await import('./notification-button');

// Helpers -------------------------------------------------------------

const bell = () => screen.getByRole('button', { name: /unread|^Notifications$/ });
const dot = () => bell().querySelector('span[aria-hidden]');
const expectPopupGone = () =>
  waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).not.toBeInTheDocument());

async function openPopup() {
  render(<NotificationButton />);
  await userEvent.click(bell());
  return screen.findByRole('dialog', { name: 'Notifications' });
}

function landNotifications(notifications: Notification[]) {
  act(() => {
    state.notifications = notifications;
    notificationsListeners.forEach((listener) => listener());
  });
}

function landIncidents(incidents: Incident[]) {
  act(() => {
    state.incidents = incidents;
    incidentsListeners.forEach((listener) => listener());
  });
}

const toggle = (popup: HTMLElement, name: string | RegExp) =>
  within(within(popup).getByRole('group', { name: 'Show' })).getByRole('button', { name });

beforeEach(() => {
  vi.clearAllMocks();
  state.allError = null;
  state.press = null;
  state.clusters = null;
  state.notificationsPhase = 'live';
  state.notifications = [
    notificationRecord({ id: 'n1', title: 'Crash loop', destination: incidentDestination('i1') }),
    notificationRecord({ id: 'plain', title: 'Details alone', destination: null }),
    notificationRecord({ id: 'read', title: 'Already read', destination: null, readAt: '2026-11-02T00:00:00Z' }),
  ];
  state.unread = { total: 4, critical: 1, warning: 0, info: 3 };
  state.incidents = [incidentRecord({ id: 'i1' })];
});

// Tests ---------------------------------------------------------------

describe('NotificationButton', () => {
  it('draws no dot and no summary before the Bookmark, and its list as loading', async () => {
    state.notifications = null;
    state.unread = null;
    state.notificationsPhase = 'connecting';
    const popup = await openPopup();
    expect(bell()).toHaveAccessibleName('Notifications');
    expect(dot()).toBeNull();
    expect(within(popup).getByText('Loading…')).toBeInTheDocument();
    expect(toggle(popup, 'Unread')).toBeInTheDocument();
  });

  it('says in its list that the notifications could not be loaded when their read is refused', async () => {
    state.notifications = null;
    state.unread = null;
    state.notificationsPhase = 'failed';
    const popup = await openPopup();
    expect(within(popup).getByText('The notifications could not be loaded.')).toBeInTheDocument();
    expect(within(popup).queryByText('Loading…')).not.toBeInTheDocument();
  });

  it('dots the loudest unread severity, and says the summary as its label and tooltip', () => {
    const { rerender } = render(<NotificationButton />);
    expect(bell()).toHaveAccessibleName('4 unread · 1 critical · 3 info');
    expect(bell()).toHaveAttribute('title', '4 unread · 1 critical · 3 info');
    expect(dot()).toHaveClass('bg-destructive');

    state.unread = { total: 3, critical: 0, warning: 0, info: 3 };
    rerender(<NotificationButton />);
    expect(bell()).toHaveAccessibleName('3 unread · 3 info');
    expect(dot()).toHaveClass('bg-info');

    state.unread = { total: 1, critical: 0, warning: 1, info: 0 };
    rerender(<NotificationButton />);
    expect(dot()).toHaveClass('bg-warning');
  });

  it('draws no dot with nothing unread', () => {
    state.unread = { total: 0, critical: 0, warning: 0, info: 0 };
    render(<NotificationButton />);
    expect(bell()).toHaveAccessibleName('No unread notifications');
    expect(dot()).toBeNull();
  });

  it('heads the popup Notifications, and marks nothing as it opens and closes', async () => {
    const popup = await openPopup();
    expect(within(popup).getByText('Notifications')).toHaveClass('font-medium');
    await userEvent.keyboard('{Escape}');
    await expectPopupGone();
    expect(markRead).not.toHaveBeenCalled();
    expect(markAllRead).not.toHaveBeenCalled();
  });

  // Focus on its first control would open that control's tooltip, which takes the first Escape.
  it('takes focus itself, and closes on Escape with focus back on the bell', async () => {
    const popup = await openPopup();
    await waitFor(() => expect(popup).toHaveFocus());
    await userEvent.keyboard('{Escape}');
    await expectPopupGone();
    expect(bell()).toHaveFocus();
  });

  it('closes on a press outside it', async () => {
    await openPopup();
    await userEvent.click(document.body);
    await expectPopupGone();
  });

  it('fits the window, its list scrolling above the foot', async () => {
    const popup = await openPopup();
    expect(popup).toHaveClass('max-h-(--available-height)', 'w-95');
    expect(within(popup).getByRole('list', { name: 'Notifications' }).parentElement).toHaveClass(
      'max-h-96',
      'min-h-0',
      'overflow-y-auto',
    );
  });

  it('starts on All, counts the unread on its toggle, and keeps the unread alone under Unread', async () => {
    const popup = await openPopup();
    expect(toggle(popup, 'All')).toHaveAttribute('aria-pressed', 'true');
    expect(within(popup).getByRole('button', { name: /Already read/ })).toBeInTheDocument();

    await userEvent.click(toggle(popup, 'Unread · 4'));
    expect(toggle(popup, 'Unread · 4')).toHaveAttribute('aria-pressed', 'true');
    expect(within(popup).queryByRole('button', { name: /Already read/ })).not.toBeInTheDocument();
    expect(within(popup).getByRole('button', { name: /Details alone/ })).toBeInTheDocument();
  });

  it('says Unread alone with nothing unread, and its empty text under it', async () => {
    state.unread = { total: 0, critical: 0, warning: 0, info: 0 };
    state.notifications = [notificationRecord({ readAt: '2026-11-02T00:00:00Z' })];
    const popup = await openPopup();
    await userEvent.click(toggle(popup, 'Unread'));
    expect(within(popup).getByText('No unread notifications')).toBeInTheDocument();
  });

  it('says No notifications with none', async () => {
    state.notifications = [];
    const popup = await openPopup();
    expect(within(popup).getByText('No notifications')).toBeInTheDocument();
  });

  it('starts on All each time it opens', async () => {
    const popup = await openPopup();
    await userEvent.click(toggle(popup, /^Unread/));
    await userEvent.keyboard('{Escape}');
    await expectPopupGone();
    await userEvent.click(bell());
    const reopened = await screen.findByRole('dialog', { name: 'Notifications' });
    expect(toggle(reopened, 'All')).toHaveAttribute('aria-pressed', 'true');
  });

  it('names each row’s cluster', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.notifications = [notificationRecord({ title: 'On prod', clusterID: 'id-prod', destination: null })];
    const popup = await openPopup();
    expect(within(popup).getByRole('button', { name: /On prod/ })).toHaveTextContent(/prod$/);
  });

  it('opens the Incidents dialog on a pressed incident’s row, and closes', async () => {
    const popup = await openPopup();
    await userEvent.click(within(popup).getByRole('button', { name: /Crash loop/ }));
    expect(openDialog).toHaveBeenCalledWith('incidents', 'i1');
    expect(openDetails).not.toHaveBeenCalled();
    await expectPopupGone();
  });

  it('opens the inbox on a pressed row’s details, and closes', async () => {
    const popup = await openPopup();
    await userEvent.click(within(popup).getByRole('button', { name: /Details alone/ }));
    expect(openDetails).toHaveBeenCalledWith('plain');
    expect(openDialog).not.toHaveBeenCalled();
    expect(markRead).not.toHaveBeenCalled();
    await expectPopupGone();
  });

  it('waits for the incidents before it follows a press, then closes', async () => {
    state.incidents = null;
    const popup = await openPopup();
    await userEvent.click(within(popup).getByRole('button', { name: /Crash loop/ }));
    expect(within(popup).getByRole('button', { name: /Crash loop/ })).toHaveAttribute('aria-busy', 'true');
    expect(openDialog).not.toHaveBeenCalled();

    landIncidents([incidentRecord({ id: 'i1' })]);
    await waitFor(() => expect(openDialog).toHaveBeenCalledWith('incidents', 'i1'));
    await expectPopupGone();
  });

  it('drops a waiting press whose row a switch to Unread hides', async () => {
    state.incidents = null;
    state.notifications = [
      notificationRecord({ id: 'n1', title: 'Crash loop', destination: incidentDestination('i1') }),
      notificationRecord({
        id: 'old',
        title: 'Old crash',
        destination: incidentDestination('i1'),
        readAt: '2026-11-02T00:00:00Z',
      }),
    ];
    const popup = await openPopup();
    await userEvent.click(within(popup).getByRole('button', { name: /Old crash/ }));
    await userEvent.click(toggle(popup, /^Unread/));
    expect(within(popup).queryByRole('button', { name: /Old crash/ })).not.toBeInTheDocument();
    await userEvent.click(toggle(popup, 'All'));
    expect(within(popup).getByRole('button', { name: /Old crash/ })).not.toHaveAttribute('aria-busy', 'true');

    landIncidents([incidentRecord({ id: 'i1' })]);
    expect(openDialog).not.toHaveBeenCalled();
    expect(openDetails).not.toHaveBeenCalled();
    expect(screen.getByRole('dialog', { name: 'Notifications' })).toBeInTheDocument();
  });

  // A newer row pushes the pressed one past the page; it stays drawn, busy, and followed.
  it('keeps a waiting row drawn when a newer one pushes it past the page', async () => {
    state.incidents = null;
    const rows = Array.from({ length: PAGE_SIZE }, (_, i) =>
      notificationRecord({ id: `n${i}`, title: `Alert ${i}`, destination: incidentDestination('i1') }),
    );
    state.notifications = rows;
    const popup = await openPopup();
    const last = `Alert ${PAGE_SIZE - 1}`;
    await userEvent.click(within(popup).getByRole('button', { name: new RegExp(last) }));

    landNotifications([notificationRecord({ id: 'newer', title: 'Newer', destination: null }), ...rows]);
    expect(within(popup).getByRole('button', { name: /Newer/ })).toBeInTheDocument();
    expect(within(popup).getByRole('button', { name: new RegExp(last) })).toHaveAttribute('aria-busy', 'true');

    landIncidents([incidentRecord({ id: 'i1' })]);
    await waitFor(() => expect(openDialog).toHaveBeenCalledWith('incidents', 'i1'));
  });

  // The popup stays mounted through its exit, so the incidents can land as it closes:
  // here in the very render an OS notification's press closes it.
  it('follows nothing once it closes with a press waiting', async () => {
    state.incidents = null;
    const { rerender } = render(<NotificationButton />);
    await userEvent.click(bell());
    const popup = await screen.findByRole('dialog', { name: 'Notifications' });
    await userEvent.click(within(popup).getByRole('button', { name: /Crash loop/ }));

    state.press = { kind: 'inbox' };
    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender(<NotificationButton />);
    await expectPopupGone();
    expect(openDialog).not.toHaveBeenCalled();
    expect(openDetails).not.toHaveBeenCalled();
  });

  it('opens the inbox from its foot, and closes, with nothing else in the foot', async () => {
    const popup = await openPopup();
    expect(within(popup).queryByRole('button', { name: /incident|Open inbox/i })).not.toBeInTheDocument();
    await userEvent.click(within(popup).getByRole('button', { name: 'View all notifications' }));
    expect(openDialog).toHaveBeenCalledWith('notifications');
    await expectPopupGone();
    expect(markRead).not.toHaveBeenCalled();
  });

  it('opens the Settings dialog’s Notifications tab from Notification settings, and closes', async () => {
    const popup = await openPopup();
    await userEvent.click(within(popup).getByRole('button', { name: 'Notification settings' }));
    expect(openDialog).toHaveBeenCalledWith('settings', 'Notifications');
    await expectPopupGone();
  });

  it.each(['Mark all as read', 'Notification settings'])('shows %s as its icon’s tooltip', async (label) => {
    const popup = await openPopup();
    await userEvent.hover(within(popup).getByRole('button', { name: label }));
    await waitFor(() => expect(document.querySelector('[data-slot=tooltip-content]')).toHaveTextContent(label));
  });

  it('closes on an OS notification’s press, which lands elsewhere', async () => {
    const { rerender } = render(<NotificationButton />);
    await userEvent.click(bell());
    await screen.findByRole('dialog', { name: 'Notifications' });
    state.press = { kind: 'inbox' };
    rerender(<NotificationButton />);
    await expectPopupGone();
  });

  it('marks all as read on a press', async () => {
    const popup = await openPopup();
    await userEvent.click(within(popup).getByRole('button', { name: 'Mark all as read' }));
    expect(markAllRead).toHaveBeenCalledTimes(1);
  });

  // Held, it still takes hover and focus, so its tooltip names the icon.
  it('holds Mark all as read with nothing unread, its tooltip still shown', async () => {
    state.unread = { total: 0, critical: 0, warning: 0, info: 0 };
    const popup = await openPopup();
    const button = within(popup).getByRole('button', { name: 'Mark all as read' });
    expect(button).toHaveAttribute('aria-disabled', 'true');
    await userEvent.click(button);
    expect(markAllRead).not.toHaveBeenCalled();

    await userEvent.hover(button);
    await waitFor(() =>
      expect(document.querySelector('[data-slot=tooltip-content]')).toHaveTextContent('Mark all as read'),
    );
  });

  it('draws a refused Mark all as read', async () => {
    state.allError = 'refused';
    const popup = await openPopup();
    expect(within(popup).getByRole('alert')).toHaveTextContent('refused');
  });
});
