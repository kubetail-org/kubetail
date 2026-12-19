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

import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';

import type { ModelProviderCredentialState } from './provider-credentials';

// The seams: the watch's frames, folded by the hook's own reducer, and the
// client's mutation, answering the result each test stages.
const { watch, client } = vi.hoisted(() => {
  const frames: { frames?: unknown[]; options?: unknown } = {};
  return { watch: frames, client: { mutation: vi.fn() } };
});
vi.mock('@/lib/graphql/use-folded-subscription', () => ({
  perFrame:
    <D, R>(step: (prev: R | undefined, frame: D) => R) =>
    (prev: R | undefined, frames: D[]) =>
      frames.reduce<R | undefined>(step, prev),
  useFoldedSubscription: (_args: unknown, reduce: (prev: unknown, frames: unknown[]) => unknown, options: unknown) => {
    watch.options = options;
    return { data: watch.frames ? reduce(undefined, watch.frames) : undefined, connected: true };
  },
}));
vi.mock('@/gql', () => ({
  graphql: (source: string) => ({ name: /(?:mutation|subscription) (\w+)/.exec(source)![1] }),
}));
vi.mock('urql', () => ({ useClient: () => client }));

const { useOpenModelProviderKeys, useProviderCredentials } = await import('./provider-credentials');

function credential(c: Partial<ModelProviderCredentialState> = {}): ModelProviderCredentialState {
  return {
    id: 'groq',
    label: 'Groq',
    keyVariable: 'GROQ_API_KEY',
    host: null,
    source: 'None',
    hasEnvironmentKey: false,
    hasSavedKey: false,
    failure: null,
    enabled: true,
    ...c,
  };
}

// answers makes the next mutation fail with code, '' for a failure with no
// code, or succeed with none.
function answers(code?: string) {
  const error = code === undefined ? undefined : { graphQLErrors: code ? [{ extensions: { code } }] : [] };
  client.mutation.mockReturnValueOnce({ toPromise: () => Promise.resolve({ data: error ? undefined : {}, error }) });
}

beforeEach(() => {
  watch.frames = undefined;
  client.mutation.mockReset();
});

describe('useProviderCredentials', () => {
  it('has not loaded before the first frame, then holds the latest list', () => {
    const { result, rerender } = renderHook(() => useProviderCredentials());
    expect(result.current).toMatchObject({ credentials: [], snapshotComplete: false });

    watch.frames = [
      { modelProviderCredentialsStateWatch: [credential()] },
      { modelProviderCredentialsStateWatch: [credential({ source: 'SavedKey', hasSavedKey: true })] },
    ];
    rerender();
    expect(result.current.snapshotComplete).toBe(true);
    expect(result.current.credentials).toEqual([credential({ source: 'SavedKey', hasSavedKey: true })]);
    expect(watch.options).toEqual({ unshared: true });
  });

  it.each([
    [undefined, 'saved'],
    ['KUBETAIL_VALIDATION_ERROR', 'bad-key'],
    ['KUBETAIL_MODEL_PROVIDER_KEY_NOT_SAVED', 'not-saved'],
    ['INTERNAL_SERVER_ERROR', 'failed'],
    ['', 'failed'],
  ] as const)('maps a save answering %s to %s', async (code, outcome) => {
    const { result } = renderHook(() => useProviderCredentials());
    answers(code);
    await expect(result.current.saveKey('groq', 'gsk-0123456789abcdef')).resolves.toBe(outcome);
    expect(client.mutation).toHaveBeenCalledWith(
      { name: 'ModelProviderKeySave' },
      { providerID: 'groq', key: 'gsk-0123456789abcdef' },
      SHOWS_OWN_ERROR,
    );
  });

  it('removes a key and says whether it went', async () => {
    const { result } = renderHook(() => useProviderCredentials());
    answers();
    await expect(result.current.deleteKey('groq')).resolves.toBe(true);
    answers('KUBETAIL_MODEL_PROVIDER_KEY_NOT_DELETED');
    await expect(result.current.deleteKey('groq')).resolves.toBe(false);
    expect(client.mutation).toHaveBeenLastCalledWith({ name: 'ModelProviderKeyDelete' }, { providerID: 'groq' });
  });

  it('turns a provider on or off and says whether it took', async () => {
    const { result } = renderHook(() => useProviderCredentials());
    answers();
    await expect(result.current.setEnabled('groq', false)).resolves.toBe(true);
    expect(client.mutation).toHaveBeenLastCalledWith(
      { name: 'ModelProviderEnabledSet' },
      { providerID: 'groq', enabled: false },
    );
    answers('KUBETAIL_VALIDATION_ERROR');
    await expect(result.current.setEnabled('groq', true)).resolves.toBe(false);
  });
});

describe('useOpenModelProviderKeys', () => {
  it('opens a key page through Local-Server, naming only the provider', async () => {
    const { result } = renderHook(() => useOpenModelProviderKeys());
    answers();
    await expect(result.current('anthropic')).resolves.toBe(true);
    expect(client.mutation).toHaveBeenCalledExactlyOnceWith(
      { name: 'ModelProviderKeysOpen' },
      { providerID: 'anthropic' },
      SHOWS_OWN_ERROR,
    );
  });

  it('says when the page did not open', async () => {
    const { result } = renderHook(() => useOpenModelProviderKeys());
    answers('');
    await expect(result.current('anthropic')).resolves.toBe(false);
  });

  it('takes a rejected open as one that did not open, and opens again after it', async () => {
    const { result } = renderHook(() => useOpenModelProviderKeys());
    client.mutation.mockReturnValueOnce({ toPromise: () => Promise.reject(new Error('open failed')) });
    await expect(result.current('anthropic')).resolves.toBe(false);

    answers();
    await expect(result.current('anthropic')).resolves.toBe(true);
    expect(client.mutation).toHaveBeenCalledTimes(2);
  });

  it('joins an open still in flight, and opens again once it settles', async () => {
    const { result } = renderHook(() => useOpenModelProviderKeys());
    let settle!: (answer: { error?: unknown }) => void;
    client.mutation.mockReturnValueOnce({
      toPromise: () =>
        new Promise((resolve) => {
          settle = resolve;
        }),
    });

    const first = result.current('anthropic');
    const second = result.current('anthropic');
    expect(client.mutation).toHaveBeenCalledOnce();
    settle({});
    await expect(first).resolves.toBe(true);
    await expect(second).resolves.toBe(true);

    answers();
    await expect(result.current('anthropic')).resolves.toBe(true);
    expect(client.mutation).toHaveBeenCalledTimes(2);
  });
});
