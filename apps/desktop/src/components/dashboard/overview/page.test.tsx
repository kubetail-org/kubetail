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

import { fireEvent, render, screen, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ObjectRef } from '@/lib/object-actions';
import type { Overview } from '@/lib/overview';

const POD_REF = vi.hoisted(() => ({
  apiVersion: 'v1',
  resource: 'pods',
  kind: 'Pod',
  uid: 'u-db-0',
  namespace: 'shop',
  name: 'db-0',
}));

const { overview, cluster } = vi.hoisted(() => {
  const current: Overview = { active: true, syncing: false, live: true, failed: false };
  const active: { clusterID: string | undefined } = { clusterID: 'c1' };
  return { overview: { current }, cluster: active };
});
vi.mock('@/lib/overview', () => ({ useOverview: () => overview.current }));
vi.mock('@/lib/active-cluster', () => ({ useActiveCluster: () => ({ clusterID: cluster.clusterID }) }));
vi.mock('@/components/dashboard/object-yaml-dialog', () => ({
  ObjectYamlDialog: ({ object, onClose }: { object?: ObjectRef; onClose: () => void }) =>
    object ? (
      <div data-testid="yaml-dialog" data-object={`${object.namespace}/${object.name}`}>
        <button type="button" onClick={onClose}>
          close yaml
        </button>
      </div>
    ) : null,
}));
// Each section is covered by its own suite; this one checks what each is handed.
vi.mock('./tiles', () => ({ Tiles: (props: object) => <div data-testid="tiles">{JSON.stringify(props)}</div> }));
vi.mock('./needs-attention', () => ({
  NeedsAttention: ({ onViewYaml, ...props }: { onViewYaml: (object: ObjectRef) => void }) => (
    <div>
      <div data-testid="needs-attention">{JSON.stringify(props)}</div>
      <button type="button" onClick={() => onViewYaml(POD_REF)}>
        view yaml
      </button>
    </div>
  ),
}));
vi.mock('./namespaces', () => ({
  Namespaces: (props: object) => <div data-testid="namespaces">{JSON.stringify(props)}</div>,
}));
vi.mock('./recent-warnings', () => ({
  RecentWarnings: (props: object) => <div data-testid="recent-warnings">{JSON.stringify(props)}</div>,
}));

const { OverviewPage } = await import('./page');

const propsOf = (testId: string) => JSON.parse(screen.getByTestId(testId).textContent ?? '{}');

const LIVE: Overview = { active: true, syncing: false, live: true, failed: false };
const RECONNECTING: Overview = { active: false, syncing: false, live: false, failed: false };

// Draws the page, and returns a step to the next overview and cluster the window is on.
function renderThrough(first: [Overview, string | undefined]) {
  const show = ([next, clusterID]: [Overview, string | undefined]) => {
    overview.current = next;
    cluster.clusterID = clusterID;
  };
  show(first);
  const { rerender } = render(<OverviewPage />);
  return (next: [Overview, string | undefined]) => {
    show(next);
    rerender(<OverviewPage />);
  };
}

beforeEach(() => {
  cluster.clusterID = 'c1';
});

describe('OverviewPage', () => {
  it('hands each section its part of the overview', () => {
    const pods = { running: 1, failing: 1, pending: 2, total: 4 };
    const namespaces = { count: 5, workloads: 9, rows: [{ name: 'shop', workloads: 1, pods: 2 }] };
    const warnings = { count: 0, rows: [] };
    overview.current = {
      active: true,
      syncing: false,
      live: true,
      failed: false,
      nodes: { ready: 1, total: 1 },
      pods,
      problems: { count: 3, rows: [] },
      namespaces,
      warnings,
    };
    render(<OverviewPage />);
    expect(propsOf('tiles')).toEqual({ nodes: { ready: 1, total: 1 }, pods, namespaces, warnings, live: true });
    expect(propsOf('needs-attention')).toEqual({ problems: { count: 3, rows: [] }, syncing: false });
    expect(propsOf('namespaces')).toEqual({ namespaces });
    expect(propsOf('recent-warnings')).toEqual({ warnings, syncing: false });
    expect(screen.queryByText(/still syncing/i)).not.toBeInTheDocument();
  });

  it('draws every section while their data loads', () => {
    overview.current = { active: true, syncing: false, live: true, failed: false };
    render(<OverviewPage />);
    expect(propsOf('needs-attention')).toEqual({ syncing: false });
    expect(screen.getByTestId('recent-warnings')).toBeInTheDocument();
  });

  it('says the counts may be short while the cache catches up', () => {
    overview.current = {
      active: true,
      syncing: true,
      live: true,
      failed: false,
      pods: { running: 0, failing: 0, pending: 0, total: 0 },
      problems: { count: 0, rows: [] },
    };
    render(<OverviewPage />);
    expect(
      within(screen.getByText('Still syncing — counts may be incomplete.')).getByTestId('syncing-icon'),
    ).toBeVisible();
    expect(propsOf('needs-attention')).toEqual({ problems: { count: 0, rows: [] }, syncing: true });
    expect(propsOf('recent-warnings')).toEqual({ syncing: true });
  });

  it('says the cluster has no synced cache yet', () => {
    overview.current = { active: false, syncing: false, live: true, failed: false };
    render(<OverviewPage />);
    expect(screen.getByText(/no synced cache for this cluster yet/i)).toBeInTheDocument();
    expect(screen.queryByTestId('tiles')).not.toBeInTheDocument();
  });

  it('says the overview could not be loaded when its watch was refused, not spin', () => {
    overview.current = { active: true, syncing: false, live: false, failed: true };
    render(<OverviewPage />);
    expect(screen.getByText('The overview could not be loaded.')).toBeInTheDocument();
    expect(screen.queryByTestId('tiles')).not.toBeInTheDocument();
    expect(screen.queryByTestId('needs-attention')).not.toBeInTheDocument();
  });

  it('opens a problem pod’s YAML in a dialog, and closes it', () => {
    renderThrough([LIVE, 'c1']);
    fireEvent.click(screen.getByRole('button', { name: 'view yaml' }));
    expect(screen.getByTestId('yaml-dialog')).toHaveAttribute('data-object', 'shop/db-0');
    fireEvent.click(screen.getByRole('button', { name: 'close yaml' }));
    expect(screen.queryByTestId('yaml-dialog')).not.toBeInTheDocument();
  });

  // A reconnect masks the cluster until its snapshot lands, and the sections with it.
  it('keeps the YAML open through a reconnect to the same cluster', () => {
    const move = renderThrough([LIVE, 'c1']);
    fireEvent.click(screen.getByRole('button', { name: 'view yaml' }));
    move([RECONNECTING, undefined]);
    expect(screen.queryByTestId('needs-attention')).not.toBeInTheDocument();
    expect(screen.getByTestId('yaml-dialog')).toBeInTheDocument();
    move([LIVE, 'c1']);
    expect(screen.getByTestId('yaml-dialog')).toHaveAttribute('data-object', 'shop/db-0');
  });

  // In another cluster its watch would call the pod gone, or show a namesake.
  it('closes the YAML once the window is on another cluster', () => {
    const move = renderThrough([LIVE, 'c1']);
    fireEvent.click(screen.getByRole('button', { name: 'view yaml' }));
    move([LIVE, 'c2']);
    expect(screen.queryByTestId('yaml-dialog')).not.toBeInTheDocument();
  });
});
