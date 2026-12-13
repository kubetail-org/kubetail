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

import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Notification } from '@/lib/notifications';
import { notificationRecord } from '@/test-utils';

import { NotificationDetails } from './details';

const onMarkRead = vi.fn();
const details = (notification: Notification, over: { incidentGone?: boolean; marking?: boolean } = {}) => (
  <NotificationDetails
    notification={notification}
    incidentGone={over.incidentGone ?? false}
    marking={over.marking ?? false}
    onMarkRead={onMarkRead}
  />
);

beforeEach(() => {
  vi.clearAllMocks();
});

describe('NotificationDetails', () => {
  it('draws its severity, category, title, whole body and time, and marks it read once drawn', () => {
    const body = `${'Deployment default/web on prod '.repeat(20)}\nsecond line`;
    const { rerender } = render(details(notificationRecord({ body })));
    expect(screen.getByText('Critical · Monitoring · Incident alerted')).toBeInTheDocument();
    expect(screen.getByText('Crash loop')).toBeInTheDocument();
    expect(screen.getByText(/second line/)).toHaveClass('whitespace-pre-wrap');
    expect(screen.getByText(new Date('2026-11-01T00:00:00Z').toLocaleString())).toBeInTheDocument();
    expect(onMarkRead).toHaveBeenCalledTimes(1);

    rerender(details(notificationRecord({ body }), { marking: true }));
    expect(onMarkRead).toHaveBeenCalledTimes(1);
  });

  it('marks nothing for a read notification and offers no action', () => {
    render(details(notificationRecord({ readAt: '2026-11-02T00:00:00Z' })));
    expect(onMarkRead).not.toHaveBeenCalled();
    expect(screen.queryByRole('button')).not.toBeInTheDocument();
  });

  it('offers Mark as read on an unread one, and says when its incident is no longer kept', async () => {
    render(details(notificationRecord(), { incidentGone: true }));
    expect(screen.getByText('Its incident is no longer kept.')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Mark as read' }));
    expect(onMarkRead).toHaveBeenCalledTimes(2);
  });
});
