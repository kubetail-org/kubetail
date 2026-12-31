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

import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, type Mock, vi } from 'vitest';

import type { Cluster } from '@/lib/clusters';
import { clusterRecord } from '@/test-utils';

const { mutations } = vi.hoisted(() => ({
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

const { ClusterCards } = await import('./cluster-cards');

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

const cards = () => screen.getAllByRole('listitem');

beforeEach(() => {
  vi.clearAllMocks();
});

describe('ClusterCards', () => {
  it('draws nothing before the clusters Bookmark', () => {
    const { container } = render(<ClusterCards clusters={null} phase="connecting" />);
    expect(container).toBeEmptyDOMElement();
  });

  it('says so when the clusters watch fails before its Bookmark', () => {
    render(<ClusterCards clusters={null} phase="failed" />);
    expect(screen.getByRole('alert')).toHaveTextContent('Couldn’t read the clusters in your kubeconfig');
  });

  it('says so when the kubeconfig holds no cluster', () => {
    render(<ClusterCards clusters={[]} phase="live" />);
    expect(screen.getByTestId('cluster-cards')).toHaveTextContent('No clusters found in your kubeconfig');
  });

  it('draws a card per cluster: its name, its kubeconfig cluster and a switch', () => {
    render(
      <ClusterCards
        clusters={[
          cluster({ context: 'minikube', kubeconfigName: 'minikube' }),
          cluster({ context: 'staging', name: 'Staging', enabled: false }),
        ]}
        phase="live"
      />,
    );
    expect(cards().map((c) => c.textContent)).toEqual(['minikubeminikube', 'Staginggke_acme_us-east1_staging']);
    expect(within(cards()[0]).getByRole('switch', { name: 'minikube' })).toBeChecked();
    expect(within(cards()[1]).getByRole('switch', { name: 'Staging' })).not.toBeChecked();
  });

  it('turns a cluster on or off through its switch alone', async () => {
    const c = cluster({ context: 'minikube' });
    render(<ClusterCards clusters={[c]} phase="live" />);
    const user = userEvent.setup();
    await user.click(cards()[0]);
    expect(mutations.ClusterEnabledSet).not.toHaveBeenCalled();
    await user.click(screen.getByRole('switch', { name: 'minikube' }));
    expect(mutations.ClusterEnabledSet).toHaveBeenCalledExactlyOnceWith({ id: c.id, enabled: false });
  });
});
