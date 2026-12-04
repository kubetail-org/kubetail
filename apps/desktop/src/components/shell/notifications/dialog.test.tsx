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

import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Notification, UnreadNotifications } from '@/lib/notifications';
import { notificationRecord } from '@/test-utils';

// The list has its own suite; here it only has to say what it was given.
const { state, listProps, openDialog, markAllRead, releaseDetails } = vi.hoisted(() => ({
  state: {
    notifications: null as Notification[] | null,
    unread: null as UnreadNotifications | null,
    allError: null as string | null,
    details: null as { kind: 'details'; notificationID: string } | null,
  },
  listProps: { current: null as Record<string, unknown> | null },
  openDialog: vi.fn(),
  markAllRead: vi.fn(),
  releaseDetails: vi.fn(),
}));
vi.mock('./list', () => ({
  NotificationList: (props: { notifications: Notification[] | null; empty: string }) => {
    listProps.current = props;
    return <p data-testid="list">{props.notifications?.map((n) => n.id).join(',') ?? 'loading'}</p>;
  },
}));
vi.mock('@/lib/notifications', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/notifications')>()),
  useNotifications: () => state.notifications,
  useUnreadNotifications: () => state.unread,
  useNotificationMarkAllRead: () => ({ sending: false, error: state.allError, markAllRead }),
  usePressedNotificationDetails: () => ({ details: state.details, releaseDetails }),
}));
vi.mock('@/lib/dialog', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/dialog')>()),
  useDialog: () => ({ openDialog }),
}));

const { NotificationsDialog } = await import('./dialog');

const onOpenChange = vi.fn();
const renderDialog = () => render(<NotificationsDialog open onOpenChange={onOpenChange} />);
const dialog = () => screen.getByRole('dialog', { name: 'Notifications' });
const filter = (name: string) => within(screen.getByRole('group', { name: 'Show' })).getByRole('button', { name });

beforeEach(() => {
  vi.clearAllMocks();
  state.notifications = [
    notificationRecord({ id: 'unread' }),
    notificationRecord({ id: 'read', readAt: '2026-11-02T00:00:00Z' }),
  ];
  state.unread = { total: 1, critical: 1, warning: 0, info: 0 };
  state.allError = null;
  state.details = null;
});

describe('NotificationsDialog', () => {
  it('starts on All, with the summary, and marks nothing as it opens', () => {
    renderDialog();
    expect(dialog()).toBeInTheDocument();
    expect(filter('All')).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('list')).toHaveTextContent('unread,read');
    expect(screen.getByText('1 unread · 1 critical')).toBeInTheDocument();
    expect(listProps.current).toMatchObject({ unreadOnly: false, empty: 'No notifications' });
    expect(markAllRead).not.toHaveBeenCalled();
  });

  it('has the list keep the unread alone under Unread, and say when none is left', async () => {
    renderDialog();
    await userEvent.click(filter('Unread'));
    expect(filter('Unread')).toHaveAttribute('aria-pressed', 'true');
    expect(listProps.current).toMatchObject({ unreadOnly: true, empty: 'No unread notifications' });
  });

  it('passes on loading before the notifications land, under either filter', async () => {
    state.notifications = null;
    state.unread = null;
    renderDialog();
    await userEvent.click(filter('Unread'));
    expect(screen.getByTestId('list')).toHaveTextContent('loading');
  });

  it('opens the details a press asked for, and lets them go as it unmounts', () => {
    state.details = { kind: 'details', notificationID: 'unread' };
    const { unmount } = renderDialog();
    expect(listProps.current).toMatchObject({ pressedDetails: state.details });
    expect(releaseDetails).not.toHaveBeenCalled();
    unmount();
    expect(releaseDetails).toHaveBeenCalledTimes(1);
  });

  it('opens the Incidents dialog on an incident the list follows', () => {
    renderDialog();
    (listProps.current!.onOpenIncident as (id: string) => void)('i1');
    expect(openDialog).toHaveBeenCalledWith('incidents', 'i1');
  });

  it('marks all as read, holds it with nothing unread, and draws a refusal', async () => {
    state.allError = 'refused';
    const { unmount } = renderDialog();
    await userEvent.click(screen.getByRole('button', { name: 'Mark all as read' }));
    expect(markAllRead).toHaveBeenCalledTimes(1);
    expect(screen.getByRole('alert')).toHaveTextContent('refused');
    unmount();

    state.unread = { total: 0, critical: 0, warning: 0, info: 0 };
    renderDialog();
    expect(screen.getByRole('button', { name: 'Mark all as read' })).toBeDisabled();
  });

  it('asks to close from its close button', async () => {
    renderDialog();
    await userEvent.click(within(dialog()).getByRole('button', { name: 'Close' }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it('scrolls the list inside the dialog', () => {
    renderDialog();
    expect(screen.getByTestId('list').parentElement).toHaveClass('min-h-0', 'flex-1', 'overflow-y-auto');
  });
});
