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

import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Incident } from '@/lib/incidents';
import type { Notification } from '@/lib/notifications';
import { incidentRecord, notificationRecord } from '@/test-utils';

import { NotificationDetails } from './details';

const onMarkRead = vi.fn();
const onOpenIncident = vi.fn();
const onInvestigate = vi.fn();
type Over = {
  clusterName?: string;
  incident?: Incident | null;
  incidentLoading?: boolean;
  marking?: boolean;
  error?: string;
  // Why Investigate in chat waits.
  investigateHold?: string;
};
const details = (notification: Notification, over: Over = {}) => (
  <NotificationDetails
    notification={notification}
    clusterName={over.clusterName}
    incident={over.incident}
    incidentLoading={over.incidentLoading ?? false}
    marking={over.marking ?? false}
    error={over.error}
    onMarkRead={onMarkRead}
    onOpenIncident={onOpenIncident}
    investigateHold={over.investigateHold ?? null}
    onInvestigate={onInvestigate}
  />
);
const fact = (label: string) => screen.queryByText(label, { selector: 'dt' })?.nextElementSibling ?? null;

beforeEach(() => {
  vi.clearAllMocks();
});

describe('NotificationDetails', () => {
  it('draws its severity, title, whole body and facts, and marks it read once drawn', () => {
    const body = `${'Deployment default/web on prod '.repeat(20)}\nsecond line`;
    const { rerender } = render(details(notificationRecord({ body }), { clusterName: 'prod' }));
    expect(screen.getByText('Critical')).toHaveClass('text-destructive');
    expect(screen.getByRole('heading', { name: 'Crash loop' })).toBeInTheDocument();
    expect(screen.getByText(/second line/)).toHaveClass('whitespace-pre-wrap');
    // A long URL or digest breaks rather than widen the pane.
    expect(screen.getByRole('heading', { name: 'Crash loop' }).parentElement).toHaveClass('wrap-anywhere');
    expect(fact('Cluster')).toHaveTextContent('prod');
    expect(fact('Source')).toHaveTextContent('Monitoring');
    expect(fact('Started')).toHaveTextContent('2026-11-01T00:00:00.000Z');
    expect(onMarkRead).toHaveBeenCalledTimes(1);

    rerender(details(notificationRecord({ body }), { marking: true }));
    expect(onMarkRead).toHaveBeenCalledTimes(1);
  });

  it('spells out a start time it cannot read', () => {
    render(details(notificationRecord({ occurredAt: 'soon\u202e' })));
    expect(fact('Started')).toHaveTextContent('soon\\u{202E}');
  });

  it.each([
    { severity: 'Critical', variant: 'destructive', mark: 'text-destructive' },
    { severity: 'Warning', variant: 'warning', mark: 'text-warning' },
    { severity: 'Info', variant: 'secondary', mark: 'bg-secondary' },
  ] as const)('draws a $severity badge on its $variant variant', ({ severity, mark }) => {
    render(details(notificationRecord({ severity })));
    expect(screen.getByText(severity)).toHaveClass(mark);
  });

  it('marks it read again once another notification is drawn', () => {
    const { rerender } = render(details(notificationRecord({ id: 'a' })));
    rerender(details(notificationRecord({ id: 'b' })));
    expect(onMarkRead).toHaveBeenCalledTimes(2);
  });

  it('draws the incident’s state, resource and last seen for an incident the lists hold', () => {
    const incident = incidentRecord({
      open: false,
      lastSeenAt: '2026-11-02T00:00:00Z',
      lastEndReason: 'Resolved',
      subjectLabel: 'Node node-3',
    });
    render(details(notificationRecord(), { incident }));
    expect(screen.getByText('Incident resolved')).toBeInTheDocument();
    expect(fact('Resource')).toHaveTextContent('Node node-3');
    expect(fact('Last seen')).toHaveTextContent(/^\d+d ago$/);
  });

  it('says an open incident is open, and leaves out a last seen it lacks', () => {
    render(details(notificationRecord(), { incident: incidentRecord() }));
    expect(screen.getByText('Incident open')).toBeInTheDocument();
    expect(fact('Last seen')).toBeNull();
  });

  it('opens the incident from its badge', async () => {
    render(details(notificationRecord(), { incident: incidentRecord() }));
    await userEvent.click(screen.getByRole('button', { name: 'Incident open' }));
    expect(onOpenIncident).toHaveBeenCalledTimes(1);
  });

  it.each([
    { name: 'no incident or while the incidents load', incident: undefined },
    { name: 'an incident the lists lack', incident: null },
  ])('leaves out the incident’s badge and facts for $name', ({ incident }) => {
    render(details(notificationRecord({ destination: null }), { incident }));
    expect(screen.queryByText(/^Incident /)).not.toBeInTheDocument();
    expect(fact('Resource')).toBeNull();
    expect(fact('Last seen')).toBeNull();
    expect(fact('Cluster')).toBeNull();
  });

  it('says when its incident is no longer kept, and nothing while the incidents load', () => {
    const { rerender } = render(details(notificationRecord(), { incident: null }));
    expect(screen.getByText('Its incident is no longer kept.')).toBeInTheDocument();
    rerender(details(notificationRecord(), { incident: undefined }));
    expect(screen.queryByText('Its incident is no longer kept.')).not.toBeInTheDocument();
  });

  it('says Investigate in chat leaves out the resource of an incident not loaded', () => {
    const { rerender } = render(details(notificationRecord(), { incidentLoading: true }));
    expect(screen.getByText(/leaves out its resource/)).toBeInTheDocument();
    rerender(details(notificationRecord()));
    expect(screen.queryByText(/leaves out its resource/)).not.toBeInTheDocument();
  });

  it('marks nothing for a read notification and offers Investigate in chat alone', () => {
    render(details(notificationRecord({ readAt: '2026-11-02T00:00:00Z' }), { error: 'refused' }));
    expect(onMarkRead).not.toHaveBeenCalled();
    expect(screen.getAllByRole('button').map((b) => b.textContent)).toEqual(['Investigate in chat']);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('investigates in chat on a press', async () => {
    render(details(notificationRecord()));
    await userEvent.click(screen.getByRole('button', { name: 'Investigate in chat' }));
    expect(onInvestigate).toHaveBeenCalledTimes(1);
  });

  it('holds Investigate in chat and says why in text the button is described by', async () => {
    render(details(notificationRecord(), { investigateHold: 'No cluster to investigate on' }));
    const button = screen.getByRole('button', { name: 'Investigate in chat' });
    expect(button).toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByText('No cluster to investigate on')).toBeVisible();
    expect(button).toHaveAccessibleDescription('No cluster to investigate on');
    await userEvent.click(button);
    expect(onInvestigate).not.toHaveBeenCalled();
  });

  // Held, it still takes hover and focus, so its tooltip can say why.
  it('says why a held Investigate in chat waits in its tooltip', async () => {
    render(details(notificationRecord(), { investigateHold: 'No cluster to investigate on' }));
    await userEvent.hover(screen.getByRole('button', { name: 'Investigate in chat' }));
    await waitFor(() =>
      expect(document.querySelector('[data-slot=tooltip-content]')).toHaveTextContent('No cluster to investigate on'),
    );
  });

  it('offers Mark as read on an unread one', async () => {
    render(details(notificationRecord()));
    await userEvent.click(screen.getByRole('button', { name: 'Mark as read' }));
    expect(onMarkRead).toHaveBeenCalledTimes(2);
  });

  it('holds Mark as read while one is in flight, and draws a refusal', () => {
    render(details(notificationRecord(), { marking: true, error: 'no such notification' }));
    expect(screen.getByRole('button', { name: 'Mark as read' })).toBeDisabled();
    expect(screen.getByRole('alert')).toHaveTextContent('no such notification');
  });

  it('spells out a control or reordering character in what it draws', () => {
    const { container } = render(
      details(notificationRecord({ title: 'web‮', body: 'on\u0007prod' }), {
        clusterName: 'prod‮',
        incident: incidentRecord({ subjectLabel: 'Node‮' }),
      }),
    );
    expect(container.querySelectorAll('mark')).toHaveLength(4);
  });
});
