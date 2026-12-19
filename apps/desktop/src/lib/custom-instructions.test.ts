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

import { act, renderHook, waitFor } from '@testing-library/react';
import { createElement, type ReactNode } from 'react';
import { type Exchange, makeResult } from 'urql';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { map, pipe } from 'wonka';

import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';

const { useQueryMock, setMock, reexecute } = vi.hoisted(() => ({
  useQueryMock: vi.fn(),
  setMock: vi.fn(),
  reexecute: vi.fn(),
}));
vi.mock('urql', async (importOriginal) => ({
  ...(await importOriginal<typeof import('urql')>()),
  useQuery: useQueryMock,
  useMutation: () => [{}, setMock],
}));

const { customInstructionsContext, useCustomInstructions } = await import('./custom-instructions');

// The answer is the scope's own unless a test says otherwise.
const answering = (over: object = {}) =>
  useQueryMock.mockImplementation(({ variables }) => [
    { data: { customInstructionsGet: 'Keep answers brief.' }, operation: { variables }, ...over },
    reexecute,
  ]);

beforeEach(() => {
  vi.clearAllMocks();
  answering();
});

describe('useCustomInstructions', () => {
  it("reads its scope's instructions", () => {
    const { result } = renderHook(() => useCustomInstructions('prod'));
    expect(result.current.text).toBe('Keep answers brief.');
    expect(result.current.loadFailed).toBe(false);
    expect(useQueryMock).toHaveBeenCalledWith(expect.objectContaining({ variables: { clusterID: 'prod' } }));
  });

  // A String carries no type for urql's cache to key on: the context names one.
  it('reads them again once a write naming its context lands, without a refocus', async () => {
    const urql = await vi.importActual<typeof import('urql')>('urql');
    useQueryMock.mockImplementation(urql.useQuery);
    let stored = 'Keep answers brief.';
    // Local-Server: a query answers what is stored, a mutation true.
    const server: Exchange = () => (ops$) =>
      pipe(
        ops$,
        map((op) =>
          makeResult(op, { data: op.kind === 'query' ? { customInstructionsGet: stored } : { memoryClear: true } }),
        ),
      );
    const client = new urql.Client({ url: 'http://server', exchanges: [urql.cacheExchange, server] });
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(urql.Provider, { value: client }, children);
    const { result } = renderHook(() => useCustomInstructions(null), { wrapper });
    await waitFor(() => expect(result.current.text).toBe('Keep answers brief.'));

    stored = '';
    await act(() => client.mutation('mutation { memoryClear }', {}, customInstructionsContext).toPromise());
    await waitFor(() => expect(result.current.text).toBe(''));
  });

  it("holds nothing while urql still answers another scope's query", () => {
    useQueryMock.mockImplementation(() => [
      { data: { customInstructionsGet: 'theirs' }, operation: { variables: { clusterID: 'dev' } } },
      reexecute,
    ]);
    const { result } = renderHook(() => useCustomInstructions(null));
    expect(result.current.text).toBeUndefined();
  });

  it('says when they could not be read', () => {
    answering({ data: undefined, error: new Error('down') });
    const { result } = renderHook(() => useCustomInstructions(null));
    expect(result.current.text).toBeUndefined();
    expect(result.current.loadFailed).toBe(true);
  });

  it('saves for its scope, naming its context, and answers null once stored', async () => {
    setMock.mockResolvedValue({ data: { customInstructionsSet: 'x' } });
    const { result } = renderHook(() => useCustomInstructions('prod'));
    let refusal: string | null = 'unset';
    await act(async () => {
      refusal = await result.current.save('x');
    });
    expect(setMock).toHaveBeenCalledWith(
      { clusterID: 'prod', text: 'x' },
      { ...customInstructionsContext, ...SHOWS_OWN_ERROR },
    );
    expect(refusal).toBeNull();
  });

  it.each([
    ['KUBETAIL_MEMORY_SECRET', 'This looks like a credential. Custom instructions never keep one.'],
    ['KUBETAIL_VALIDATION_ERROR', 'These instructions are too long. Shorten them.'],
    ['KUBETAIL_RECORD_NOT_FOUND', 'This cluster is gone.'],
    ['KUBETAIL_SOMETHING_ELSE', 'The instructions could not be saved.'],
  ])('words a %s refusal', async (code, words) => {
    setMock.mockResolvedValue({ error: { graphQLErrors: [{ extensions: { code } }] } });
    const { result } = renderHook(() => useCustomInstructions(null));
    let refusal: string | null = null;
    await act(async () => {
      refusal = await result.current.save('x');
    });
    expect(refusal).toBe(words);
  });

  it('asks again when the window regains focus, until it unmounts', () => {
    const { unmount } = renderHook(() => useCustomInstructions(null));
    window.dispatchEvent(new Event('focus'));
    expect(reexecute).toHaveBeenCalledTimes(1);
    unmount();
    window.dispatchEvent(new Event('focus'));
    expect(reexecute).toHaveBeenCalledTimes(1);
  });
});
