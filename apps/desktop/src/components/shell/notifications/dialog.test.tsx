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

import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect, useRef, useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Cluster } from '@/lib/clusters';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import type { Incident, IncidentsRead } from '@/lib/incidents';
import type { Notification, PressedDetails, UnreadNotifications } from '@/lib/notifications';
import { clusterRecord, incidentDestination, incidentRecord, notificationRecord } from '@/test-utils';

const { state, markRead, markAllRead, releaseDetails, openDialog, investigate } = vi.hoisted(() => ({
  state: {
    notifications: null as Notification[] | null,
    unread: null as UnreadNotifications | null,
    incidents: null as Incident[] | null,
    authoritative: true,
    // Whether the clusters' read has failed before its snapshot.
    clustersFailed: false,
    allError: null as string | null,
    marking: new Set<string>(),
    errors: new Map<string, string>(),
    details: null as PressedDetails | null,
    clusters: null as Cluster[] | null,
    // The clusters' phase while `clusters` holds a list; live when unset.
    clustersPhase: undefined as SubscriptionPhase | undefined,
    // The ids a live clusters list names but could not read.
    unreadClusterIDs: [] as string[],
    // The kube contexts the window can switch to.
    reachable: [] as string[],
    // The cluster the dialog asked to investigate on.
    investigatedOn: undefined as string | undefined,
    // Whether the new chat has no send in flight or held.
    newChatIdle: true,
  },
  markRead: vi.fn(),
  markAllRead: vi.fn(),
  releaseDetails: vi.fn(),
  openDialog: vi.fn(),
  investigate: vi.fn(),
}));
vi.mock('@/lib/dialog', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/dialog')>()),
  useDialog: () => ({ openDialog }),
}));
vi.mock('@/lib/notifications', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/notifications')>()),
  useNotifications: () => state.notifications,
  useUnreadNotifications: () => state.unread,
  useNotificationMarkRead: () => ({ marking: state.marking, errors: state.errors, markRead }),
  useNotificationMarkAllRead: () => ({ sending: false, error: state.allError, markAllRead }),
  usePressedNotificationDetails: () => ({ details: state.details, releaseDetails }),
}));
vi.mock('@/lib/incidents', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/incidents')>()),
  useIncidents: (): IncidentsRead => ({
    incidents: state.incidents,
    phase: state.incidents === null ? 'connecting' : 'live',
    absent: () => state.incidents !== null && state.authoritative,
  }),
}));
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: () => {
    const unread = (id: string) => state.unreadClusterIDs.includes(id);
    if (state.clustersFailed) return { clusters: null, phase: 'failed', absent: () => false, unread };
    const { clusters, unreadClusterIDs } = state;
    const phase = clusters === null ? 'connecting' : (state.clustersPhase ?? 'live');
    const absent = (id: string) =>
      phase === 'live' && !clusters?.some((c) => c.id === id) && !unreadClusterIDs.includes(id);
    return { clusters, phase, absent, unread };
  },
}));
// The router and the outbox are the hook's own test's; the draft is the real one.
vi.mock('./investigate', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./investigate')>()),
  useInvestigateInChat: (clusterID: string | undefined) => {
    state.investigatedOn = clusterID;
    return {
      reachable: (kubeContext: string) => state.reachable.includes(kubeContext),
      newChatIdle: state.newChatIdle,
      investigate,
    };
  },
}));

const { NotificationsDialog } = await import('./dialog');

// jsdom lays nothing out, so it has no scrollIntoView.
Element.prototype.scrollIntoView = vi.fn();

