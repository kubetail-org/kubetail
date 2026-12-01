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

import { renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const { useFoldedSubscriptionMock, watch } = vi.hoisted(() => ({
  useFoldedSubscriptionMock: vi.fn(),
  watch: {} as { frames?: unknown[] },
}));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
vi.mock('@/gql', () => ({ graphql: (source: string) => /subscription (\w+)/.exec(source)![1] }));

const { useSandboxReads } = await import('./sandbox-reads');

const reads = {
  system: ['/usr'],
  toolchains: [{ name: 'asdf', folders: ['/Users/ren/.asdf'], read: ['/Users/ren/.asdf'] }],
  shell: ['/opt/zsh'],
};

beforeEach(() => {
  vi.clearAllMocks();
  watch.frames = undefined;
  useFoldedSubscriptionMock.mockImplementation((_args, reduce) => ({
    data: watch.frames && reduce(undefined, watch.frames),
    connected: true,
  }));
});

describe('useSandboxReads', () => {
  it('is undefined until the watch answers', () => {
    const { result } = renderHook(() => useSandboxReads());
    expect(result.current).toBeUndefined();
  });

  it('follows the watch: its last frame is what every command reads', () => {
    const { result, rerender } = renderHook(() => useSandboxReads());
    watch.frames = [{ sandboxReadsStateWatch: reads }];
    rerender();
    expect(result.current).toEqual(reads);

    watch.frames.push({ sandboxReadsStateWatch: { ...reads, system: ['/usr', '/nix/store'] } });
    rerender();
    expect(result.current?.system).toEqual(['/usr', '/nix/store']);
  });
});
