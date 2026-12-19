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

import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ProblemPod } from '@/lib/overview';

import { AttentionPill } from './attention-pill';
import type { AttentionPillProps } from './attention-pill';
import { renderOnDashboard } from './testutil';

function problem(name: string, verdict: 'failing' | 'pending' = 'failing'): ProblemPod {
  return {
    uid: `u-${name}`,
    namespace: 'shop',
    name,
    ownerKind: '',
    ownerName: '',
    status: { label: verdict === 'failing' ? 'CrashLoopBackOff' : 'Pending', verdict },
    sinceMs: 0,
    sinceSeen: false,
  };
}

const onAsk = vi.fn();
const ONE = { total: 1, running: 0, failing: 1, pending: 0 };

function render(props: Partial<AttentionPillProps> = {}, path?: string) {
  return renderOnDashboard(
    <AttentionPill
      problems={{ count: 1, rows: [problem('a')] }}
      pods={ONE}
      syncing={false}
      onAsk={onAsk}
      canAsk
      {...props}
    />,
    path,
  );
}

// The pill is the one button outside the popup.
const pill = () => screen.getAllByRole('button')[0];

async function open() {
  const user = userEvent.setup();
  await user.click(pill());
  return { user, popup: await screen.findByRole('dialog') };
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe('AttentionPill', () => {
  it('counts the failing and pending pods, and lists each to ask about', async () => {
    const rows = [problem('a'), problem('b'), problem('c', 'pending')];
    await render({ problems: { count: 7, rows }, pods: { total: 9, running: 2, failing: 5, pending: 2 } });
    expect(pill()).toHaveTextContent(/^5 failing2 pending$/);

    const { popup } = await open();
    expect(within(popup).getByText('Ask about a pod')).toBeVisible();
    expect(within(popup).getAllByRole('button', { name: /^Ask about / })).toHaveLength(3);
    expect(within(popup).getByRole('button', { name: 'Ask about shop/c' })).toHaveTextContent(/^shop\/cPending$/);
    expect(within(popup).getByRole('link', { name: 'Open Pods' })).toHaveAttribute('href', '/dashboard?resource=pods');
    expect(within(popup).getByRole('link', { name: 'Open Overview' })).toHaveAttribute(
      'href',
      '/dashboard?resource=overview',
    );
  });

  // Under every namespace two rows can name pods of one name; under one, the scope names it.
  it('names each pod by its namespace only under every namespace, and bounds its status', async () => {
    const pod = { ...problem('a'), status: { label: 'x'.repeat(200), verdict: 'failing' as const } };
    await render({
      problems: { count: 1, rows: [pod] },
      pods: { total: 1, running: 0, failing: 1, pending: 0 },
      namespace: 'shop',
    });
    const { popup } = await open();
    const row = within(popup).getByRole('button', { name: 'Ask about shop/a' });
    expect(row).toHaveTextContent(/^ax+$/);
    expect(within(row).getByText('x'.repeat(200))).toHaveAttribute('title', 'x'.repeat(200));
    expect(within(row).getByText('x'.repeat(200)).closest('span[title]')).toHaveClass('max-w-32', 'truncate');
  });

  it('names only the counts it has', async () => {
    await render({
      problems: { count: 1, rows: [problem('a')] },
      pods: { total: 1, running: 0, failing: 1, pending: 0 },
    });
    expect(pill()).toHaveTextContent(/^1 failing$/);
  });

  it('offers no Open Pods when its rows are all there are', async () => {
    await render({
      problems: { count: 1, rows: [problem('a')] },
      pods: { total: 1, running: 0, failing: 1, pending: 0 },
    });
    const { popup } = await open();
    expect(within(popup).queryByRole('link', { name: 'Open Pods' })).not.toBeInTheDocument();
  });

  it('hands the caller the pod a row asks about, and closes', async () => {
    const pods = { total: 2, running: 0, failing: 2, pending: 0 };
    await render({ problems: { count: 2, rows: [problem('a'), problem('b')] }, pods });
    const { user, popup } = await open();
    await user.click(within(popup).getByRole('button', { name: 'Ask about shop/b' }));
    expect(onAsk).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ name: 'b', namespace: 'shop' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('closes on Escape, asking nothing', async () => {
    await render();
    const { user } = await open();
    await user.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(onAsk).not.toHaveBeenCalled();
  });

  it('draws its rows disabled while Ask cannot run', async () => {
    await render({
      problems: { count: 1, rows: [problem('a')] },
      pods: { total: 1, running: 0, failing: 1, pending: 0 },
      canAsk: false,
    });
    const { popup } = await open();
    expect(within(popup).getByRole('button', { name: 'Ask about shop/a' })).toBeDisabled();
  });

  it('says while syncing that its counts may be short', async () => {
    await render({
      problems: { count: 1, rows: [problem('a')] },
      pods: { total: 1, running: 0, failing: 1, pending: 0 },
      syncing: true,
    });
    const { popup } = await open();
    expect(within(popup).getByText('Still syncing — counts may be incomplete.')).toBeVisible();
  });

  // A namespace's count must not read as the cluster's.
  it('names the namespace scope its counts are under', async () => {
    await render({ namespace: 'shop\u200b' });
    expect(pill()).toHaveTextContent(/^1 failing in shop\\u\{200B\}$/);
  });

  it('opens the Overview keeping the window’s scope', async () => {
    const { router } = await render({}, '/dashboard?cluster=c-prod&resource=pods');
    const { user, popup } = await open();
    await user.click(within(popup).getByRole('link', { name: 'Open Overview' }));
    await waitFor(() => expect(router.state.location.search).toEqual({ cluster: 'c-prod', resource: 'overview' }));
  });
});
