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

import { skipToken } from '@apollo/client/react';
import { render } from '@testing-library/react';

import { KUBE_CONFIG_WATCH } from '@/lib/graphql/dashboard/ops';

const mockUseSubscription = vi.fn();

vi.mock('@apollo/client/react', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@apollo/client/react')>()),
  useSubscription: (query: unknown, options: unknown) => mockUseSubscription(query, options),
}));

// The module reads the environment when it loads, so each test loads it fresh.
async function renderKubeConfigEffect(environment: string) {
  vi.resetModules();
  vi.doMock('@/app-config', () => ({ default: { environment } }));
  const { KubeConfigEffect } = await import('./kubeconfig');
  render(<KubeConfigEffect />);
}

beforeEach(() => {
  mockUseSubscription.mockReset().mockReturnValue({ data: undefined, loading: false });
});

afterEach(() => {
  vi.doUnmock('@/app-config');
});

describe('KubeConfigEffect', () => {
  it('watches the kubeconfig on the desktop', async () => {
    await renderKubeConfigEffect('desktop');
    expect(mockUseSubscription).toHaveBeenCalledWith(KUBE_CONFIG_WATCH, {});
  });

  it('skips the watch in the cluster', async () => {
    await renderKubeConfigEffect('cluster');
    expect(mockUseSubscription).toHaveBeenCalledWith(KUBE_CONFIG_WATCH, skipToken);
  });
});
