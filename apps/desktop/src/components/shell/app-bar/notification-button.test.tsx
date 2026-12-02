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

import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Incident } from '@/lib/incidents';
import type { Notification, PressOutcome, UnreadNotifications } from '@/lib/notifications';
import { incidentRecord, notificationRecord } from '@/test-utils';

const { state, openDialog, navigate, markRead, markAllRead } = vi.hoisted(() => ({
  state: {
    notifications: null as Notification[] | null,
    unread: null as UnreadNotifications | null,
    incidents: null as Incident[] | null,
    allError: null as string | null,
    press: null as PressOutcome | null,
  },
  openDialog: vi.fn(),
  navigate: vi.fn(),
  markRead: vi.fn(),
  markAllRead: vi.fn(),
}));
vi.mock('@/lib/notifications', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/notifications')>()),
  useNotifications: () => state.notifications,
  useUnreadNotifications: () => state.unread,
  useNotificationMarkRead: () => ({ marking: new Set(), errors: new Map(), markRead }),
  useNotificationMarkAllRead: () => ({ sending: false, error: state.allError, markAllRead }),
  useOSNotificationPress: () => state.press,
}));
vi.mock('@/lib/incidents', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/incidents')>()),
  useIncidents: () => state.incidents,
}));
vi.mock('@/lib/dialog', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/dialog')>()),
  useDialog: () => ({ openDialog }),
}));
vi.mock('@tanstack/react-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  useNavigate: () => navigate,
}));

const { NotificationButton } = await import('./notification-button');

// Helpers -------------------------------------------------------------

const bell = () => screen.getByRole('button', { name: /unread|^Notifications$/ });
const dot = () => bell().querySelector('span[aria-hidden]');

async function openPopup() {
  render(<NotificationButton />);
  await userEvent.click(bell());
  return screen.findByRole('dialog', { name: 'Notifications' });
}

beforeEach(() => {
  vi.clearAllMocks();
  state.allError = null;
  state.notifications = [notificationRecord({ title: 'Crash loop' })];
  state.unread = { total: 4, critical: 1, warning: 0, info: 3 };
  state.incidents = [
    incidentRecord({ id: 'i1' }),
    incidentRecord({ id: 'i2' }),
    incidentRecord({ id: 'ended', open: false, lastSeenAt: '2026-11-02T00:00:00Z', lastEndReason: 'Resolved' }),
  ];
});

// Tests ---------------------------------------------------------------

describe('NotificationButton', () => {
  it('draws no dot and no summary before the Bookmark, and its list as loading', async () => {
    state.notifications = null;
    state.unread = null;
    const popup = await openPopup();
    expect(bell()).toHaveAccessibleName('Notifications');
    expect(dot()).toBeNull();
    expect(within(popup).getAllByText('Loading…')).toHaveLength(2);
    expect(within(popup).queryByText('No unread notifications')).not.toBeInTheDocument();
  });

  it('dots the loudest unread severity, and says the summary as its label and tooltip', () => {
    const { rerender } = render(<NotificationButton />);
    expect(bell()).toHaveAccessibleName('4 unread · 1 critical · 3 info');
    expect(bell()).toHaveAttribute('title', '4 unread · 1 critical · 3 info');
    expect(dot()).toHaveClass('bg-red-500');

    state.unread = { total: 3, critical: 0, warning: 0, info: 3 };
    rerender(<NotificationButton />);
    expect(bell()).toHaveAccessibleName('3 unread · 3 info');
    expect(dot()).toHaveClass('bg-blue-500');

    state.unread = { total: 1, critical: 0, warning: 1, info: 0 };
    rerender(<NotificationButton />);
    expect(dot()).toHaveClass('bg-amber-500');
  });

  it('draws no dot with nothing unread', () => {
    state.unread = { total: 0, critical: 0, warning: 0, info: 0 };
    render(<NotificationButton />);
    expect(bell()).toHaveAccessibleName('No unread notifications');
    expect(dot()).toBeNull();
  });

  it('marks nothing as it opens and closes', async () => {
    const popup = await openPopup();
    expect(within(popup).getByText('4 unread · 1 critical · 3 info')).toBeInTheDocument();
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).not.toBeInTheDocument());
    expect(markRead).not.toHaveBeenCalled();
    expect(markAllRead).not.toHaveBeenCalled();
  });

  it('closes on Escape with focus back on the bell', async () => {
    await openPopup();
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).not.toBeInTheDocument());
    expect(bell()).toHaveFocus();
  });

  it('closes on a press outside it', async () => {
    await openPopup();
    await userEvent.click(document.body);
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).not.toBeInTheDocument());
  });

  it('fits the window, its list scrolling above the foot', async () => {
    const popup = await openPopup();
    expect(popup).toHaveClass('max-h-(--available-height)');
    expect(within(popup).getByRole('list', { name: 'Notifications' }).parentElement).toHaveClass(
      'min-h-0',
      'overflow-y-auto',
    );
  });

  it('opens the Incidents dialog on a pressed incident’s row, and closes', async () => {
    const popup = await openPopup();
    await userEvent.click(within(popup).getByRole('button', { name: /Crash loop/ }));
    expect(openDialog).toHaveBeenCalledWith('incidents', 'i1');
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).not.toBeInTheDocument());
  });

  it('counts the open incidents in its foot, which opens the Incidents dialog on none', async () => {
    const popup = await openPopup();
    await userEvent.click(within(popup).getByRole('button', { name: '2 open incidents' }));
    expect(openDialog).toHaveBeenCalledWith('incidents', undefined);
  });

  it.each([
    { incidents: [incidentRecord({ id: 'i1' })], words: '1 open incident' },
    { incidents: [], words: 'No open incidents' },
    { incidents: null, words: 'Incidents' },
  ])('words its foot as $words', async ({ incidents, words }) => {
    state.incidents = incidents;
    const popup = await openPopup();
    expect(within(popup).getByRole('button', { name: words })).toBeInTheDocument();
  });

  it('opens the inbox and closes', async () => {
    const popup = await openPopup();
    await userEvent.click(within(popup).getByRole('button', { name: 'Open inbox' }));
    expect(navigate).toHaveBeenCalledWith({ to: '/notifications' });
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).not.toBeInTheDocument());
    expect(markRead).not.toHaveBeenCalled();
  });

  it('closes on an OS notification’s press, which lands elsewhere', async () => {
    const { rerender } = render(<NotificationButton />);
    await userEvent.click(bell());
    await screen.findByRole('dialog', { name: 'Notifications' });
    state.press = { kind: 'inbox' };
    rerender(<NotificationButton />);
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).not.toBeInTheDocument());
  });

  it('marks all as read on a press', async () => {
    const popup = await openPopup();
    await userEvent.click(within(popup).getByRole('button', { name: 'Mark all as read' }));
    expect(markAllRead).toHaveBeenCalledTimes(1);
  });

  it('holds Mark all as read with nothing unread', async () => {
    state.unread = { total: 0, critical: 0, warning: 0, info: 0 };
    const popup = await openPopup();
    expect(within(popup).getByRole('button', { name: 'Mark all as read' })).toBeDisabled();
  });

  it('draws a refused Mark all as read', async () => {
    state.allError = 'refused';
    const popup = await openPopup();
    expect(within(popup).getByRole('alert')).toHaveTextContent('refused');
  });
});