const onOpenChange = vi.fn();
// A new element each time: a rerender with the same one leaves the dialog as it was.
const dialogElement = () => <NotificationsDialog open onOpenChange={onOpenChange} />;
const renderDialog = () => render(dialogElement());
const dialog = () => screen.getByRole('dialog', { name: 'Notifications' });
const filter = (name: string) => within(screen.getByRole('group', { name: 'Show' })).getByRole('button', { name });
const row = (title: string) => screen.getByRole('button', { name: new RegExp(title) });
const pane = () => screen.queryByRole('region', { name: 'Notification details' });
const picker = () => screen.getByRole('combobox', { name: 'Cluster' });
async function pick(name: string) {
  await userEvent.click(picker());
  await userEvent.click(await screen.findByRole('option', { name }));
}

// The window around the inbox: the bell that opens it, and the new chat's box, which takes
// focus once Investigate asks for it, as `ChatComposer` does.
const chatBox: { ask?: () => void } = {};
function WindowWithInbox() {
  const [open, setOpen] = useState(false);
  const [asked, setAsked] = useState(false);
  const box = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    chatBox.ask = () => setAsked(true);
  }, []);
  useEffect(() => {
    if (asked) box.current!.focus();
  }, [asked]);
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        Bell
      </button>
      <textarea ref={box} aria-label="Message" />
      <NotificationsDialog open={open} onOpenChange={setOpen} />
    </>
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  state.notifications = [
    notificationRecord({ id: 'unread', title: 'Crash loop', destination: incidentDestination('i1') }),
    notificationRecord({ id: 'read', title: 'Image pull', destination: null, readAt: '2026-11-02T00:00:00Z' }),
  ];
  state.unread = { total: 1, critical: 1, warning: 0, info: 0 };
  state.incidents = [incidentRecord({ id: 'i1', subjectLabel: 'Node node-3' })];
  state.authoritative = true;
  state.allError = null;
  state.marking = new Set();
  state.errors = new Map();
  state.details = null;
  state.clusters = null;
  state.clustersPhase = undefined;
  state.unreadClusterIDs = [];
  state.reachable = ['prod'];
  state.newChatIdle = true;
  state.clustersFailed = false;
});

