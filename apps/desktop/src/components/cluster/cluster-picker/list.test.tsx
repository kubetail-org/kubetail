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
import { describe, expect, it, vi } from 'vitest';

import type { Cluster } from '@/lib/clusters';
import type { KubeClusterEntry, KubeContextInfo } from '@/lib/kube-config';
import { visibleTitle } from '@/lib/visible-text';
import { clusterRecord, expectCodeText } from '@/test-utils';

import { ClusterList } from './list';

// Its record's id is `clusterRecord`'s for the same context.
const context = (name: string, clusterEntry: KubeClusterEntry | null = null): KubeContextInfo => ({
  clusterID: `id-${name}`,
  name,
  cluster: name,
  user: name,
  clusterEntry,
  hasClientCertificate: false,
});

function renderList({
  names = ['prod', 'staging', 'dev'],
  current = 'id-staging',
  clusters = [],
  onSelect = vi.fn<(id: string) => void>(),
  contexts = names.map((name) => context(name)),
}: {
  names?: string[];
  // null for a window whose record is not ready.
  current?: string | null;
  clusters?: Cluster[] | null;
  onSelect?: (id: string) => void;
  contexts?: KubeContextInfo[];
} = {}) {
  render(
    <ClusterList
      contexts={contexts}
      currentID={current ?? undefined}
      clusters={clusters}
      onSelect={onSelect}
      filterRef={{ current: null }}
    />,
  );
  return onSelect;
}

const rows = () => screen.getAllByRole('button');
const row = (name: string) => screen.getByText(name, { selector: '[data-testid="cluster-name"]' }).closest('button')!;

