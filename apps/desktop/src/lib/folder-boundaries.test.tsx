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

// The seam: the watch's frames, folded by the hook's own reducer.
const { useFoldedSubscriptionMock, watch } = vi.hoisted(() => ({
  useFoldedSubscriptionMock: vi.fn(),
  watch: {} as { frames?: unknown[]; phase?: string },
}));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
vi.mock('@/gql', () => ({ graphql: (source: string) => /subscription (\w+)/.exec(source)![1] }));

const { useFolderBoundariesStateWatch } = await import('./folder-boundaries');

const boundaries = { never: ['/Users/ren/.ssh'], closed: ['/Users/ren/Documents'], wide: ['/Users/ren', '/Users'] };

beforeEach(() => {
  vi.clearAllMocks();
  watch.frames = undefined;
  watch.phase = undefined;
  useFoldedSubscriptionMock.mockImplementation((_args, reduce) => ({
    data: watch.frames && reduce(undefined, watch.frames),
    connected: true,
    phase: watch.phase ?? (watch.frames ? 'live' : 'connecting'),
  }));
});

describe('useFolderBoundariesStateWatch', () => {
  it('is undefined until the watch answers', () => {
    const { result } = renderHook(() => useFolderBoundariesStateWatch());
    expect(result.current).toBeUndefined();
  });

  it('follows the watch, unshared, so a form mounting beside a list gets the first frame', () => {
    const { result, rerender } = renderHook(() => useFolderBoundariesStateWatch());
    expect(useFoldedSubscriptionMock).toHaveBeenCalledWith(
      { query: 'FolderBoundariesStateWatch' },
      expect.any(Function),
      {
        unshared: true,
      },
    );
    watch.frames = [{ folderBoundariesStateWatch: boundaries }];
    rerender();
    expect(result.current).toEqual(boundaries);

    watch.frames.push({ folderBoundariesStateWatch: { ...boundaries, wide: ['/home/ren', '/home'] } });
    rerender();
    expect(result.current?.wide).toEqual(['/home/ren', '/home']);
  });

  // A grant must not go out under a wide warning from before a restart.
  it('is not held through a reconnect', () => {
    renderHook(() => useFolderBoundariesStateWatch());
    const [, reduce] = useFoldedSubscriptionMock.mock.calls[0] as [unknown, { restart?: unknown }];
    expect(reduce.restart).toBeUndefined();
  });

  // A drop keeps its connection's frame until the next open, and a grant made meanwhile
  // must still wait for the boundaries as they are.
  it('is undefined from a drop until its replay lands', () => {
    watch.frames = [{ folderBoundariesStateWatch: boundaries }];
    watch.phase = 'reconnecting';
    const { result } = renderHook(() => useFolderBoundariesStateWatch());
    expect(result.current).toBeUndefined();
  });

  // Local-Server sends the lists null when it could not read the sandbox's
  // folders in time: unknown, not empty.
  it('keeps a list unknown as null', () => {
    watch.frames = [{ folderBoundariesStateWatch: { never: null, closed: null, wide: null } }];
    const { result } = renderHook(() => useFolderBoundariesStateWatch());
    expect(result.current).toEqual({ never: null, closed: null, wide: null });
  });
});
