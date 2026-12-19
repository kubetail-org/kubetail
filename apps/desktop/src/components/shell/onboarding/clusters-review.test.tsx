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

import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, type Mock, vi } from 'vitest';

import type { Cluster } from '@/lib/clusters';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import { clusterRecord } from '@/test-utils';

const { state, mutations } = vi.hoisted(() => ({
  state: { clusters: null, phase: 'connecting' } as { clusters: Cluster[] | null; phase: SubscriptionPhase },
  mutations: {} as Record<string, Mock<(variables: unknown) => Promise<unknown>>>,
}));
vi.mock('urql', () => ({
  useMutation: (doc: string) => {
    mutations[doc] ??= vi.fn();
    return [{}, mutations[doc]];
  },
}));
// Each document is its name, so the mock can tell the mutations apart.
vi.mock('@/gql', () => ({ graphql: (source: string) => /(?:query|mutation|subscription) (\w+)/.exec(source)![1] }));
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: () => ({ clusters: state.clusters, phase: state.phase }),
}));

const { ClustersReview } = await import('./clusters-review');
const { ClusterWritesProvider } = await import('@/lib/cluster-writes');

type Row = {
  context: string;
  name?: string;
  kubeconfigName?: string;
  enabled?: boolean;
  isDefault?: boolean;
  present?: boolean;
  // The kubeconfig's current-context.
  current?: boolean;
};

// A cluster as useClusters serves it, in the state the row describes.
function cluster({
  context,
  name = '',
  kubeconfigName = `gke_acme_us-east1_${context}`,
  enabled = true,
  isDefault = false,
  present = true,
  current = false,
}: Row): Cluster {
  const c = clusterRecord({ context });
  const kubeconfig = c.status.source.kubeconfig!;
  return {
    ...c,
    spec: { ...c.spec, name, enabled, isDefault },
    status: {
      ...c.status,
      source: {
        kubeconfig: {
          ...kubeconfig,
          isPresent: present,
          isDefault: current,
          cluster: { ...kubeconfig.cluster, name: kubeconfigName },
        },
      },
    },
  };
}

const pill = () => screen.getByTestId('clusters-pill');

async function openReview() {
  const user = userEvent.setup();
  await user.click(within(pill()).getByRole('button', { name: 'Review' }));
  const dialog = await screen.findByRole('dialog', { name: 'Clusters' });
  return { user, dialog, rows: () => within(dialog).getAllByRole('listitem') };
}

beforeEach(() => {
  vi.clearAllMocks();
  for (const name of ['ClusterEnabledSet', 'ClusterDefaultSet']) {
    mutations[name] ??= vi.fn();
    mutations[name].mockResolvedValue({});
  }
  state.clusters = null;
  state.phase = 'live';
});

