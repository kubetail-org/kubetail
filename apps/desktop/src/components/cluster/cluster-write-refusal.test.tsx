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
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ClusterWriteRefusal as Refusal } from '@/lib/cluster-writes';

const writes = vi.hoisted(() => ({ refused: new Map<string, Refusal>() }));
vi.mock('@/lib/cluster-writes', () => ({
  useClusterWrites: () => ({ refusal: (id: string) => writes.refused.get(id) }),
}));

const { ClusterWriteRefusal } = await import('./cluster-write-refusal');

beforeEach(() => writes.refused.clear());

describe('ClusterWriteRefusal', () => {
  it('draws nothing without a refusal', () => {
    const { container } = render(<ClusterWriteRefusal id="id-prod" name="prod" />);
    expect(container).toBeEmptyDOMElement();
  });

  it.each([
    [{ kind: 'enabled', value: true }, 'Couldn’t enable prod'],
    [{ kind: 'enabled', value: false }, 'Couldn’t disable prod'],
    [{ kind: 'default', value: true }, 'Couldn’t make prod the default'],
    [{ kind: 'default', value: false }, 'Couldn’t remove prod as the default'],
  ] as const)('names the cluster in %o', (refusal, text) => {
    writes.refused.set('id-prod', refusal);
    render(<ClusterWriteRefusal id="id-prod" name="prod" />);
    expect(screen.getByRole('alert')).toHaveTextContent(text);
  });

  it('spells out control characters in the name', () => {
    writes.refused.set('id-prod', { kind: 'enabled', value: true });
    render(<ClusterWriteRefusal id="id-prod" name={'pr\u0007od'} />);
    expect(screen.getByRole('alert')).not.toHaveTextContent('pr\u0007od');
  });
});
