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

import { act, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Overview, ProblemPod } from '@/lib/overview';

import { renderOnDashboard } from './testutil';

const { overview } = vi.hoisted(() => {
  const current: Overview = { active: true, syncing: false, live: true, failed: false };
  return { overview: { current } };
});
vi.mock('@/lib/overview', () => ({ useOverview: () => overview.current }));
vi.mock('@/lib/active-cluster', () => ({
  useActiveCluster: () => ({ cluster: { id: 'c1', spec: { name: 'prod\u200b', source: {} } } }),
}));
// Each section is covered by its own suite; this one checks what each is handed.
vi.mock('./tiles', () => ({ Tiles: (props: object) => <div data-testid="tiles">{JSON.stringify(props)}</div> }));
const { needsAttention } = vi.hoisted(() => ({
  needsAttention: { props: null as null | { onAsk: (pod: ProblemPod) => void } },
}));
vi.mock('./needs-attention', () => ({
  CompactNeedsAttention: (props: { onAsk: (pod: ProblemPod) => void }) => {
    needsAttention.props = props;
    return <div data-testid="needs-attention">{JSON.stringify(props)}</div>;
  },
}));

const { OverviewGlance } = await import('./glance');

const propsOf = (testId: string) => JSON.parse(screen.getByTestId(testId).textContent ?? '{}');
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

beforeEach(() => {
  vi.clearAllMocks();
  needsAttention.props = null;
});

describe('OverviewGlance', () => {
  it('names the cluster, spelled out, and hands the compact sections their part', async () => {
    const pods = { running: 1, failing: 1, pending: 0, total: 2 };
    overview.current = {
      active: true,
      syncing: true,
      live: true,
      failed: false,
      nodes: { ready: 1, total: 1 },
      pods,
      problems: { count: 1, rows: [POD] },
    };
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    expect(screen.getByRole('link', { name: 'Open Overview' }).parentElement).toHaveTextContent(
      'prod\\u{200B}Open Overview',
    );
    expect(propsOf('tiles')).toEqual({ nodes: { ready: 1, total: 1 }, pods, live: true, compact: true });
    expect(propsOf('needs-attention')).toMatchObject({ problems: { count: 1 }, syncing: true, canAsk: true });
  });

  // The counts are the namespace scope's, so a quiet namespace must not read as a quiet cluster.
  it('names the namespace scope beside the cluster, keeping it room of its own', async () => {
    overview.current = { active: true, syncing: false, live: true, failed: false };
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />, '/dashboard?namespace=shop');
    expect(screen.getByTitle('shop')).toHaveClass('shrink-0', 'max-w-1/2');
    expect(screen.getByTitle('prod\\u{200B}')).toHaveClass('min-w-0', 'truncate');
    expect(screen.getByRole('link', { name: 'Open Overview' }).parentElement).toHaveTextContent(
      'prod\\u{200B}· shopOpen Overview',
    );
  });

  it('hands the rows whether the draft takes a question now', async () => {
    overview.current = { active: true, syncing: false, live: true, failed: false };
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk={false} />);
    expect(propsOf('needs-attention')).toMatchObject({ canAsk: false });
  });

  it('says its counts may be short while the cache catches up, and only then', async () => {
    overview.current = { active: true, syncing: true, live: true, failed: false };
    const view = await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    expect(
      within(screen.getByText('Still syncing — counts may be incomplete.')).getByTestId('syncing-icon'),
    ).toBeVisible();
    view.unmount();

    overview.current = { active: true, syncing: false, live: true, failed: false };
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    expect(screen.queryByText(/Still syncing/)).not.toBeInTheDocument();
  });

  it('hands the caller a question about the pod a row asks about', async () => {
    overview.current = { active: true, syncing: false, live: true, failed: false, problems: { count: 1, rows: [POD] } };
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    needsAttention.props!.onAsk(POD);
    expect(onAsk).toHaveBeenCalledExactlyOnceWith('Why is pod web-1 in shop CrashLoopBackOff?');
  });

  it('opens the dashboard’s Overview, keeping the window’s scope', async () => {
    overview.current = { active: true, syncing: false, live: true, failed: false };
    const { router } = await renderOnDashboard(
      <OverviewGlance onAsk={onAsk} canAsk />,
      '/dashboard?cluster=c-prod&resource=pods',
    );
    act(() => screen.getByRole('link', { name: 'Open Overview' }).click());
    await waitFor(() => expect(router.state.location.search).toEqual({ cluster: 'c-prod', resource: 'overview' }));
  });

  it('says the overview could not be loaded when its watch was refused, not spin', async () => {
    overview.current = { active: true, syncing: false, live: false, failed: true };
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    expect(screen.getByText('The overview could not be loaded.')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Open Overview' })).toBeInTheDocument();
    expect(screen.queryByTestId('tiles')).not.toBeInTheDocument();
    expect(screen.queryByTestId('needs-attention')).not.toBeInTheDocument();
  });

  it('draws nothing without a synced cache', async () => {
    overview.current = { active: false, syncing: false, live: true, failed: false };
    await renderOnDashboard(<OverviewGlance onAsk={onAsk} canAsk />);
    expect(screen.queryByTestId('tiles')).not.toBeInTheDocument();
    expect(screen.queryByText('Open Overview')).not.toBeInTheDocument();
  });
});
