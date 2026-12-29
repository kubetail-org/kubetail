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

import { render } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import type { StatusVerdict } from '@/lib/cluster-cached-data-objects';

import { ObjectStatusPill } from './object-status-pill';

describe('ObjectStatusPill', () => {
  it.each<[StatusVerdict, string]>([
    ['ok', 'ok'],
    ['pending', 'attention'],
    ['failing', 'error'],
    ['paused', 'muted'],
  ])('draws a %s verdict in the %s tone', (verdict, tone) => {
    const { container } = render(<ObjectStatusPill label="x" verdict={verdict} />);
    expect(container.firstChild).toHaveAttribute('data-tone', tone);
  });

  // In a table, a green background on every healthy row is noise.
  it('draws an ok verdict on a muted badge', () => {
    const { container } = render(<ObjectStatusPill label="Running" verdict="ok" />);
    expect(container.firstChild).toHaveAttribute('data-variant', 'secondary');
  });
});
