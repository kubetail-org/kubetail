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

import type { Tone } from '@/lib/tone';

import { ClusterStatusPill } from './pill';

describe('ClusterStatusPill', () => {
  it.each<[Tone, string, string]>([
    ['ok', 'Healthy', 'success'],
    ['attention', 'Degraded', 'warning'],
    ['error', 'Unhealthy', 'destructive'],
    ['muted', 'Inactive', 'secondary'],
  ])('words the %s tone as %s on a %s badge', (tone, label, variant) => {
    const { container } = render(<ClusterStatusPill tone={tone} />);
    expect(screen.getByText(label)).toBeInTheDocument();
    expect(container.firstChild).toHaveAttribute('data-tone', tone);
    expect(container.firstChild).toHaveAttribute('data-variant', variant);
  });

  it('says Syncing, with the turning arrow, while the cache syncs', () => {
    render(<ClusterStatusPill tone="ok" syncing />);
    expect(screen.getByText('Syncing')).toBeInTheDocument();
    expect(screen.queryByText('Healthy')).not.toBeInTheDocument();
    expect(screen.getByTestId('status-dot')).toHaveAttribute('data-syncing');
  });
});
