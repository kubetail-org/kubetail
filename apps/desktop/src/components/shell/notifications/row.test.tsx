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
import { describe, expect, it, vi } from 'vitest';

import type { Notification } from '@/lib/notifications';
import { notificationRecord } from '@/test-utils';

import { NotificationRow } from './row';

function draw(notification: Notification, over: { error?: string; marking?: boolean; clusterName?: string } = {}) {
  const onMarkRead = vi.fn();
  const { container } = render(
    <NotificationRow
      notification={notification}
      clusterName={over.clusterName}
      incidentState={undefined}
      expanded={false}
      waiting={false}
      marking={over.marking ?? false}
      error={over.error}
      onPress={() => {}}
      onMarkRead={onMarkRead}
    />,
  );
  return { container, onMarkRead };
}

describe('NotificationRow', () => {
  it('says an unread row is unread, by weight and in words, and offers Mark as read', async () => {
    const { onMarkRead } = draw(notificationRecord());
    expect(screen.getByText('Unread')).toBeInTheDocument();
    expect(screen.getByText('Crash loop').closest('span.font-semibold')).not.toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Mark as read' }));
    expect(onMarkRead).toHaveBeenCalledTimes(1);
  });

  it('draws a read row without the word or the button', () => {
    draw(notificationRecord({ readAt: '2026-11-02T00:00:00Z' }));
    expect(screen.queryByText('Unread')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Mark as read' })).not.toBeInTheDocument();
  });

  it('names its cluster, drawn as text', () => {
    const { container } = draw(notificationRecord(), { clusterName: 'prod‮' });
    expect(screen.getByRole('button', { name: /prod/ })).toBeInTheDocument();
    expect(container.querySelectorAll('mark')).toHaveLength(1);
  });

  it('names its severity in words, beside the dot', () => {
    draw(notificationRecord({ severity: 'Warning' }));
    expect(screen.getByRole('button', { name: /^Warning/ })).toBeInTheDocument();
  });

  it('spells out a control or reordering character in the title and body', () => {
    const { container } = draw(notificationRecord({ title: 'web‮', body: 'on\u0007prod' }));
    expect(container.querySelectorAll('mark')).toHaveLength(2);
  });

  it('holds Mark as read while one is in flight, and draws a refusal', () => {
    draw(notificationRecord(), { marking: true, error: 'no such notification' });
    expect(screen.getByRole('button', { name: 'Mark as read' })).toBeDisabled();
    expect(screen.getByRole('alert')).toHaveTextContent('no such notification');
  });
});
