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

import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Notification, UnreadNotifications } from '@/lib/notifications';
import { notificationRecord, renderWithRouter } from '@/test-utils';

// Stands in for the layout route, so the inbox mounts without the provider stack
// `__root` builds.
vi.mock('@/routes/_app', async () => {
  const { createRootRoute, createRoute, Outlet } = await import('@tanstack/react-router');
  const testRoot = createRootRoute();
  return {
    testRoot,
    Route: createRoute({ getParentRoute: () => testRoot, id: 'app', component: () => <Outlet /> }),
  };
});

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
vi.mock('@/components/shell/notifications', () => ({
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

const { testRoot, Route: appRoute } = (await import('@/routes/_app')) as unknown as {
  testRoot: import('@tanstack/react-router').AnyRoute;
  Route: import('@tanstack/react-router').AnyRoute;
};
const { Route: notificationsRoute } = await import('./notifications');

const render = () =>
  renderWithRouter(testRoot.addChildren([appRoute.addChildren([notificationsRoute])]), '/notifications');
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

describe('notifications route', () => {
  it('starts on All, with the summary, and marks nothing as it opens', async () => {
    await render();
    expect(filter('All')).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('list')).toHaveTextContent('unread,read');
    expect(screen.getByText('1 unread · 1 critical')).toBeInTheDocument();
    expect(listProps.current).toMatchObject({ unreadOnly: false, empty: 'No notifications' });
    expect(markAllRead).not.toHaveBeenCalled();
  });

  it('has the list keep the unread alone under Unread, and say when none is left', async () => {
    await render();
    await userEvent.click(filter('Unread'));
    expect(filter('Unread')).toHaveAttribute('aria-pressed', 'true');
    expect(listProps.current).toMatchObject({ unreadOnly: true, empty: 'No unread notifications' });
  });

  it('passes on loading before the notifications land, under either filter', async () => {
    state.notifications = null;
    state.unread = null;
    await render();
    await userEvent.click(filter('Unread'));
    expect(screen.getByTestId('list')).toHaveTextContent('loading');
  });

  it('opens the details a press asked for, and lets them go as it unmounts', async () => {
    state.details = { kind: 'details', notificationID: 'unread' };
    const { unmount } = await render();
    expect(listProps.current).toMatchObject({ pressedDetails: state.details });
    expect(releaseDetails).not.toHaveBeenCalled();
    unmount();
    expect(releaseDetails).toHaveBeenCalledTimes(1);
  });

  it('opens the Incidents dialog on an incident the list follows', async () => {
    await render();
    (listProps.current!.onOpenIncident as (id: string) => void)('i1');
    expect(openDialog).toHaveBeenCalledWith('incidents', 'i1');
  });

  it('marks all as read, holds it with nothing unread, and draws a refusal', async () => {
    state.allError = 'refused';
    const { unmount } = await render();
    await userEvent.click(screen.getByRole('button', { name: 'Mark all as read' }));
    expect(markAllRead).toHaveBeenCalledTimes(1);
    expect(screen.getByRole('alert')).toHaveTextContent('refused');
    unmount();

    state.unread = { total: 0, critical: 0, warning: 0, info: 0 };
    await render();
    expect(screen.getByRole('button', { name: 'Mark all as read' })).toBeDisabled();
  });

  it('bounds its scroll inside the layout', async () => {
    await render();
    expect(screen.getByRole('region', { name: 'Notifications' })).toHaveClass('min-h-0', 'flex-1', 'flex-col');
    expect(screen.getByTestId('list').parentElement).toHaveClass('flex-1', 'overflow-auto');
  });
});
