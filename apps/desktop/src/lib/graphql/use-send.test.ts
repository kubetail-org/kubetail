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

import { useSend } from './use-send';

const refused = new CombinedError({
  graphQLErrors: [{ message: 'out of range', extensions: { code: 'KUBETAIL_VALIDATION_ERROR' } }],
});

it('is sending while a send is in flight, and holds its refusal until the next send', async () => {
  let answer!: (r: { error?: CombinedError }) => void;
  const send = vi.fn(
    (_days: number) =>
      new Promise<{ error?: CombinedError }>((resolve) => {
        answer = resolve;
      }),
  );
  const { result } = renderHook(() => useSend(send));

  let first!: Promise<void>;
  act(() => {
    first = result.current.run(400);
  });
  expect(send).toHaveBeenCalledWith(400);
  expect(result.current.sending).toBe(true);
  await act(async () => {
    answer({ error: refused });
    await first;
  });
  expect(result.current.sending).toBe(false);
  expect(result.current.error).toBeTruthy();

  let second!: Promise<void>;
  act(() => {
    second = result.current.run(7);
  });
  expect(result.current.error).toBeNull();
  await act(async () => {
    answer({});
    await second;
  });
  expect(result.current.error).toBeNull();
});

it('ends a send that throws', async () => {
  const send = vi.fn((_arg: number) => Promise.reject(new Error('torn down')));
  const { result } = renderHook(() => useSend(send));
  await act(() => expect(result.current.run(1)).rejects.toThrow('torn down'));
  expect(result.current.sending).toBe(false);
});
