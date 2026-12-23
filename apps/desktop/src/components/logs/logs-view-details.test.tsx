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
import { describe, expect, it } from 'vitest';

import type { LogsViewAction } from '@/lib/logs-view';

import { LogsViewDetails } from './logs-view-details';

const action: LogsViewAction = {
  sources: [
    {
      namespace: 'prod',
      kind: 'Deployment',
      name: 'webapp',
      containers: ['app', 'istio-proxy'],
      allContainers: false,
      previous: false,
      uid: '',
    },
    {
      namespace: 'prod',
      kind: 'Pod',
      name: 'work\u202Eer-1',
      containers: [],
      allContainers: false,
      previous: true,
      uid: '',
    },
  ],
  filters: [{ field: 'Node', values: ['node-a', 'node-b'] }],
  grep: 'error|warn',
  anchor: { kind: 'At', at: '2026-10-08T14:02:00Z' },
  pinToEnd: false,
  resolvedAt: '2026-10-08T14:04:00Z',
};

describe('LogsViewDetails', () => {
  it('names every source, the filters and where the view opens', () => {
    render(<LogsViewDetails action={action} />);
    const items = screen.getAllByRole('listitem');
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent('Deployment webapp in prod (app, istio-proxy)');
    expect(items[1]).toHaveTextContent(/, previous instance$/);
    expect(screen.getByText(/^node:/)).toHaveTextContent('node: node-a, node-b');
    expect(screen.getByText(/^from /)).toHaveTextContent('from 2026-10-08T14:02:00.000Z');
  });

  it('says where the view opens and whether it is pinned', () => {
    render(<LogsViewDetails action={{ ...action, anchor: { kind: 'Tail', at: null }, pinToEnd: true }} />);
    expect(screen.getByText(/newest line/)).toHaveTextContent('at the newest line, pinned to the end');

    render(<LogsViewDetails action={{ ...action, anchor: { kind: 'Head', at: null } }} />);
    expect(screen.getByText(/^from the start$/)).toBeInTheDocument();
  });

  it('spells a reordering character in a name out, never drawing it', () => {
    render(<LogsViewDetails action={action} />);
    expect(screen.getByTitle('An invisible character')).toBeInTheDocument();
  });

  it('draws no filter line for a view with none', () => {
    render(<LogsViewDetails action={{ ...action, filters: [] }} />);
    expect(screen.queryByText(/^node:/)).not.toBeInTheDocument();
  });
});