describe('ClusterList', () => {
  it('renders a row per context, the current one first and marked current', () => {
    renderList();
    expect(rows().map((r) => within(r).getByTestId('cluster-name').textContent)).toEqual(['staging', 'prod', 'dev']);
    expect(row('staging')).toHaveAttribute('aria-current', 'true');
    expect(row('prod')).not.toHaveAttribute('aria-current');
  });

  // A window waiting on its record marks no row current.
  it('marks no row current without a current ID', () => {
    renderList({ current: null });
    expect(rows().map((r) => within(r).getByTestId('cluster-name').textContent)).toEqual(['prod', 'staging', 'dev']);
    expect(rows().some((r) => r.hasAttribute('aria-current'))).toBe(false);
  });

  it('shows a row’s record tone on its dot and its summary', () => {
    renderList({ clusters: [clusterRecord({ context: 'prod', connected: 'False' })] });
    expect(within(row('prod')).getByTestId('cluster-dot')).toHaveAttribute('data-tone', 'error');
    expect(within(row('prod')).getByText('Disconnected · Stalled')).toBeInTheDocument();
  });

  it('turns a syncing row’s arrow in place of its dot', () => {
    renderList({ clusters: [clusterRecord({ context: 'prod', reason: 'Resuming' })] });
    expect(within(row('prod')).getByTestId('cluster-dot')).toHaveAttribute('data-syncing');
    expect(within(row('prod')).getByText('Active · Syncing')).toBeInTheDocument();
  });

  it('reads a context with no record as not reached', () => {
    renderList({ clusters: [clusterRecord({ context: 'prod' })] });
    expect(within(row('dev')).getByTestId('cluster-dot')).toHaveAttribute('data-tone', 'muted');
    expect(within(row('dev')).getByText('Not reached')).toBeInTheDocument();
  });

  it('reads every context as not reached before the clusters snapshot lands', () => {
    renderList({ clusters: null });
    expect(screen.getAllByText('Not reached')).toHaveLength(3);
  });

  it('shows the TLS badge on a row whose cluster is not verified, and not otherwise', () => {
    renderList({
      contexts: [
        context('prod', { server: 'https://prod:6443', insecureSkipTLSVerify: false, hasCertificateAuthority: true }),
        context('dev', { server: 'https://dev:6443', insecureSkipTLSVerify: true, hasCertificateAuthority: false }),
        context('local', { server: 'localhost:8080', insecureSkipTLSVerify: false, hasCertificateAuthority: false }),
        {
          ...context('certs', { server: 'certs:6443', insecureSkipTLSVerify: false, hasCertificateAuthority: false }),
          hasClientCertificate: true,
        },
      ],
      current: 'id-prod',
    });
    expect(within(row('dev')).getByText('Unverified TLS')).toBeInTheDocument();
    expect(within(row('local')).getByText('Unverified TLS')).toBeInTheDocument();
    expect(within(row('prod')).queryByText('Unverified TLS')).not.toBeInTheDocument();
    expect(within(row('certs')).queryByText('Unverified TLS')).not.toBeInTheDocument();
  });

  it('calls onSelect with a row’s cluster ID on its click', async () => {
    const user = userEvent.setup();
    const onSelect = renderList();
    await user.click(row('dev'));
    expect(onSelect).toHaveBeenCalledWith('id-dev');
  });

  it('hides the filter at five contexts', () => {
    renderList({ names: ['a', 'b', 'c', 'd', 'e'], current: 'id-a' });
    expect(screen.queryByRole('textbox', { name: 'Filter clusters' })).not.toBeInTheDocument();
  });

  it('shows the filter at six contexts, as code text', () => {
    renderList({ names: ['a', 'b', 'c', 'd', 'e', 'f'], current: 'id-a' });
    expectCodeText(screen.getByRole('textbox', { name: 'Filter clusters' }));
  });

  it('narrows the rows case-insensitively, and says so when none match', async () => {
    const user = userEvent.setup();
    renderList({ names: ['Prod-EU', 'prod-us', 'staging', 'dev', 'qa', 'perf'], current: 'id-staging' });
    const filter = screen.getByRole('textbox', { name: 'Filter clusters' });

    await user.type(filter, 'PROD');
    expect(screen.getAllByTestId('cluster-name').map((n) => n.textContent)).toEqual(['Prod-EU', 'prod-us']);

    await user.clear(filter);
    await user.type(filter, 'nothing');
    expect(screen.queryAllByTestId('cluster-name')).toHaveLength(0);
    expect(screen.getByText('No cluster matches.')).toBeInTheDocument();
  });

  it('picks the first visible row on Enter', async () => {
    const user = userEvent.setup();
    const onSelect = renderList({ names: ['prod', 'staging', 'dev', 'qa', 'perf', 'devtest'], current: 'id-prod' });

    await user.type(screen.getByRole('textbox', { name: 'Filter clusters' }), 'dev{Enter}');
    expect(onSelect).toHaveBeenCalledWith('id-dev');
  });

  // The omnibox's trigger draws a record's display name, which may not be its context's.
  it('matches a row by its record’s display name', async () => {
    const user = userEvent.setup();
    const names = ['prod-admin', 'staging', 'dev', 'qa', 'perf', 'ops'];
    const prod = {
      ...clusterRecord({ context: 'prod-admin' }),
      spec: { ...clusterRecord({ context: 'prod-admin' }).spec, name: 'Production' },
    };
    renderList({ names, current: null, clusters: [prod] });
    await user.type(screen.getByRole('textbox', { name: 'Filter clusters' }), 'Production');
    expect(screen.getAllByTestId('cluster-name').map((n) => n.textContent)).toEqual(['prod-admin']);
  });

  // A context's name is cluster data: two that differ by an invisible character must not
  // read the same, and the spelled-out form a user copies from the screen must find its row.
  it('spells out an invisible character in a row’s name, and matches its spelled-out form', async () => {
    const user = userEvent.setup();
    renderList({ names: ['prod\u202e', 'staging', 'dev', 'qa', 'perf', 'ops'], current: null });
    const name = screen.getAllByTestId('cluster-name')[0];
    expect(within(name).getByTitle('An invisible character')).toBeInTheDocument();
    expect(name.textContent).not.toContain('\u202e');
    // Pasted, as a copy would be: typed, its braces would read as key names.
    await user.click(screen.getByRole('textbox', { name: 'Filter clusters' }));
    await user.paste(visibleTitle('prod\u202e'));
    expect(screen.getAllByTestId('cluster-name')).toHaveLength(1);
  });

  it('holds every pick in a held list, by click and by Enter', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn<(id: string) => void>();
    render(
      <ClusterList
        contexts={['a', 'b', 'c', 'd', 'e', 'f'].map((name) => context(name))}
        currentID={undefined}
        clusters={[]}
        onSelect={onSelect}
        filterRef={{ current: null }}
        held
      />,
    );
    expect(row('b')).toBeDisabled();
    await user.type(screen.getByRole('textbox', { name: 'Filter clusters' }), 'b{Enter}');
    expect(onSelect).not.toHaveBeenCalled();
  });

  it('picks nothing on Enter when no row matches', async () => {
    const user = userEvent.setup();
    const onSelect = renderList({ names: ['a', 'b', 'c', 'd', 'e', 'f'], current: 'id-a' });

    await user.type(screen.getByRole('textbox', { name: 'Filter clusters' }), 'zzz{Enter}');
    expect(onSelect).not.toHaveBeenCalled();
  });
});
