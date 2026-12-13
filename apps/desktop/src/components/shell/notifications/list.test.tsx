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

import type { Incident } from '@/lib/incidents';
import type { Notification, PressedDetails } from '@/lib/notifications';
import { incidentDestination, incidentRecord, notificationRecord } from '@/test-utils';

const { state, markRead } = vi.hoisted(() => ({
  state: { incidents: null as Incident[] | null, errors: new Map<string, string>() },
  markRead: vi.fn(),
}));
vi.mock('@/lib/incidents', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/incidents')>()),
  useIncidents: () => state.incidents,
}));
vi.mock('@/lib/notifications', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/notifications')>()),
  useNotificationMarkRead: () => ({ marking: new Set(), errors: state.errors, markRead }),
}));

const { NotificationList, PAGE_SIZE } = await import('./list');

const onOpenIncident = vi.fn();
const scrollIntoView = vi.fn();
// jsdom lays nothing out, so it has no scrollIntoView.
Element.prototype.scrollIntoView = scrollIntoView;

const kept = notificationRecord({ id: 'kept', title: 'Crash loop', destination: incidentDestination('i1') });
const gone = notificationRecord({
  id: 'gone',
  title: 'Image pull failing',
  destination: incidentDestination('i-gone'),
});
const plain = notificationRecord({ id: 'plain', title: 'Details alone', destination: null });

const list = (notifications: Notification[] | null = [kept, gone, plain], onOpen = onOpenIncident) => (
  <NotificationList notifications={notifications} empty="Nothing here" onOpenIncident={onOpen} />
);
const draw = (notifications?: Notification[] | null) => render(list(notifications));
const row = (title: string) => screen.getByRole('button', { name: new RegExp(title) });

beforeEach(() => {
  vi.clearAllMocks();
  state.incidents = [incidentRecord({ id: 'i1' })];
  state.errors = new Map();
});

const many = (count: number, extra: Partial<Notification> = {}) =>
  Array.from({ length: count }, (_, i) =>
    notificationRecord({ id: `n${i}`, title: `Alert ${i}`, destination: null, ...extra }),
  );

