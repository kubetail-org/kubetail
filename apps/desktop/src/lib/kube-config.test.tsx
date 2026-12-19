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

import { render, screen, act } from '@testing-library/react';
import { Provider as UrqlProvider } from 'urql';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { flushSubscriptionsSynchronously, mockTauriCore, pushClusters } from '@/test-utils';

// Mocks ---------------------------------------------------------------

// Frames pushed here are asserted on immediately.
flushSubscriptionsSynchronously();

const { invokeMock, channels, channelFor, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

const { createGraphqlClient } = await import('@/lib/graphql/client');
const { ClustersProvider } = await import('./clusters');
const { KubeConfigProvider, useKubeConfig, tlsUnverifiedReason } = await import('./kube-config');

// Lists the clusters on a stream the transport has opened, so the list reads live.
function listClusters(rows: Parameters<typeof pushClusters>[1]) {
  channelFor('clusterCollectionWatch').onmessage!(JSON.stringify({ type: 'open' }));
  pushClusters(channelFor, rows);
}

// Helpers -------------------------------------------------------------

const flush = () => act(async () => {});

// A probe that renders the derived kubeconfig so tests can assert on it.
function Probe() {
  const { kubeConfig } = useKubeConfig();
  return <div data-testid="probe">{kubeConfig === null ? 'null' : JSON.stringify(kubeConfig)}</div>;
}

function renderProvider() {
  return render(
    <UrqlProvider value={createGraphqlClient()}>
      <ClustersProvider>
        <KubeConfigProvider>
          <Probe />
        </KubeConfigProvider>
      </ClustersProvider>
    </UrqlProvider>,
  );
}

describe('useKubeConfig', () => {
  beforeEach(() => {
    invokeMock.mockReset();
    channels.length = 0;
    let id = 0;
    invokeMock.mockImplementation(async (cmd: string) => {
      if (cmd === 'graphql_subscribe') {
        id += 1;
        return id;
      }
      if (cmd === 'graphql_unsubscribe') return undefined;
      throw new Error(`unexpected ${cmd}`);
    });
  });

  it('excludes disabled and orphaned clusters from the context list', async () => {
    renderProvider();
    await flush();

    await act(async () => {
      pushClusters(channelFor, [
        { id: 'a', name: 'prod', enabled: true, present: true, current: true },
        { id: 'b', name: 'staging', enabled: false, present: true },
        { id: 'c', name: 'gone', enabled: true, present: false },
      ]);
    });

    const probe = screen.getByTestId('probe');
    const kubeConfig = JSON.parse(probe.textContent ?? '');
    expect(kubeConfig.contexts).toEqual([
      {
        clusterID: 'a',
        name: 'prod',
        cluster: 'prod-cluster',
        user: 'prod-user',
        clusterEntry: { server: 'https://prod.example:6443', insecureSkipTLSVerify: false },
      },
    ]);
    expect(kubeConfig.currentContext).toBe('prod');
  });

  // The window opens on the user's default cluster first, the kubeconfig's current
  // context second, and on nothing when neither is usable.
  it.each([
    { what: 'the default cluster wins over the current context', defaultID: 'b', currentID: 'a', expected: 'b' },
    { what: 'a disabled default cluster falls to the current context', defaultID: 'c', currentID: 'a', expected: 'a' },
    { what: 'an archived default cluster falls to the current context', defaultID: 'd', currentID: 'a', expected: 'a' },
    { what: 'no default cluster falls to the current context', defaultID: undefined, currentID: 'a', expected: 'a' },
    { what: "neither gives ''", defaultID: undefined, currentID: undefined, expected: '' },
  ])('defaultClusterID: $what', async ({ defaultID, currentID, expected }) => {
    renderProvider();
    await flush();

    await act(async () => {
      listClusters(
        [
          { id: 'a', name: 'prod' },
          { id: 'b', name: 'staging' },
          { id: 'c', name: 'off', enabled: false },
          { id: 'd', name: 'gone', present: false },
        ].map((r) => ({ ...r, current: r.id === currentID, isDefault: r.id === defaultID })),
      );
    });

    expect(JSON.parse(screen.getByTestId('probe').textContent ?? '').defaultClusterID).toBe(expected);
  });

  // A stale row of the default can say it is not the default, and would hand the window
  // to the current context for good.
  it('chooses no default while a cluster is unresolved', async () => {
    const defaultID = () => JSON.parse(screen.getByTestId('probe').textContent ?? '').defaultClusterID;
    renderProvider();
    await flush();
    await act(async () => {
      listClusters([{ id: 'a', name: 'prod', current: true }]);
    });
    expect(defaultID()).toBe('a');

    await act(async () => {
      channelFor('clusterCollectionWatch').onmessage!(
        JSON.stringify({
          type: 'next',
          payload: { data: { clusterCollectionWatch: { type: 'Modified', id: 'b', cluster: null } } },
        }),
      );
    });
    expect(defaultID()).toBe('');
  });

  // A held row whose cluster is unresolved may no longer be switchable; Settings keeps it.
  it('leaves an unresolved cluster out of the switchable contexts, keeping it in contexts', async () => {
    const ids = (key: 'contexts' | 'switchable') =>
      (JSON.parse(screen.getByTestId('probe').textContent ?? '')[key] as { clusterID: string }[]).map(
        (c) => c.clusterID,
      );
    renderProvider();
    await flush();
    await act(async () => {
      listClusters([
        { id: 'a', name: 'prod' },
        { id: 'b', name: 'staging' },
      ]);
    });
    await act(async () => {
      channelFor('clusterCollectionWatch').onmessage!(
        JSON.stringify({
          type: 'next',
          payload: { data: { clusterCollectionWatch: { type: 'Modified', id: 'b', cluster: null } } },
        }),
      );
    });
    expect(ids('contexts')).toEqual(['a', 'b']);
    expect(ids('switchable')).toEqual(['a']);
  });

  it('can switch only to a switchable record whose current row is read', async () => {
    function CanSwitchProbe() {
      const { canSwitchTo } = useKubeConfig();
      return <div data-testid="can">{JSON.stringify(['a', 'b', 'off', undefined].map(canSwitchTo))}</div>;
    }
    render(
      <UrqlProvider value={createGraphqlClient()}>
        <ClustersProvider>
          <KubeConfigProvider>
            <CanSwitchProbe />
          </KubeConfigProvider>
        </ClustersProvider>
      </UrqlProvider>,
    );
    await flush();
    expect(screen.getByTestId('can')).toHaveTextContent('[false,false,false,false]');

    await act(async () => {
      listClusters([
        { id: 'a', name: 'prod' },
        { id: 'b', name: 'staging' },
        { id: 'off', name: 'off', enabled: false },
      ]);
    });
    expect(screen.getByTestId('can')).toHaveTextContent('[true,true,false,false]');

    await act(async () => {
      channelFor('clusterCollectionWatch').onmessage!(
        JSON.stringify({
          type: 'next',
          payload: { data: { clusterCollectionWatch: { type: 'Modified', id: 'b', cluster: null } } },
        }),
      );
    });
    expect(screen.getByTestId('can')).toHaveTextContent('[true,false,false,false]');
  });

  // Every switcher reads this context; a value that moved on each draw would draw them all.
  it('hands its readers the same value while the clusters stand still', async () => {
    const seen: unknown[] = [];
    function Reader() {
      seen.push(useKubeConfig());
      return null;
    }
    const client = createGraphqlClient();
    const tree = () => (
      <UrqlProvider value={client}>
        <ClustersProvider>
          <KubeConfigProvider>
            <Reader />
          </KubeConfigProvider>
        </ClustersProvider>
      </UrqlProvider>
    );
    const view = render(tree());
    await flush();
    await act(async () => {
      pushClusters(channelFor, [{ id: 'a', name: 'prod', enabled: true, present: true, current: true }]);
    });

    const before = seen.length;
    view.rerender(tree());
    expect(seen.length).toBeGreaterThan(before);
    expect(seen.at(-1)).toBe(seen[before - 1]);
  });
});

describe('tlsUnverifiedReason', () => {
  it('names skip-verify, which the file states outright', () => {
    expect(tlsUnverifiedReason({ server: 'https://prod.example:6443', insecureSkipTLSVerify: true })).toBe(
      'skip-verify',
    );
  });

  // No certificate is presented at all, so the entry's own flag says nothing.
  it('names plain http, whatever the flag says', () => {
    expect(tlsUnverifiedReason({ server: 'http://localhost:8080', insecureSkipTLSVerify: false })).toBe('plain-http');
  });

  it('reads the scheme case-insensitively, and does not match https', () => {
    expect(tlsUnverifiedReason({ server: 'HTTP://localhost:8080', insecureSkipTLSVerify: false })).toBe('plain-http');
    expect(tlsUnverifiedReason({ server: 'https://prod.example:6443', insecureSkipTLSVerify: false })).toBeNull();
  });

  // An entry the kubeconfig never defined resolves to nothing, so there is no
  // connection to call unverified; the record's own isPresent reports that.
  it('says nothing about a missing entry', () => {
    expect(tlsUnverifiedReason(null)).toBeNull();
  });
});
