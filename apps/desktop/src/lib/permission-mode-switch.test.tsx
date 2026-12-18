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
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const { setMock } = vi.hoisted(() => ({ setMock: vi.fn() }));
vi.mock('urql', () => ({ useMutation: () => [{}, setMock] }));
vi.mock('@/gql', () => ({ graphql: () => ({}) }));

const { ChatSwitchProvider } = await import('./chat-switch');
const { usePermissionModeSwitch } = await import('./permission-mode-switch');

const wrapper = ({ children }: { children: ReactNode }) => <ChatSwitchProvider>{children}</ChatSwitchProvider>;

beforeEach(() => {
  vi.clearAllMocks();
});

describe('usePermissionModeSwitch', () => {
  const renderSwitch = (watchedRevision: number | undefined) =>
    renderHook(({ revision }) => usePermissionModeSwitch('c1', revision), {
      wrapper,
      initialProps: { revision: watchedRevision },
    });

  it("sets the chat's mode, and is switching until the watch shows the revision it committed", async () => {
    setMock.mockResolvedValue({
      data: { chatPermissionModeSet: { id: 'c1', permissionMode: 'ReadOnly', revision: 4 } },
    });
    const { result, rerender } = renderSwitch(3);

    await act(async () => {
      result.current.setPermissionMode('ReadOnly');
    });
    expect(setMock).toHaveBeenCalledWith({ chatID: 'c1', mode: 'ReadOnly' });
    expect(result.current.switching).toBe(true);

    rerender({ revision: 4 });
    expect(result.current.switching).toBe(false);
  });

  it('stops switching when the mutation is refused', async () => {
    setMock.mockResolvedValue({ error: { graphQLErrors: [{ extensions: { code: 'KUBETAIL_VALIDATION_ERROR' } }] } });
    const { result } = renderSwitch(3);

    await act(async () => {
      result.current.setPermissionMode('Manual');
    });
    expect(result.current.switching).toBe(false);
  });
});
