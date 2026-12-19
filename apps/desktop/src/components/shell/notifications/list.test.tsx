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

import { act, render, renderHook, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Notification, PressedDetails } from '@/lib/notifications';
import { notificationRecord } from '@/test-utils';

import type { NotificationListProps } from './list';
import { NotificationList, PAGE_SIZE, shownNotifications, useInboxSelection } from './list';

const onPress = vi.fn();
const scrollIntoView = vi.fn();
// jsdom lays nothing out, so it has no scrollIntoView.
Element.prototype.scrollIntoView = scrollIntoView;

const plain = notificationRecord({ id: 'plain', title: 'Details alone', destination: null });
const readOne = notificationRecord({ id: 'read', title: 'Already read', readAt: '2026-11-02T00:00:00Z' });
const onProd = notificationRecord({ id: 'on-prod', title: 'On prod', clusterID: 'c-prod' });
const onDev = notificationRecord({ id: 'on-dev', title: 'On dev', clusterID: 'c-dev' });

const list = (props: Partial<NotificationListProps> = {}) => (
  <NotificationList notifications={[plain, readOne]} phase="live" variant="inbox" onPress={onPress} {...props} />
);
const row = (title: string) => screen.getByRole('button', { name: new RegExp(title) });
const many = (count: number, extra: Partial<Notification> = {}) =>
  Array.from({ length: count }, (_, i) =>
    notificationRecord({ id: `n${i}`, title: `Alert ${i}`, destination: null, ...extra }),
  );

beforeEach(() => {
  vi.clearAllMocks();
});

describe('NotificationList', () => {
  it('draws as loading before the notifications land, never as empty', () => {
    render(list({ notifications: null, phase: 'connecting' }));
    expect(screen.getByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByText('No notifications')).not.toBeInTheDocument();
  });

  it('says the notifications could not be loaded when their read is refused before they land', () => {
    render(list({ notifications: null, phase: 'failed' }));
    expect(screen.getByText('The notifications could not be loaded.')).toBeInTheDocument();
    expect(screen.queryByText('Loading…')).not.toBeInTheDocument();
  });

  it('says No notifications with none', () => {
    render(list({ notifications: [] }));
    expect(screen.getByText('No notifications')).toBeInTheDocument();
    expect(screen.queryByRole('list')).not.toBeInTheDocument();
  });

  it('hands a press to its caller, and marks nothing itself', async () => {
    render(list());
    await userEvent.click(row('Details alone'));
    expect(onPress).toHaveBeenCalledWith(plain);
  });

  it('marks the selected row current, and the busy row busy', () => {
    render(list({ selectedID: 'read', busyID: 'plain' }));
    expect(row('Already read')).toHaveAttribute('aria-current', 'true');
    expect(row('Details alone')).not.toHaveAttribute('aria-current');
    expect(row('Details alone')).toHaveAttribute('aria-busy', 'true');
  });

  it('draws each variant’s rows', () => {
    const { rerender } = render(list({ notifications: [plain] }));
    expect(row('Details alone')).toHaveClass('pl-5');
    rerender(list({ notifications: [plain], variant: 'popup' }));
    expect(row('Details alone')).toHaveClass('px-4', 'bg-secondary');
  });

  it('returns its scroller to the top on a switch of filter, and keeps it there otherwise', () => {
    const { container, rerender } = render(list({ notifications: many(10), className: 'overflow-y-auto' }));
    const scroller = container.firstElementChild as HTMLElement;
    expect(scroller).toHaveClass('overflow-y-auto');
    scroller.scrollTop = 200;
    rerender(list({ notifications: many(11), className: 'overflow-y-auto' }));
    expect(scroller.scrollTop).toBe(200);

    rerender(list({ notifications: many(11), className: 'overflow-y-auto', unreadOnly: true }));
    expect(scroller.scrollTop).toBe(0);
    scroller.scrollTop = 200;
    rerender(list({ notifications: many(11), className: 'overflow-y-auto', unreadOnly: true, clusterID: 'c-1' }));
    expect(scroller.scrollTop).toBe(0);
  });

  it('scrolls to a press that comes with a switch of filter, after the return to the top', () => {
    const order: string[] = [];
    scrollIntoView.mockImplementation(() => order.push('row'));
    const { container, rerender } = render(list({ notifications: many(3) }));
    const scroller = container.firstElementChild as HTMLElement;
    Object.defineProperty(scroller, 'scrollTop', {
      set: () => {
        order.push('top');
      },
      configurable: true,
    });
    rerender(list({ notifications: many(3), unreadOnly: true, scrollTo: { kind: 'details', notificationID: 'n1' } }));
    expect(order).toEqual(['top', 'row']);
  });

  it('draws a page of rows at a time', async () => {
    render(list({ notifications: many(PAGE_SIZE + 1) }));
    expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE);
    await userEvent.click(screen.getByRole('button', { name: 'Show more' }));
    expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE + 1);
    expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument();
  });

  it('draws the busy row past the page', () => {
    const rows = many(PAGE_SIZE + 1);
    render(list({ notifications: rows, busyID: rows[PAGE_SIZE].id }));
    expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE + 1);
    expect(row(`Alert ${PAGE_SIZE}`)).toHaveAttribute('aria-busy', 'true');
  });

  it('draws the selected row past the page, and offers no Show more when that draws every row', () => {
    render(list({ notifications: many(PAGE_SIZE + 1), selectedID: `n${PAGE_SIZE}` }));
    expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE + 1);
    expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument();
  });

  it('starts each filter on its first page', async () => {
    const { rerender } = render(list({ notifications: many(PAGE_SIZE + 1), unreadOnly: true }));
    await userEvent.click(screen.getByRole('button', { name: 'Show more' }));
    rerender(list({ notifications: many(PAGE_SIZE + 1) }));
    expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE);
  });

  it('draws the unread alone under unreadOnly, and says No unread notifications once none is left', () => {
    const { rerender } = render(list({ unreadOnly: true }));
    expect(row('Details alone')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Already read/ })).not.toBeInTheDocument();
    rerender(list({ unreadOnly: true, notifications: [readOne] }));
    expect(screen.getByText('No unread notifications')).toBeInTheDocument();
  });

  it('draws every row with its cluster’s current name, and one cluster’s alone by its id', () => {
    const notifications = [onProd, onDev, plain];
    const { rerender } = render(list({ notifications, clusterNames: new Map([['c-prod', 'prod']]) }));
    expect(row('On prod')).toHaveTextContent('prod');
    expect(row('On dev')).toBeInTheDocument();
    expect(row('Details alone')).toBeInTheDocument();

    rerender(list({ notifications, clusterID: 'c-prod', clusterNames: new Map([['c-prod', 'production']]) }));
    expect(row('On prod')).toHaveTextContent('production');
    expect(screen.queryByRole('button', { name: /On dev/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Details alone/ })).not.toBeInTheDocument();
  });

  it('scrolls the row each press names into view, the same row pressed again included', () => {
    const rows = many(PAGE_SIZE + 1);
    const pressed = (scrollTo: PressedDetails) =>
      list({ notifications: rows, selectedID: scrollTo.notificationID, scrollTo });
    const { rerender } = render(pressed({ kind: 'details', notificationID: `n${PAGE_SIZE}` }));
    const pressedRow = row(`Alert ${PAGE_SIZE}`).closest('li');
    expect(scrollIntoView).toHaveBeenCalledTimes(1);
    expect(scrollIntoView.mock.contexts[0]).toBe(pressedRow);

    rerender(pressed({ kind: 'details', notificationID: `n${PAGE_SIZE}` }));
    expect(scrollIntoView).toHaveBeenCalledTimes(2);
    expect(scrollIntoView.mock.contexts[1]).toBe(pressedRow);
  });
});

