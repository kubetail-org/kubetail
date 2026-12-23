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

// The seam: the watch's frames, folded by the hook's own reducer, and its error.
const { watch } = vi.hoisted(() => {
  const seam: { frames: unknown[]; phase: string; error?: unknown; options?: unknown; restart?: unknown } = {
    frames: [],
    phase: 'live',
  };
  return { watch: seam };
});
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: (
    _args: unknown,
    reduce: { (prev: unknown, frames: unknown[]): unknown; restart?: unknown },
    options: unknown,
  ) => {
    watch.options = options;
    watch.restart = reduce.restart;
    return {
      data: watch.frames.length ? reduce(undefined, watch.frames) : undefined,
      error: watch.error,
      phase: watch.phase,
    };
  },
}));
vi.mock('@/gql', () => ({ graphql: () => ({}) }));

const { useSandboxCloudAccess } = await import('./sandbox-cloud-access');

const access = () => renderHook(() => useSandboxCloudAccess()).result.current;
const frame = (enabled: boolean) => ({
  sandboxCloudAccessStateWatch: [
    { target: 'AWS', enabled },
    { target: 'GCP', enabled: true },
  ],
});

beforeEach(() => {
  watch.frames = [];
  watch.phase = 'live';
  watch.error = undefined;
});

describe('useSandboxCloudAccess', () => {
  it('is undefined until the server answers', () => {
    expect(access()).toEqual({ platforms: undefined, readFailed: false });
  });

  it("answers each of the build's platforms, on or off, as the last frame has them", () => {
    watch.frames = [frame(true), frame(false)];
    expect(access()).toEqual({
      platforms: [
        { target: 'AWS', enabled: false },
        { target: 'GCP', enabled: true },
      ],
      readFailed: false,
    });
    expect(watch.options).toEqual({ unshared: true });
  });

  // A stale switch would offer a platform turned off during the outage.
  it('holds nothing through a reconnect', () => {
    access();
    expect(watch.restart).toBeUndefined();
  });

  // The fold keeps its value until the reconnect opens.
  it('answers no platforms from the moment the connection drops', () => {
    watch.frames = [frame(true)];
    watch.phase = 'reconnecting';
    watch.error = { graphQLErrors: [], networkError: new Error('closed') };
    expect(access()).toEqual({ platforms: undefined, readFailed: false });
  });

  it('says the read failed, and answers no platforms, over the ones an earlier frame had', () => {
    watch.frames = [frame(true)];
    watch.error = { graphQLErrors: [new Error('could not read the switches')] };
    expect(access()).toEqual({ platforms: undefined, readFailed: true });
  });

  it('does not take a lost connection for a failed read', () => {
    watch.error = { graphQLErrors: [], networkError: new Error('closed') };
    expect(access()).toEqual({ platforms: undefined, readFailed: false });
  });
});
