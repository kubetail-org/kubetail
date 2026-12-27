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

const { useMutationMock, removeMock } = vi.hoisted(() => ({
  useMutationMock: vi.fn(),
  removeMock: vi.fn(),
}));
vi.mock('urql', () => ({ useMutation: useMutationMock }));
vi.mock('@/gql', () => ({ graphql: (source: string) => /mutation (\w+)/.exec(source)![1] }));

const { chatGrantsContext, useChatRuleRemove } = await import('./chat-grants');

beforeEach(() => {
  vi.clearAllMocks();
  useMutationMock.mockImplementation(() => [{}, removeMock]);
});

describe('useChatRuleRemove', () => {
  // A cached list of rules is asked again after the removal, an empty one too.
  it("removes a chat's rule under the context that names the rule's type", async () => {
    const { result } = renderHook(() => useChatRuleRemove());
    await result.current('c1', 'r1');
    expect(removeMock).toHaveBeenCalledWith({ chatID: 'c1', id: 'r1' }, chatGrantsContext);
    expect(chatGrantsContext.additionalTypenames).toEqual(['PermissionRule']);
  });
});