describe('shownNotifications', () => {
  it('keeps those passing both filters, and the selected one whatever they say', () => {
    const all = [plain, readOne, onProd, onDev];
    expect(shownNotifications(all, false, null, null)).toEqual(all);
    expect(shownNotifications(all, true, null, null)).toEqual([plain, onProd, onDev]);
    expect(shownNotifications(all, false, 'c-prod', null)).toEqual([onProd]);
    expect(shownNotifications(all, true, 'c-prod', 'read')).toEqual([readOne, onProd]);
  });
});

describe('useInboxSelection', () => {
  type Args = { unreadOnly: boolean; clusterID: string | null; pressed: PressedDetails | null };
  const selection = (initial: Args) =>
    renderHook((args: Args) => useInboxSelection(args.unreadOnly, args.clusterID, args.pressed), {
      initialProps: initial,
    });
  const none: Args = { unreadOnly: false, clusterID: null, pressed: null };

  it('starts on nothing, and selects what it is told, the selected row again included', () => {
    const { result } = selection(none);
    expect(result.current.selectedID).toBeNull();
    act(() => result.current.select('a'));
    expect(result.current.selectedID).toBe('a');
    act(() => result.current.select('a'));
    expect(result.current.selectedID).toBe('a');
  });

  it('clears on a switch of either filter', () => {
    const { result, rerender } = selection(none);
    act(() => result.current.select('a'));
    rerender({ ...none, unreadOnly: true });
    expect(result.current.selectedID).toBeNull();
    act(() => result.current.select('a'));
    rerender({ ...none, unreadOnly: true, clusterID: 'c-prod' });
    expect(result.current.selectedID).toBeNull();
  });

  it('selects each press, the one it mounts with included', () => {
    const first: PressedDetails = { kind: 'details', notificationID: 'a' };
    const { result, rerender } = selection({ ...none, pressed: first });
    expect(result.current.selectedID).toBe('a');

    const second: PressedDetails = { kind: 'details', notificationID: 'b' };
    rerender({ ...none, pressed: second });
    expect(result.current.selectedID).toBe('b');

    // Released, the press clears nothing it selected.
    rerender(none);
    expect(result.current.selectedID).toBe('b');
  });

  it('selects a press that arrives with a switch of filter', () => {
    const { result, rerender } = selection({ ...none, clusterID: 'c-prod' });
    rerender({ ...none, pressed: { kind: 'details', notificationID: 'on-dev' } });
    expect(result.current.selectedID).toBe('on-dev');
  });
});
