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

import { act, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Overview, ProblemPod } from '@/lib/overview';

import type { AttentionPillProps } from './attention-pill';
import { renderOnDashboard } from './testutil';

const { overview } = vi.hoisted(() => {
  const current: Overview = { active: true, syncing: false, live: true, failed: false };
  return { overview: { current } };
});
vi.mock('@/lib/overview', () => ({ useOverview: () => overview.current }));
// The pill is covered by its own suite; this one checks what it is handed.
const { pill } = vi.hoisted(() => ({ pill: { props: null as null | AttentionPillProps } }));
vi.mock('./attention-pill', () => ({
  AttentionPill: (props: AttentionPillProps) => {
    pill.props = props;
    return <span data-testid="pill">{JSON.stringify(props)}</span>;
  },
}));

const { OverviewGlance } = await import('./glance');

const pillProps = () => JSON.parse(screen.getByTestId('pill').textContent ?? '{}');
const onAsk = vi.fn();

const POD: ProblemPod = {
  uid: 'u1',
  name: 'web-1',
  namespace: 'shop',
  ownerKind: '',
  ownerName: '',
  status: { label: 'CrashLoopBackOff', verdict: 'failing' },
  sinceMs: 0,
  sinceSeen: false,
};

const LANDED: Overview = {
  active: true,
  syncing: false,
  live: true,

  failed: false,
  pods: { running: 1, failing: 1, pending: 0, total: 2 },
  problems: { count: 1, rows: [POD] },
};

beforeEach(() => {
  vi.clearAllMocks();
  pill.props = null;
});

describe('OverviewGlance', () => {
  // A cache can be paused, disconnected or behind, so an empty reading claims no all-clear.
  it('links to the Overview in place of the pill for a reading with no problems', async () => {
    overview.current = { ...LANDED, problems: { count: 0, rows: [] } };
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    expect(screen.queryByTestId('pill')).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Open Overview' })).toHaveAttribute('href', '/dashboard?resource=overview');
  });

  it('hands the pill the counts, the rows and whether the cache syncs', async () => {
    overview.current = { ...LANDED, syncing: true };
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk={false} />);
    expect(pillProps()).toMatchObject({
      problems: { count: 1 },
      pods: { failing: 1, pending: 0 },
      syncing: true,
      canAsk: false,
    });
  });

  // The count is the namespace scope's, so a quiet namespace must not read as a quiet cluster.
  it('hands the pill the namespace scope its counts are under', async () => {
    overview.current = LANDED;
    const view = await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />, '/dashboard?namespace=shop');
    expect(pillProps()).toMatchObject({ namespace: 'shop' });
    view.unmount();

    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    expect(pillProps()).not.toHaveProperty('namespace');
  });

  it('hands the caller a question about the pod a row asks about', async () => {
    overview.current = LANDED;
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    pill.props!.onAsk(POD);
    expect(onAsk).toHaveBeenCalledExactlyOnceWith('Why is pod web-1 in shop CrashLoopBackOff?');
  });

  // A held or missing reading claims nothing, and the composer above does not move when it lands.
  // A held empty reading has pods but no problems section: the link makes no claim, so it stays.
  it('keeps the Overview link through a replay of an empty reading', async () => {
    overview.current = { ...LANDED, live: false, problems: undefined };
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    expect(screen.getByRole('link', { name: 'Open Overview' })).toBeInTheDocument();
  });

  it('keeps the pill’s place until the first reading', async () => {
    overview.current = { active: true, syncing: false, live: true, failed: false };
    const { container } = await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    expect(screen.queryByTestId('pill')).not.toBeInTheDocument();
    expect(container.querySelector('.h-7')).toBeInTheDocument();
  });

  it('says the overview could not be loaded when its watch was refused, and opens it', async () => {
    overview.current = { active: true, syncing: false, live: false, failed: true };
    const { router } = await renderOnDashboard(
      <OverviewGlance onAsk={onAsk} canAsk />,
      '/dashboard?cluster=c-prod&resource=pods',
    );
    expect(screen.getByText('The overview could not be loaded.')).toBeInTheDocument();
    expect(screen.queryByTestId('pill')).not.toBeInTheDocument();
    act(() => screen.getByRole('link', { name: 'Open Overview' }).click());
    await waitFor(() => expect(router.state.location.search).toEqual({ cluster: 'c-prod', resource: 'overview' }));
  });

  it('draws nothing without a synced cache', async () => {
    overview.current = { ...LANDED, active: false };
    const { container } = await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    expect(screen.queryByTestId('pill')).not.toBeInTheDocument();
    expect(container.querySelector('.h-7')).not.toBeInTheDocument();
  });
});