describe('ClustersReview', () => {
  it('draws nothing before the clusters Bookmark', () => {
    state.phase = 'connecting';
    const { container } = render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    expect(container).toBeEmptyDOMElement();
  });

  it('says so when the clusters watch fails before its Bookmark', () => {
    state.phase = 'failed';
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    expect(screen.getByRole('alert')).toHaveTextContent('Couldn’t read the clusters in your kubeconfig');
    expect(within(pill()).queryByRole('button')).toBeNull();
  });

  it('counts the clusters in the kubeconfig, leaving out archived ones', () => {
    state.clusters = [
      cluster({ context: 'prod' }),
      cluster({ context: 'staging', enabled: false }),
      cluster({ context: 'dev' }),
      cluster({ context: 'old', present: false }),
    ];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    expect(pill()).toHaveTextContent('3 clusters found in your kubeconfig');
    expect(within(pill()).getByRole('button', { name: 'Review' })).toBeInTheDocument();
  });

  it('says cluster for one', () => {
    state.clusters = [cluster({ context: 'prod' })];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    expect(pill()).toHaveTextContent('1 cluster found in your kubeconfig');
  });

  it('says so, with nothing to review, when the kubeconfig has no cluster', () => {
    state.clusters = [cluster({ context: 'old', present: false })];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    expect(pill()).toHaveTextContent('No clusters found in your kubeconfig');
    expect(within(pill()).queryByRole('button')).toBeNull();
  });

  it('lists each cluster by its name over its kubeconfig cluster name', async () => {
    state.clusters = [
      cluster({ context: 'prod', name: 'Production' }),
      cluster({ context: 'staging', kubeconfigName: 'gke_acme-staging_us-east1_staging' }),
      cluster({ context: 'old', present: false }),
    ];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { dialog, rows } = await openReview();

    expect(
      within(dialog).getByText(
        'Found in your kubeconfig. Kubetail adds the selected clusters, and the default one opens first.',
      ),
    ).toBeInTheDocument();
    expect(rows()).toHaveLength(2);
    const [prod, staging] = rows();
    expect(within(prod).getByText('Production')).toBeInTheDocument();
    expect(within(prod).getByText('gke_acme_us-east1_prod')).toBeInTheDocument();
    expect(within(staging).getByText('staging')).toBeInTheDocument();
    expect(within(staging).getByText('gke_acme-staging_us-east1_staging')).toBeInTheDocument();
  });

  it('checks the enabled clusters and writes a toggle through', async () => {
    state.clusters = [cluster({ context: 'prod' }), cluster({ context: 'staging', enabled: false })];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { user, dialog } = await openReview();

    const prod = within(dialog).getByRole('checkbox', { name: 'prod' });
    const staging = within(dialog).getByRole('checkbox', { name: 'staging' });
    expect(prod).toBeChecked();
    expect(staging).not.toBeChecked();

    await user.click(prod);
    expect(mutations.ClusterEnabledSet).toHaveBeenCalledWith({ id: 'id-prod', enabled: false });
    await user.click(staging);
    expect(mutations.ClusterEnabledSet).toHaveBeenCalledWith({ id: 'id-staging', enabled: true });
  });

  it('badges the default, offers Set as default on another enabled cluster, and nothing on a disabled one', async () => {
    state.clusters = [
      cluster({ context: 'prod', isDefault: true }),
      cluster({ context: 'staging' }),
      cluster({ context: 'off', enabled: false }),
    ];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { user, rows } = await openReview();

    const [prod, staging, off] = rows().map((r) => r.querySelector<HTMLElement>('[data-slot="default"]')!);
    expect(prod).toHaveTextContent('Default');
    expect(within(prod).queryByRole('button')).toBeNull();
    expect(off).toBeEmptyDOMElement();

    await user.click(within(staging).getByRole('button', { name: 'Set as default staging' }));
    expect(mutations.ClusterDefaultSet).toHaveBeenCalledWith({ id: 'id-staging', isDefault: true });
  });

  it('holds a checkbox while its write is in flight, and every Set as default while a pick is', async () => {
    let answerEnabled!: (result: unknown) => void;
    let answerDefault!: (result: unknown) => void;
    mutations.ClusterEnabledSet.mockReturnValueOnce(
      new Promise((resolve) => {
        answerEnabled = resolve;
      }),
    );
    mutations.ClusterDefaultSet.mockReturnValueOnce(
      new Promise((resolve) => {
        answerDefault = resolve;
      }),
    );
    state.clusters = [cluster({ context: 'prod' }), cluster({ context: 'staging' }), cluster({ context: 'dev' })];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { user, dialog } = await openReview();

    await user.click(within(dialog).getByRole('checkbox', { name: 'prod' }));
    expect(within(dialog).getByRole('checkbox', { name: 'prod' })).toHaveAttribute('aria-disabled', 'true');
    expect(within(dialog).getByRole('checkbox', { name: 'staging' })).not.toHaveAttribute('aria-disabled');
    // The row's other control waits too, so its writes reach Local-Server in order.
    expect(within(dialog).getByRole('button', { name: 'Set as default prod' })).toBeDisabled();

    await user.click(within(dialog).getByRole('button', { name: 'Set as default staging' }));
    expect(within(dialog).getByRole('button', { name: 'Set as default dev' })).toBeDisabled();
    expect(mutations.ClusterDefaultSet).toHaveBeenCalledExactlyOnceWith({ id: 'id-staging', isDefault: true });

    await act(async () => {
      answerEnabled({});
      answerDefault({});
    });
    expect(within(dialog).getByRole('checkbox', { name: 'prod' })).not.toHaveAttribute('aria-disabled');
    expect(within(dialog).getByRole('button', { name: 'Set as default dev' })).toBeEnabled();
  });

  it.each([
    ['enable', 'ClusterEnabledSet', 'Couldn’t disable prod'],
    ['default', 'ClusterDefaultSet', 'Couldn’t make prod the default'],
  ])('draws a refused %s write on its row', async (_, mutation, text) => {
    mutations[mutation].mockResolvedValueOnce({ error: new Error('refused') });
    state.clusters = [cluster({ context: 'prod' }), cluster({ context: 'staging', isDefault: true })];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { user, rows } = await openReview();
    const [prod, staging] = rows();

    if (mutation === 'ClusterEnabledSet') await user.click(within(prod).getByRole('checkbox'));
    else await user.click(within(prod).getByRole('button', { name: 'Set as default prod' }));
    expect(await within(prod).findByRole('alert')).toHaveTextContent(text);
    expect(within(staging).queryByRole('alert')).toBeNull();
  });

  // The badge marks what a new window opens on (`defaultCluster` in kube-config).
  it('badges the kubeconfig’s current-context while no cluster is picked as the default', async () => {
    state.clusters = [cluster({ context: 'prod' }), cluster({ context: 'minikube', current: true })];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { dialog, rows } = await openReview();

    const [prod, minikube] = rows().map((r) => r.querySelector<HTMLElement>('[data-slot="default"]')!);
    expect(minikube).toHaveTextContent('Default');
    expect(within(prod).getByRole('button', { name: 'Set as default prod' })).toBeInTheDocument();
    expect(within(dialog).getAllByText('Default')).toHaveLength(1);
  });

  it('badges the picked default over the current-context, unless the pick is disabled', async () => {
    state.clusters = [cluster({ context: 'prod', isDefault: true }), cluster({ context: 'minikube', current: true })];
    const { rerender } = render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { rows } = await openReview();
    const slots = () => rows().map((r) => r.querySelector<HTMLElement>('[data-slot="default"]')!);
    expect(slots()[0]).toHaveTextContent('Default');
    expect(slots()[1]).not.toHaveTextContent('Default');

    state.clusters = [
      cluster({ context: 'prod', isDefault: true, enabled: false }),
      cluster({ context: 'minikube', current: true }),
    ];
    rerender(<ClustersReview />);
    expect(slots()[0]).toBeEmptyDOMElement();
    expect(slots()[1]).toHaveTextContent('Default');
  });

  it('badges only a cluster a window can open on', async () => {
    const unsourced = cluster({ context: 'a', isDefault: true });
    state.clusters = [
      { ...unsourced, spec: { ...unsourced.spec, source: { kubeconfig: null } } },
      cluster({ context: 'b', current: true }),
    ];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { rows } = await openReview();

    const [a, b] = rows().map((r) => r.querySelector<HTMLElement>('[data-slot="default"]')!);
    expect(a).not.toHaveTextContent('Default');
    expect(b).toHaveTextContent('Default');
  });

  it('truncates long names, each titled with its whole value, and keeps the slot from shrinking', async () => {
    const context = 'a-very-long-kube-context-name-for-the-production-cluster-in-us-east1';
    const kubeconfigName = 'gke_acme-production-project-1234567_us-east1-b_production-cluster-primary';
    state.clusters = [cluster({ context, kubeconfigName })];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { rows } = await openReview();

    const [row] = rows();
    for (const text of [context, kubeconfigName]) {
      const el = within(row).getByTitle(text);
      expect(el).toHaveClass('truncate');
      expect(el).toHaveTextContent(text);
    }
    expect(within(row).getByRole('checkbox')).toHaveClass('shrink-0');
    expect(row.querySelector('[data-slot="default"]')).toHaveClass('w-27', 'shrink-0');
  });

  // Cluster data is attacker-controlled: an escape must be spelled out, never passed through.
  it('spells out control characters in the names and their titles', async () => {
    state.clusters = [cluster({ context: 'prod', name: 'prod\u001b[2J', kubeconfigName: 'gke‮' })];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { rows } = await openReview();

    const [row] = rows();
    expect(within(row).getAllByTitle('An invisible character')).toHaveLength(2);
    expect(within(row).getByTitle('gke\\u{202E}')).toBeInTheDocument();
    for (const raw of ['\u001b', '‮']) expect(row.textContent).not.toContain(raw);
  });

  it('stays closed when the clusters leave while it is open and one comes back', async () => {
    state.clusters = [cluster({ context: 'prod' })];
    const { rerender } = render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    await openReview();

    state.clusters = [];
    rerender(<ClustersReview />);
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());

    state.clusters = [cluster({ context: 'prod' })];
    rerender(<ClustersReview />);
    expect(within(pill()).getByRole('button', { name: 'Review' })).toBeInTheDocument();
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  // The clusters list holds its rows through a reconnect.
  it('stays open through a watch reconnect', async () => {
    state.clusters = [cluster({ context: 'prod' })];
    const { rerender } = render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { dialog } = await openReview();

    state.phase = 'reconnecting';
    rerender(<ClustersReview />);
    expect(dialog).toBeInTheDocument();
    expect(within(dialog).getByRole('checkbox', { name: 'prod' })).toBeInTheDocument();
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('closes on Done', async () => {
    state.clusters = [cluster({ context: 'prod' })];
    render(<ClustersReview />, { wrapper: ClusterWritesProvider });
    const { user, dialog } = await openReview();

    await user.click(within(dialog).getByRole('button', { name: 'Done' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  });
});