describe('NotificationList', () => {
  it('draws as loading before the notifications land, never as empty', () => {
    draw(null);
    expect(screen.getByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByText('Nothing here')).not.toBeInTheDocument();
  });

  it('says its empty text with none', () => {
    draw([]);
    expect(screen.getByText('Nothing here')).toBeInTheDocument();
  });

  it('opens the Incidents dialog on an incident’s row, and leaves marking it read to the dialog', async () => {
    draw();
    await userEvent.click(row('Crash loop'));
    expect(onOpenIncident).toHaveBeenCalledWith('i1');
    expect(markRead).not.toHaveBeenCalled();
    expect(screen.queryByRole('region', { name: 'Notification details' })).not.toBeInTheDocument();
  });

  it('opens the details of a row whose incident the lists lack, then marks it read', async () => {
    draw();
    await userEvent.click(row('Image pull failing'));
    const details = screen.getByRole('region', { name: 'Notification details' });
    expect(within(details).getByText('Its incident is no longer kept.')).toBeInTheDocument();
    expect(onOpenIncident).not.toHaveBeenCalled();
    expect(markRead).toHaveBeenCalledWith('gone');
  });

  it('opens the details of a row with no destination, and closes them on a second press', async () => {
    draw();
    await userEvent.click(row('Details alone'));
    const details = screen.getByRole('region', { name: 'Notification details' });
    expect(within(details).queryByText('Its incident is no longer kept.')).not.toBeInTheDocument();
    expect(markRead).toHaveBeenCalledWith('plain');
    await userEvent.click(row('Details alone'));
    expect(screen.queryByRole('region', { name: 'Notification details' })).not.toBeInTheDocument();
  });

  it('waits for the incidents before it decides a press, then opens the dialog on one they hold', async () => {
    state.incidents = null;
    const { rerender } = draw();
    await userEvent.click(row('Crash loop'));
    expect(row('Crash loop')).toHaveAttribute('aria-busy', 'true');
    expect(onOpenIncident).not.toHaveBeenCalled();

    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender(list());
    expect(onOpenIncident).toHaveBeenCalledTimes(1);
    expect(onOpenIncident).toHaveBeenCalledWith('i1');
    expect(row('Crash loop')).toHaveAttribute('aria-busy', 'false');

    // A redraw with a new handler, as the inbox's inline one, opens nothing again.
    const next = vi.fn();
    rerender(list(undefined, next));
    expect(next).not.toHaveBeenCalled();
    expect(onOpenIncident).toHaveBeenCalledTimes(1);
  });

  it('opens the details once the incidents land without its incident, never while they load', async () => {
    state.incidents = null;
    const { rerender } = draw();
    await userEvent.click(row('Image pull failing'));
    expect(screen.queryByRole('region', { name: 'Notification details' })).not.toBeInTheDocument();

    state.incidents = [];
    rerender(list());
    expect(screen.getByRole('region', { name: 'Notification details' })).toBeInTheDocument();
    expect(onOpenIncident).not.toHaveBeenCalled();
  });

  it('drops a waiting press once an OS press arriving as the incidents land supersedes it', async () => {
    state.incidents = null;
    const pressedList = (pressedDetails: PressedDetails | null) => (
      <NotificationList
        notifications={[gone, plain]}
        empty=""
        onOpenIncident={onOpenIncident}
        pressedDetails={pressedDetails}
      />
    );
    const { rerender } = render(pressedList(null));
    await userEvent.click(row('Image pull failing'));
    state.incidents = [];
    rerender(pressedList({ kind: 'details', notificationID: 'plain' }));
    const details = screen.getByRole('region', { name: 'Notification details' });
    expect(details.closest('li')).toBe(row('Details alone').closest('li'));
    expect(markRead).toHaveBeenCalledWith('plain');
    expect(markRead).not.toHaveBeenCalledWith('gone');
  });

  it('drops a waiting press once a later press supersedes it', async () => {
    state.incidents = null;
    const { rerender } = draw();
    await userEvent.click(row('Crash loop'));
    await userEvent.click(row('Details alone'));
    expect(row('Crash loop')).toHaveAttribute('aria-busy', 'false');

    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender(list());
    expect(onOpenIncident).not.toHaveBeenCalled();
    expect(
      within(screen.getByRole('region', { name: 'Notification details' })).getByText('Details alone'),
    ).toBeInTheDocument();
  });

  it('draws a page of rows at a time', async () => {
    draw(many(PAGE_SIZE + 1));
    expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE);
    await userEvent.click(screen.getByRole('button', { name: 'Show more' }));
    expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE + 1);
    expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument();
  });

  it('keeps the open row drawn once newer rows push it past the page', async () => {
    const rows = many(PAGE_SIZE);
    const { rerender } = draw(rows);
    await userEvent.click(row(`Alert ${PAGE_SIZE - 1}`));
    const newer = notificationRecord({ id: 'newer', title: 'Newer', destination: null });
    rerender(list([newer, ...rows]));
    expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE + 1);
    expect(screen.getByRole('region', { name: 'Notification details' })).toBeInTheDocument();
  });

  it('draws a failed mark-read only while the row is unread', () => {
    state.errors = new Map([['plain', 'refused']]);
    const { rerender } = draw([plain]);
    expect(screen.getByText('refused')).toBeInTheDocument();
    rerender(list([{ ...plain, readAt: '2026-11-03T00:00:00Z' }]));
    expect(screen.queryByText('refused')).not.toBeInTheDocument();
  });

  it('opens nothing for a pressed row gone before the incidents land', async () => {
    state.incidents = null;
    const { rerender } = draw();
    await userEvent.click(row('Crash loop'));

    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender(list([plain]));
    expect(onOpenIncident).not.toHaveBeenCalled();
    expect(screen.queryByRole('region', { name: 'Notification details' })).not.toBeInTheDocument();
  });

  it('draws each incident’s state: open, Resolved only for a resolved end, and nothing for one the lists lack', () => {
    state.incidents = [
      incidentRecord({ id: 'open' }),
      incidentRecord({ id: 'resolved', open: false, lastSeenAt: '2026-11-02T00:00:00Z', lastEndReason: 'Resolved' }),
      incidentRecord({ id: 'stale', open: false, lastSeenAt: '2026-11-02T00:00:00Z', lastEndReason: 'Stale' }),
    ];
    draw(
      ['open', 'resolved', 'stale', 'missing'].map((id) =>
        notificationRecord({ id, title: `title-${id}`, destination: incidentDestination(id) }),
      ),
    );
    expect(row('title-open')).toHaveTextContent('Open');
    expect(row('title-resolved')).toHaveTextContent('Resolved');
    expect(row('title-stale')).toHaveTextContent('Ended');
    expect(row('title-stale')).not.toHaveTextContent('Resolved');
    expect(row('title-missing')).not.toHaveTextContent(/Open|Resolved|Ended/);
  });

  it('opens the details each press asks for, mounted or not, and marks that notification read', () => {
    const pressed = (pressedDetails: PressedDetails | null) => (
      <NotificationList
        notifications={[kept, plain]}
        empty=""
        onOpenIncident={onOpenIncident}
        pressedDetails={pressedDetails}
      />
    );
    const details = (title: string) =>
      within(row(title).closest('li')!).queryByRole('region', { name: 'Notification details' });
    const { rerender } = render(pressed({ kind: 'details', notificationID: 'kept' }));
    expect(details('Crash loop')).toBeInTheDocument();
    expect(markRead).toHaveBeenCalledWith('kept');

    rerender(pressed({ kind: 'details', notificationID: 'plain' }));
    expect(details('Details alone')).toBeInTheDocument();
    expect(details('Crash loop')).not.toBeInTheDocument();
    expect(markRead).toHaveBeenCalledWith('plain');

    // Released, the press closes nothing it opened.
    rerender(pressed(null));
    expect(details('Details alone')).toBeInTheDocument();
  });

  it('scrolls the row each press opens into view, the same row pressed again included', () => {
    const rows = many(PAGE_SIZE + 1);
    const pressed = (pressedDetails: PressedDetails) => (
      <NotificationList notifications={rows} empty="" onOpenIncident={onOpenIncident} pressedDetails={pressedDetails} />
    );
    const { rerender } = render(pressed({ kind: 'details', notificationID: `n${PAGE_SIZE}` }));
    const pressedRow = row(`Alert ${PAGE_SIZE}`).closest('li');
    expect(scrollIntoView).toHaveBeenCalledTimes(1);
    expect(scrollIntoView.mock.contexts[0]).toBe(pressedRow);

    rerender(pressed({ kind: 'details', notificationID: `n${PAGE_SIZE}` }));
    expect(scrollIntoView).toHaveBeenCalledTimes(2);
    expect(scrollIntoView.mock.contexts[1]).toBe(pressedRow);
  });

  it('draws the row a press opens past the page', () => {
    render(
      <NotificationList
        notifications={many(PAGE_SIZE + 1)}
        empty=""
        onOpenIncident={onOpenIncident}
        pressedDetails={{ kind: 'details', notificationID: `n${PAGE_SIZE}` }}
      />,
    );
    expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE + 1);
    expect(screen.getByRole('region', { name: 'Notification details' })).toBeInTheDocument();
    expect(markRead).toHaveBeenCalledWith(`n${PAGE_SIZE}`);
  });

  it('marks a row read from its Mark as read', async () => {
    draw();
    await userEvent.click(screen.getAllByRole('button', { name: 'Mark as read' })[0]);
    expect(markRead).toHaveBeenCalledWith('kept');
    expect(onOpenIncident).not.toHaveBeenCalled();
  });

  describe('one cluster', () => {
    const onProd = notificationRecord({ id: 'on-prod', title: 'On prod', destination: null, clusterID: 'c-prod' });
    const onDev = notificationRecord({ id: 'on-dev', title: 'On dev', destination: null, clusterID: 'c-dev' });
    const clusterList = (clusterID: string | null, clusterNames: ReadonlyMap<string, string>) => (
      <NotificationList
        notifications={[onProd, onDev, plain]}
        clusterID={clusterID}
        clusterNames={clusterNames}
        empty="Nothing here"
        onOpenIncident={onOpenIncident}
      />
    );

    it('draws every row with its cluster’s current name, and one cluster’s alone by its id', () => {
      const { rerender } = render(clusterList(null, new Map([['c-prod', 'prod']])));
      expect(row('On prod')).toHaveTextContent('prod');
      expect(row('On dev')).toBeInTheDocument();
      expect(row('Details alone')).toBeInTheDocument();

      rerender(clusterList('c-prod', new Map([['c-prod', 'production']])));
      expect(row('On prod')).toHaveTextContent('production');
      expect(screen.queryByRole('button', { name: /On dev/ })).not.toBeInTheDocument();
      expect(screen.queryByRole('button', { name: /Details alone/ })).not.toBeInTheDocument();
    });

    it('closes the details another cluster’s filter opened', async () => {
      const { rerender } = render(clusterList(null, new Map()));
      await userEvent.click(row('On prod'));
      expect(screen.getByRole('region', { name: 'Notification details' })).toBeInTheDocument();
      rerender(clusterList('c-prod', new Map()));
      expect(screen.queryByRole('region', { name: 'Notification details' })).not.toBeInTheDocument();
    });

    it('opens a press that arrives with a switch of filter', () => {
      const pressedList = (clusterID: string | null, pressedDetails: PressedDetails | null) => (
        <NotificationList
          notifications={[onProd, onDev]}
          clusterID={clusterID}
          empty=""
          onOpenIncident={onOpenIncident}
          pressedDetails={pressedDetails}
        />
      );
      const { rerender } = render(pressedList('c-prod', null));
      rerender(pressedList(null, { kind: 'details', notificationID: 'on-dev' }));
      expect(screen.getByRole('region', { name: 'Notification details' })).toBeInTheDocument();
      expect(markRead).toHaveBeenCalledWith('on-dev');
    });

    it('offers no Show more when the page draws every row, the pressed row past it included', () => {
      const older = notificationRecord({
        id: 'older',
        title: 'Older',
        destination: null,
        clusterID: 'c-dev',
        createdAt: '2026-10-01T00:00:00Z',
      });
      render(
        <NotificationList
          notifications={[...many(PAGE_SIZE, { clusterID: 'c-prod' }), older]}
          clusterID="c-prod"
          empty=""
          onOpenIncident={onOpenIncident}
          pressedDetails={{ kind: 'details', notificationID: 'older' }}
        />,
      );
      expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE + 1);
      expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument();
    });

    it('draws and marks read another cluster’s row an OS press opens', () => {
      render(
        <NotificationList
          notifications={[onProd, onDev]}
          clusterID="c-prod"
          empty=""
          onOpenIncident={onOpenIncident}
          pressedDetails={{ kind: 'details', notificationID: 'on-dev' }}
        />,
      );
      expect(row('On dev')).toBeInTheDocument();
      expect(screen.getByRole('region', { name: 'Notification details' })).toBeInTheDocument();
      expect(markRead).toHaveBeenCalledWith('on-dev');
    });
  });

  describe('unread alone', () => {
    const readOne = notificationRecord({ id: 'read', title: 'Already read', readAt: '2026-11-02T00:00:00Z' });
    const unreadList = (notifications: Notification[]) => (
      <NotificationList notifications={notifications} unreadOnly empty="All read" onOpenIncident={onOpenIncident} />
    );

    it('draws the unread alone, and its empty text once none is left', () => {
      const { rerender } = render(unreadList([plain, readOne]));
      expect(row('Details alone')).toBeInTheDocument();
      expect(screen.queryByRole('button', { name: /Already read/ })).not.toBeInTheDocument();
      rerender(unreadList([readOne]));
      expect(screen.getByText('All read')).toBeInTheDocument();
    });

    it('keeps the row whose details are open once they mark it read, and drops it when they close', async () => {
      const { rerender } = render(unreadList([plain]));
      await userEvent.click(row('Details alone'));
      const read = { ...plain, readAt: '2026-11-03T00:00:00Z' };
      rerender(unreadList([read]));
      expect(screen.getByRole('region', { name: 'Notification details' })).toBeInTheDocument();
      await userEvent.click(row('Details alone'));
      expect(screen.getByText('All read')).toBeInTheDocument();
    });

    it('closes the details another filter opened, so a read row is not carried over', async () => {
      const readPlain = { ...readOne, destination: null };
      const { rerender } = render(list([plain, readPlain]));
      await userEvent.click(row('Already read'));
      expect(screen.getByRole('region', { name: 'Notification details' })).toBeInTheDocument();
      rerender(unreadList([plain, readPlain]));
      expect(screen.queryByRole('button', { name: /Already read/ })).not.toBeInTheDocument();
      expect(screen.queryByRole('region', { name: 'Notification details' })).not.toBeInTheDocument();
    });

    it('drops a press still waiting when the filter switches', async () => {
      state.incidents = null;
      const { rerender } = render(list([kept]));
      await userEvent.click(row('Crash loop'));
      rerender(unreadList([kept]));
      state.incidents = [incidentRecord({ id: 'i1' })];
      rerender(unreadList([kept]));
      expect(onOpenIncident).not.toHaveBeenCalled();
    });

    it('drops a press still waiting when the filter switches as the incidents land', async () => {
      state.incidents = null;
      const { rerender } = render(list([kept]));
      await userEvent.click(row('Crash loop'));
      state.incidents = [incidentRecord({ id: 'i1' })];
      rerender(unreadList([kept]));
      expect(onOpenIncident).not.toHaveBeenCalled();
    });

    it('starts each filter on its first page', async () => {
      const { rerender } = render(unreadList(many(PAGE_SIZE + 1)));
      await userEvent.click(screen.getByRole('button', { name: 'Show more' }));
      rerender(list(many(PAGE_SIZE + 1)));
      expect(screen.getAllByRole('listitem')).toHaveLength(PAGE_SIZE);
    });

    it('decides a waiting press on a row read meanwhile', async () => {
      state.incidents = null;
      const { rerender } = render(unreadList([kept]));
      await userEvent.click(row('Crash loop'));
      state.incidents = [incidentRecord({ id: 'i1' })];
      rerender(unreadList([{ ...kept, readAt: '2026-11-03T00:00:00Z' }]));
      expect(onOpenIncident).toHaveBeenCalledWith('i1');
    });
  });
});
