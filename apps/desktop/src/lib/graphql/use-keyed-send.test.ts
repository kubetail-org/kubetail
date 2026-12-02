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
import { CombinedError } from 'urql';
import { expect, it, vi } from 'vitest';

import { useKeyedSend } from './use-keyed-send';

const refused = new CombinedError({
  graphQLErrors: [{ message: 'no such row', extensions: { code: 'KUBETAIL_RECORD_NOT_FOUND' } }],
});

it('sends one in flight per key, and holds a key’s refusal until its next send', async () => {
  let answer!: (r: { error?: CombinedError }) => void;
  const send = vi.fn(
    (_key: string, _n: number) =>
      new Promise<{ error?: CombinedError }>((resolve) => {
        answer = resolve;
      }),
  );
  const { result } = renderHook(() => useKeyedSend(send));

  let first!: Promise<void>;
  act(() => {
    first = result.current.run('a', 1);
    void result.current.run('a', 2);
  });
  expect(send).toHaveBeenCalledTimes(1);
  expect(result.current.pending).toEqual(new Set(['a']));

  await act(async () => {
    answer({ error: refused });
    await first;
  });
  expect(result.current.pending).toEqual(new Set());
  expect(result.current.errors.get('a')).toBeTruthy();

  let second!: Promise<void>;
  act(() => {
    second = result.current.run('a', 3);
  });
  expect(result.current.errors.has('a')).toBe(false);
  await act(async () => {
    answer({});
    await second;
  });
  expect(send).toHaveBeenLastCalledWith('a', 3);
  expect(result.current.errors.has('a')).toBe(false);
});

it('frees a key whose send throws', async () => {
  const send = vi.fn((_key: string) => Promise.reject(new Error('torn down')));
  const { result } = renderHook(() => useKeyedSend(send));
  await act(() => expect(result.current.run('a')).rejects.toThrow('torn down'));
  expect(result.current.pending).toEqual(new Set());
  await act(() => expect(result.current.run('a')).rejects.toThrow('torn down'));
  expect(send).toHaveBeenCalledTimes(2);
});
