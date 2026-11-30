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

import { act, renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const { useQueryMock, setMock, reexecute } = vi.hoisted(() => ({
  useQueryMock: vi.fn(),
  setMock: vi.fn(),
  reexecute: vi.fn(),
}));
vi.mock('urql', () => ({ useQuery: useQueryMock, useMutation: () => [{}, setMock] }));

const { useCustomInstructions } = await import('./custom-instructions');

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

  it('saves for its scope, answers null once stored, and asks again', async () => {
    setMock.mockResolvedValue({ data: { customInstructionsSet: 'x' } });
    const { result } = renderHook(() => useCustomInstructions('prod'));
    let refusal: string | null = 'unset';
    await act(async () => {
      refusal = await result.current.save('x');
    });
    expect(setMock).toHaveBeenCalledWith({ clusterID: 'prod', text: 'x' });
    expect(refusal).toBeNull();
    expect(reexecute).toHaveBeenCalledWith({ requestPolicy: 'network-only' });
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
