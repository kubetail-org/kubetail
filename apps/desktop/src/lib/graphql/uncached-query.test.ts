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

import { beforeEach, describe, expect, it, vi } from 'vitest';

const invokeMock = vi.fn();
vi.mock('@tauri-apps/api/core', () => ({
  invoke: (...args: unknown[]) => invokeMock(...args),
}));

const { uncachedQuery } = await import('./uncached-query');

const query = 'query V($name: String!) { value(name: $name) }' as never;

describe('uncachedQuery', () => {
  beforeEach(() => {
    invokeMock.mockReset();
  });

  it('asks the sidecar each time', async () => {
    invokeMock
      .mockResolvedValueOnce({ status: 200, body: '{"data":{"value":"vi"}}' })
      .mockResolvedValueOnce({ status: 200, body: '{"data":{"value":"nvim"}}' });

    expect((await uncachedQuery(query, { name: 'EDITOR' })).data).toEqual({ value: 'vi' });
    expect((await uncachedQuery(query, { name: 'EDITOR' })).data).toEqual({ value: 'nvim' });
    expect(invokeMock).toHaveBeenCalledTimes(2);
  });

  // A read sent while one with the same variables is in flight gets its own
  // answer, not the earlier one's.
  it('joins no read to one in flight', async () => {
    let first!: (answer: unknown) => void;
    invokeMock
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            first = resolve;
          }),
      )
      .mockResolvedValueOnce({ status: 200, body: '{"data":{"value":"nvim"}}' });

    const before = uncachedQuery(query, { name: 'EDITOR' });
    const after = uncachedQuery(query, { name: 'EDITOR' });
    expect((await after).data).toEqual({ value: 'nvim' });
    first({ status: 200, body: '{"data":{"value":"vi"}}' });
    expect((await before).data).toEqual({ value: 'vi' });
    expect(invokeMock).toHaveBeenCalledTimes(2);
  });
});