describe('NotificationsDialog', () => {
  it('starts on All, says the unread count alone, selects nothing and marks nothing as it opens', () => {
    renderDialog();
    expect(dialog()).toHaveClass('w-240', 'h-160');
    expect(filter('All')).toHaveAttribute('aria-pressed', 'true');
    expect(row('Crash loop')).toBeInTheDocument();
    expect(row('Image pull')).toBeInTheDocument();
    expect(screen.getByText('1 unread')).toBeInTheDocument();
    expect(screen.getByText('None selected')).toBeInTheDocument();
    expect(pane()).not.toBeInTheDocument();
    expect(markRead).not.toHaveBeenCalled();
    expect(markAllRead).not.toHaveBeenCalled();
  });

  it('opens each selection at its top, and keeps the place through an update to it', async () => {
    const { rerender } = renderDialog();
    await userEvent.click(row('Crash loop'));
    pane()!.scrollTop = 300;
    state.notifications = state.notifications!.map((n) => ({ ...n, body: 'updated' }));
    rerender(dialogElement());
    expect(pane()!.scrollTop).toBe(300);

    await userEvent.click(row('Image pull'));
    expect(pane()!.scrollTop).toBe(0);
  });

  // An OS press selects with focus left where it was: in the pane, it stays there.
  it('keeps focus in the pane when an OS press selects another', async () => {
    const { rerender } = renderDialog();
    await userEvent.click(row('Crash loop'));
    pane()!.focus();
    pane()!.scrollTop = 300;

    state.details = { kind: 'details', notificationID: 'read' };
    rerender(dialogElement());
    expect(within(pane()!).getByRole('heading', { name: 'Image pull' })).toBeInTheDocument();
    expect(pane()).toHaveFocus();
    expect(pane()!.scrollTop).toBe(0);
  });

  it('keeps focus in the pane when an OS press removes its focused control', async () => {
    const { rerender } = renderDialog();
    await userEvent.click(row('Crash loop'));
    within(pane()!).getByRole('button', { name: 'Incident open' }).focus();

    state.details = { kind: 'details', notificationID: 'read' };
    rerender(dialogElement());
    expect(within(pane()!).queryByRole('button', { name: 'Incident open' })).not.toBeInTheDocument();
    expect(pane()).toHaveFocus();
  });

  // Some engines blur a control as they remove it, with nowhere for focus to go.
  it('keeps focus in the pane when the removed control blurs to nowhere', async () => {
    const { rerender } = renderDialog();
    await userEvent.click(row('Crash loop'));
    const badge = within(pane()!).getByRole('button', { name: 'Incident open' });
    badge.focus();
    fireEvent.blur(badge, { relatedTarget: null });

    state.details = { kind: 'details', notificationID: 'read' };
    rerender(dialogElement());
    expect(pane()).toHaveFocus();
  });

  it('leaves focus outside the pane where it is when an OS press selects another', async () => {
    const { rerender } = renderDialog();
    await userEvent.click(row('Crash loop'));
    within(pane()!).getByRole('button', { name: 'Incident open' }).focus();
    row('Image pull').focus();

    state.details = { kind: 'details', notificationID: 'read' };
    rerender(dialogElement());
    expect(row('Image pull')).toHaveFocus();
  });

  // With no control left in it, the pane is the keyboard's way to scroll a long body.
  it('makes the pane a tab stop with a focus ring', async () => {
    renderDialog();
    await userEvent.click(row('Image pull'));
    expect(pane()).toHaveAttribute('tabindex', '0');
    expect(pane()).toHaveClass('overflow-y-auto', 'focus-visible:ring-2');
    pane()!.focus();
    expect(pane()).toHaveFocus();
  });

  it('says when nothing is unread', () => {
    state.unread = { total: 0, critical: 0, warning: 0, info: 0 };
    renderDialog();
    expect(screen.getByText('No unread notifications')).toBeInTheDocument();
  });

  it('draws the toggles before the cluster picker', () => {
    renderDialog();
    expect(
      screen.getByRole('group', { name: 'Show' }).compareDocumentPosition(picker()) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it('selects a pressed row, draws it in the pane and marks it read, and keeps it on a second press', async () => {
    renderDialog();
    await userEvent.click(row('Crash loop'));
    expect(row('Crash loop')).toHaveAttribute('aria-current', 'true');
    expect(within(pane()!).getByRole('heading', { name: 'Crash loop' })).toBeInTheDocument();
    expect(within(pane()!).getByText('Incident open')).toBeInTheDocument();
    expect(within(pane()!).getByText('Node node-3')).toBeInTheDocument();
    expect(markRead).toHaveBeenCalledWith('unread');
    expect(screen.queryByText('None selected')).not.toBeInTheDocument();

    await userEvent.click(row('Crash loop'));
    expect(row('Crash loop')).toHaveAttribute('aria-current', 'true');
    expect(markRead).toHaveBeenCalledTimes(1);
  });

  it('selects without waiting for the incidents, and fills in the incident once they land', async () => {
    state.incidents = null;
    const { rerender } = renderDialog();
    await userEvent.click(row('Crash loop'));
    expect(pane()).toBeInTheDocument();
    expect(within(pane()!).queryByText('Incident open')).not.toBeInTheDocument();
    expect(within(pane()!).queryByText('Its incident is no longer kept.')).not.toBeInTheDocument();

    state.incidents = [incidentRecord({ id: 'i1' })];
    rerender(dialogElement());
    expect(within(pane()!).getByText('Incident open')).toBeInTheDocument();
  });

  it('opens the selected notification’s incident from its badge', async () => {
    renderDialog();
    await userEvent.click(row('Crash loop'));
    await userEvent.click(within(pane()!).getByRole('button', { name: 'Incident open' }));
    expect(openDialog).toHaveBeenCalledWith('incidents', 'i1');
  });

  it('says when the selected notification’s incident is no longer kept', async () => {
    state.incidents = [];
    renderDialog();
    await userEvent.click(row('Crash loop'));
    expect(within(pane()!).getByText('Its incident is no longer kept.')).toBeInTheDocument();
  });

  // A held list lacks an incident raised since.
  it('does not call an incident gone while the incidents cannot say so', async () => {
    state.incidents = [];
    state.authoritative = false;
    const { rerender } = renderDialog();
    await userEvent.click(row('Crash loop'));
    expect(within(pane()!).queryByText('Its incident is no longer kept.')).not.toBeInTheDocument();

    state.authoritative = true;
    rerender(dialogElement());
    expect(within(pane()!).getByText('Its incident is no longer kept.')).toBeInTheDocument();
  });

  it('draws the selected notification’s refused mark-read and its send in flight', async () => {
    state.errors = new Map([['unread', 'refused']]);
    state.marking = new Set(['unread']);
    renderDialog();
    await userEvent.click(row('Crash loop'));
    expect(within(pane()!).getByRole('alert')).toHaveTextContent('refused');
    expect(within(pane()!).getByRole('button', { name: 'Mark as read' })).toBeDisabled();
  });

  it('keeps the unread alone under Unread', async () => {
    renderDialog();
    await userEvent.click(filter('Unread'));
    expect(filter('Unread')).toHaveAttribute('aria-pressed', 'true');
    expect(row('Crash loop')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Image pull/ })).not.toBeInTheDocument();
    expect(screen.getByText('None selected')).toBeInTheDocument();
  });

  it('says No unread notifications on an empty Unread tab and leaves the pane blank', async () => {
    state.notifications = [notificationRecord({ id: 'read', readAt: '2026-11-02T00:00:00Z' })];
    state.unread = { total: 0, critical: 0, warning: 0, info: 0 };
    renderDialog();
    await userEvent.click(filter('Unread'));
    const empty = screen.getAllByText('No unread notifications');
    // The header's line and the list's.
    expect(empty).toHaveLength(2);
    expect(screen.queryByText('None selected')).not.toBeInTheDocument();
    expect(pane()).not.toBeInTheDocument();
  });

  it('says No notifications with none at all, and Loading… before they land', () => {
    state.notifications = [];
    const { unmount } = renderDialog();
    expect(screen.getByText('No notifications')).toBeInTheDocument();
    expect(screen.queryByText('None selected')).not.toBeInTheDocument();
    unmount();

    state.notifications = null;
    state.unread = null;
    renderDialog();
    expect(screen.getByText('Loading…')).toBeInTheDocument();
    expect(screen.queryByText('None selected')).not.toBeInTheDocument();
  });

  it('keeps the selected row once it is read under Unread, and clears it on a switch of filter', async () => {
    const { rerender } = renderDialog();
    await userEvent.click(filter('Unread'));
    await userEvent.click(row('Crash loop'));
    state.notifications = state.notifications!.map((n) => ({ ...n, readAt: '2026-11-03T00:00:00Z' }));
    rerender(dialogElement());
    expect(row('Crash loop')).toHaveAttribute('aria-current', 'true');

    await userEvent.click(filter('All'));
    expect(row('Crash loop')).not.toHaveAttribute('aria-current');
    expect(pane()).not.toBeInTheDocument();
  });

  it('filters by a cluster’s id, named by its current name, and back to every cluster', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.notifications = [
      notificationRecord({ id: 'on-prod', title: 'On prod', clusterID: 'id-prod', destination: null }),
      notificationRecord({ id: 'elsewhere', title: 'Elsewhere', destination: null }),
    ];
    const { rerender } = renderDialog();
    expect(picker()).toHaveTextContent('All clusters');
    expect(row('On prod')).toHaveTextContent('prod');
    expect(row('Elsewhere')).toBeInTheDocument();

    await pick('prod');
    expect(picker()).toHaveTextContent('prod');
    expect(screen.queryByRole('button', { name: /Elsewhere/ })).not.toBeInTheDocument();

    state.clusters = [{ ...state.clusters[0], spec: { ...state.clusters[0].spec, name: 'production' } }];
    rerender(dialogElement());
    expect(picker()).toHaveTextContent('production');
    expect(row('On prod')).toHaveTextContent('production');

    await pick('All clusters');
    expect(row('Elsewhere')).toBeInTheDocument();
  });

  it('names the selected notification’s cluster in the pane', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.notifications = [notificationRecord({ id: 'on-prod', title: 'On prod', clusterID: 'id-prod' })];
    renderDialog();
    await userEvent.click(row('On prod'));
    const cluster = within(pane()!).getByText('Cluster', { selector: 'dt' });
    expect(cluster.nextElementSibling).toHaveTextContent('prod');
  });

  it('closes on Investigate in chat and starts a chat on the notification’s cluster with its draft', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.notifications = [
      notificationRecord({
        id: 'on-prod',
        title: 'On prod',
        clusterID: 'id-prod',
        destination: incidentDestination('i1'),
      }),
    ];
    renderDialog();
    await userEvent.click(row('On prod'));
    await userEvent.click(within(pane()!).getByRole('button', { name: 'Investigate in chat' }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(state.investigatedOn).toBe('id-prod');
    expect(investigate).toHaveBeenCalledWith(
      'prod',
      [
        'Investigate this notification: On prod',
        'Deployment default/web on prod',
        'Cluster: prod',
        'Resource: Node node-3',
        'Started: 2026-11-01T00:00:00Z',
      ].join('\n'),
    );
  });

  it('holds Investigate in chat while the new chat has a send unsettled', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.newChatIdle = false;
    state.notifications = [notificationRecord({ id: 'n', title: 'On prod', clusterID: 'id-prod' })];
    const { rerender } = renderDialog();
    await userEvent.click(row('On prod'));
    const button = () => within(pane()!).getByRole('button', { name: 'Investigate in chat' });
    expect(button()).toHaveAttribute('aria-disabled', 'true');
    expect(button()).toHaveAccessibleDescription('Finish the new chat’s message first');

    state.newChatIdle = true;
    rerender(dialogElement());
    expect(button()).not.toHaveAttribute('aria-disabled');
  });

  it('investigates before its incident loads, without its resource, and says so', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.incidents = null;
    state.notifications = [
      notificationRecord({ id: 'n', title: 'On prod', clusterID: 'id-prod', destination: incidentDestination('i1') }),
    ];
    renderDialog();
    await userEvent.click(row('On prod'));
    expect(within(pane()!).getByText(/leaves out its resource/)).toBeInTheDocument();
    await userEvent.click(within(pane()!).getByRole('button', { name: 'Investigate in chat' }));
    expect(investigate).toHaveBeenCalledWith('prod', expect.not.stringContaining('Resource:'));
  });

  it('drafts the resource of an incident that lands after the notification is selected', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.incidents = null;
    state.notifications = [
      notificationRecord({ id: 'n', title: 'On prod', clusterID: 'id-prod', destination: incidentDestination('i1') }),
    ];
    const { rerender } = renderDialog();
    await userEvent.click(row('On prod'));

    state.incidents = [incidentRecord({ id: 'i1', subjectLabel: 'Pod default/web-0' })];
    rerender(dialogElement());
    await userEvent.click(within(pane()!).getByRole('button', { name: 'Investigate in chat' }));
    expect(investigate).toHaveBeenCalledWith('prod', expect.stringContaining('\nResource: Pod default/web-0\n'));
  });

  it('holds Investigate in chat while the clusters load, and says when their read fails', async () => {
    state.clusters = null;
    state.notifications = [notificationRecord({ id: 'n', title: 'On prod', clusterID: 'id-prod' })];
    const { rerender } = renderDialog();
    await userEvent.click(row('On prod'));
    const button = () => within(pane()!).getByRole('button', { name: 'Investigate in chat' });
    expect(button()).toHaveAccessibleDescription('Loading its cluster…');

    state.clustersFailed = true;
    rerender(dialogElement());
    expect(button()).toHaveAttribute('aria-disabled', 'true');
    expect(button()).toHaveAccessibleDescription('Its cluster could not be loaded');

    state.clustersFailed = false;
    state.clusters = [clusterRecord({ context: 'prod' })];
    rerender(dialogElement());
    expect(button()).not.toHaveAttribute('aria-disabled');
  });

  // A replay's list is the last one held: its cluster may have been disabled since.
  it('holds Investigate in chat while the clusters reconnect, and appends nothing', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.clustersPhase = 'reconnecting';
    state.notifications = [notificationRecord({ id: 'n', title: 'On prod', clusterID: 'id-prod' })];
    const { rerender } = renderDialog();
    await userEvent.click(row('On prod'));
    const button = () => within(pane()!).getByRole('button', { name: 'Investigate in chat' });
    expect(button()).toHaveAttribute('aria-disabled', 'true');
    expect(button()).toHaveAccessibleDescription('Loading its cluster…');
    await userEvent.click(button());
    expect(investigate).not.toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalled();

    state.clustersPhase = 'live';
    rerender(dialogElement());
    expect(button()).not.toHaveAttribute('aria-disabled');
  });

  it('holds Investigate in chat for a cluster a live list names but could not read', async () => {
    state.clusters = [];
    state.unreadClusterIDs = ['id-prod'];
    state.notifications = [notificationRecord({ id: 'n', title: 'On prod', clusterID: 'id-prod' })];
    renderDialog();
    await userEvent.click(row('On prod'));
    const button = within(pane()!).getByRole('button', { name: 'Investigate in chat' });
    expect(button).toHaveAttribute('aria-disabled', 'true');
    expect(button).toHaveAccessibleDescription('Loading its cluster…');
  });

  // An unreadable frame keeps the cluster's last row, which may say a context since disabled.
  it('holds Investigate in chat while its cluster’s kept row is stale, and appends nothing', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.notifications = [notificationRecord({ id: 'n', title: 'On prod', clusterID: 'id-prod' })];
    const { rerender } = renderDialog();
    await userEvent.click(row('On prod'));
    const button = () => within(pane()!).getByRole('button', { name: 'Investigate in chat' });
    expect(button()).not.toHaveAttribute('aria-disabled');

    state.unreadClusterIDs = ['id-prod'];
    rerender(dialogElement());
    expect(button()).toHaveAttribute('aria-disabled', 'true');
    expect(button()).toHaveAccessibleDescription('Loading its cluster…');
    await userEvent.click(button());
    expect(investigate).not.toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalled();

    state.unreadClusterIDs = [];
    rerender(dialogElement());
    expect(button()).not.toHaveAttribute('aria-disabled');
  });

  it('says a notification with no cluster has none to investigate on before the clusters load', async () => {
    state.clusters = null;
    state.notifications = [notificationRecord({ id: 'n', title: 'Nowhere', clusterID: null })];
    renderDialog();
    await userEvent.click(row('Nowhere'));
    const button = within(pane()!).getByRole('button', { name: 'Investigate in chat' });
    expect(button).toHaveAccessibleDescription('No cluster to investigate on');
  });

  // The dialog's close would return focus to the bell, taking it from the box.
  it('leaves focus in the new chat’s box after Investigate in chat', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.notifications = [notificationRecord({ id: 'on-prod', title: 'On prod', clusterID: 'id-prod' })];
    investigate.mockImplementationOnce(() => chatBox.ask!());
    render(<WindowWithInbox />);
    const bell = screen.getByRole('button', { name: 'Bell' });
    await userEvent.click(bell);
    await userEvent.click(row('On prod'));
    await userEvent.click(within(pane()!).getByRole('button', { name: 'Investigate in chat' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    await act(async () => {});
    expect(screen.getByRole('textbox', { name: 'Message' })).toHaveFocus();
  });

  it('returns focus to what opened it on another close', async () => {
    render(<WindowWithInbox />);
    const bell = screen.getByRole('button', { name: 'Bell' });
    await userEvent.click(bell);
    await userEvent.click(within(dialog()).getByRole('button', { name: 'Close' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    await act(async () => {});
    expect(bell).toHaveFocus();
  });

  it.each([
    { name: 'no cluster', clusterID: null },
    { name: 'a cluster the app does not know', clusterID: 'id-gone' },
    // Disabled, or gone from the kubeconfig: the window would fall back to the default.
    { name: 'a cluster the window cannot switch to', clusterID: 'id-prod', reachable: [] },
  ])('holds Investigate in chat for a notification with $name', async ({ clusterID, reachable = ['prod'] }) => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    state.reachable = reachable;
    state.notifications = [notificationRecord({ id: 'n', title: 'Somewhere', clusterID })];
    renderDialog();
    await userEvent.click(row('Somewhere'));
    const button = within(pane()!).getByRole('button', { name: 'Investigate in chat' });
    expect(button).toHaveAttribute('aria-disabled', 'true');
    expect(button).toHaveAccessibleDescription('No cluster to investigate on');
  });

  it('offers Mark all as read under every cluster alone, since it marks every cluster’s', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    renderDialog();
    expect(screen.getByRole('button', { name: 'Mark all as read' })).toBeInTheDocument();
    await pick('prod');
    expect(screen.queryByRole('button', { name: 'Mark all as read' })).not.toBeInTheDocument();
    await pick('All clusters');
    expect(screen.getByRole('button', { name: 'Mark all as read' })).toBeInTheDocument();
  });

  it('shows every cluster once the picked one is gone', async () => {
    state.clusters = [clusterRecord({ context: 'prod' })];
    const { rerender } = renderDialog();
    await pick('prod');

    state.clusters = [];
    rerender(dialogElement());
    expect(picker()).toHaveTextContent('All clusters');
  });

  it('counts the picked cluster’s unread alone', async () => {
    state.clusters = [clusterRecord({ context: 'prod' }), clusterRecord({ context: 'dev' })];
    state.notifications = [
      notificationRecord({ id: 'on-prod', severity: 'Critical', clusterID: 'id-prod' }),
      notificationRecord({ id: 'on-dev', severity: 'Warning', clusterID: 'id-dev' }),
      notificationRecord({ id: 'read-dev', clusterID: 'id-dev', readAt: '2026-11-02T00:00:00Z' }),
    ];
    state.unread = { total: 2, critical: 1, warning: 1, info: 0 };
    renderDialog();
    expect(screen.getByText('2 unread')).toBeInTheDocument();
    await pick('dev');
    expect(screen.getByText('1 unread')).toBeInTheDocument();
  });

  it('selects the notification a press asked for, past both filters, and lets the press go as it unmounts', async () => {
    state.details = { kind: 'details', notificationID: 'read' };
    const { unmount } = renderDialog();
    expect(row('Image pull')).toHaveAttribute('aria-current', 'true');
    expect(within(pane()!).getByRole('heading', { name: 'Image pull' })).toBeInTheDocument();
    expect(Element.prototype.scrollIntoView).toHaveBeenCalled();

    await userEvent.click(filter('Unread'));
    expect(pane()).not.toBeInTheDocument();
    expect(releaseDetails).not.toHaveBeenCalled();
    unmount();
    expect(releaseDetails).toHaveBeenCalledTimes(1);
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

  it('scrolls the list and the pane each on its own', () => {
    renderDialog();
    expect(screen.getByRole('list', { name: 'Notifications' }).parentElement).toHaveClass('w-85', 'overflow-y-auto');
    expect(screen.getByText('None selected').parentElement).toHaveClass('overflow-y-auto');
  });
});
