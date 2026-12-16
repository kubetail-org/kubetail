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
import type { NotificationRowVariant } from './row';

function draw(
  notification: Notification,
  over: { variant?: NotificationRowVariant; clusterName?: string; selected?: boolean; busy?: boolean } = {},
) {
  const onPress = vi.fn();
  const { container, unmount } = render(
    <NotificationRow
      notification={notification}
      clusterName={over.clusterName}
      variant={over.variant ?? 'inbox'}
      selected={over.selected}
      busy={over.busy}
      onPress={onPress}
    />,
  );
  return { container, unmount, onPress };
}

const row = () => screen.getByRole('button');
const read = { readAt: '2026-11-02T00:00:00Z' };
// `createdAt` is days past, so the age reads in days.
const ageText = /\d+d/;

describe('NotificationRow', () => {
  it('sets an unread title in a heavier weight, says Unread to a screen reader and dots it in the inbox', () => {
    const { container } = draw(notificationRecord());
    expect(screen.getByText('Crash loop').closest('span.font-medium')).not.toBeNull();
    expect(screen.getByText('Unread')).toHaveClass('sr-only');
    expect(container.querySelector('span.bg-info')).not.toBeNull();
  });

  it('draws a read row muted, with no Unread and no dot', () => {
    const { container } = draw(notificationRecord(read));
    expect(screen.getByText('Crash loop').closest('span.text-muted-foreground')).not.toBeNull();
    expect(screen.queryByText('Unread')).not.toBeInTheDocument();
    expect(container.querySelector('span.bg-info')).toBeNull();
  });

  it('marks the selected inbox row current and fills it', () => {
    draw(notificationRecord(read), { selected: true });
    expect(row()).toHaveAttribute('aria-current', 'true');
    expect(row()).toHaveClass('bg-secondary');
  });

  it('leaves an unselected inbox row unmarked and unfilled, unread or not', () => {
    draw(notificationRecord());
    expect(row()).not.toHaveAttribute('aria-current');
    expect(row()).not.toHaveClass('bg-secondary');
  });

  it('says its cluster’s name and age on the inbox row’s last line, or the age alone', () => {
    const { container, unmount } = draw(notificationRecord(), { clusterName: 'prod' });
    const meta = container.querySelector('span.text-\\[11px\\]')!;
    expect(meta).toHaveTextContent(/^prod · \d+d$/);
    unmount();
    const bare = draw(notificationRecord()).container.querySelector('span.text-\\[11px\\]')!;
    expect(bare).toHaveTextContent(/^\d+d$/);
  });

  it('fills an unread popup row, with no unread dot, and sets its age on the title line', () => {
    const { container } = draw(notificationRecord(), { variant: 'popup', clusterName: 'prod' });
    expect(row()).toHaveClass('bg-secondary');
    expect(container.querySelector('span.bg-info')).toBeNull();
    expect(screen.getByText('Unread')).toHaveClass('sr-only');
    const titleLine = screen.getByText('Crash loop').closest('span.flex')!;
    expect(titleLine).toHaveTextContent(ageText);
    expect(screen.getByText('prod')).toHaveClass('truncate');
  });

  it('leaves a read popup row unfilled, and draws no cluster line without a cluster', () => {
    const { container } = draw(notificationRecord(read), { variant: 'popup' });
    expect(row()).not.toHaveClass('bg-secondary');
    expect(container.querySelectorAll('span.text-\\[11px\\]')).toHaveLength(1);
  });

  it('names its cluster, drawn as text', () => {
    const { container } = draw(notificationRecord(), { clusterName: 'prod‮' });
    expect(row()).toHaveAccessibleName(/prod/);
    expect(container.querySelectorAll('mark')).toHaveLength(1);
  });

  it('names its severity in words, beside the dot', () => {
    draw(notificationRecord({ severity: 'Warning' }));
    expect(row()).toHaveAccessibleName(/^Warning/);
  });

  it('spells out a control or reordering character in the title and body', () => {
    const { container } = draw(notificationRecord({ title: 'web‮', body: 'on\u0007prod' }));
    expect(container.querySelectorAll('mark')).toHaveLength(2);
  });

  it('says it is busy while its press waits, and reports a press', async () => {
    const { onPress } = draw(notificationRecord(), { busy: true });
    expect(row()).toHaveAttribute('aria-busy', 'true');
    await userEvent.click(row());
    expect(onPress).toHaveBeenCalledTimes(1);
  });
});
