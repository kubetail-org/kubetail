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

import { capabilitiesOf } from '@/test-utils';

const { setMock } = vi.hoisted(() => ({ setMock: vi.fn() }));
vi.mock('urql', () => ({ useMutation: () => [{}, setMock] }));
vi.mock('@/gql', () => ({ graphql: () => ({}) }));

const { ChatSwitchProvider } = await import('./chat-switch');
const { useChatSandboxSwitch } = await import('./chat-sandbox-switch');

const wrapper = ({ children }: { children: ReactNode }) => <ChatSwitchProvider>{children}</ChatSwitchProvider>;

type Chat = NonNullable<Parameters<typeof useChatSandboxSwitch>[1]>;

const chat = (revision: number, enabled: boolean, fullNetwork: boolean): Chat => ({
  revision,
  sandbox: { enabled, capabilities: capabilitiesOf(fullNetwork) },
});
const committed = (revision: number) => ({ data: { chatSandboxSet: { id: 'c1', revision } } });
const failed = { error: { networkError: new Error('server unreachable'), graphQLErrors: [] } };

const renderSwitch = (initial: Chat | undefined) =>
  renderHook(({ watched }: { watched: Chat | undefined }) => useChatSandboxSwitch('c1', watched), {
    wrapper,
    initialProps: { watched: initial },
  });

// A set answered by the test, so a press can land while it is out.
function deferred() {
  let answer!: (value: unknown) => void;
  setMock.mockReturnValueOnce(
    new Promise((resolve) => {
      answer = resolve;
    }),
  );
  return (value: unknown) => act(async () => answer(value));
}

beforeEach(() => {
  vi.resetAllMocks();
});

describe('useChatSandboxSwitch', () => {
  it("draws the chat's sandbox, unknown until the watch delivers the chat", () => {
    const { result, rerender } = renderSwitch(undefined);
    expect(result.current.sandbox).toBeUndefined();
    rerender({ watched: chat(1, true, false) });
    expect(result.current).toMatchObject({
      switching: false,
      sandbox: { enabled: true, capabilities: capabilitiesOf(false) },
    });
  });

  it('sets the field it is handed, and is switching until the watch shows the revision it committed', async () => {
    setMock.mockResolvedValue(committed(2));
    const { result, rerender } = renderSwitch(chat(1, true, true));

    await act(async () => result.current.setSandbox({ enabled: false }));
    expect(setMock).toHaveBeenCalledExactlyOnceWith({ id: 'c1', patch: { enabled: false } });
    expect(result.current).toMatchObject({
      switching: true,
      sandbox: { enabled: false, capabilities: capabilitiesOf(true) },
    });

    rerender({ watched: chat(2, false, true) });
    expect(result.current).toMatchObject({
      switching: false,
      sandbox: { enabled: false, capabilities: capabilitiesOf(true) },
    });
  });

  it('commits a press of one field made while the other is out, losing neither', async () => {
    const answer = deferred();
    setMock.mockResolvedValueOnce(committed(3));
    const { result, rerender } = renderSwitch(chat(1, false, false));

    act(() => result.current.setSandbox({ enabled: true }));
    act(() => result.current.setSandbox({ capabilities: { fullNetwork: true } }));
    expect(setMock).toHaveBeenCalledOnce();
    expect(result.current).toMatchObject({
      switching: true,
      sandbox: { enabled: true, capabilities: capabilitiesOf(true) },
    });

    await answer(committed(2));
    expect(setMock).toHaveBeenLastCalledWith({ id: 'c1', patch: { capabilities: { fullNetwork: true } } });
    rerender({ watched: chat(2, true, false) });
    expect(result.current).toMatchObject({
      switching: true,
      sandbox: { enabled: true, capabilities: capabilitiesOf(true) },
    });
    rerender({ watched: chat(3, true, true) });
    expect(result.current.switching).toBe(false);
  });

  it('sets each of two capabilities pressed while a set is out', async () => {
    const answer = deferred();
    setMock.mockResolvedValueOnce(committed(3));
    const { result } = renderSwitch(chat(1, true, false));

    act(() => result.current.setSandbox({ enabled: false }));
    act(() => result.current.setSandbox({ capabilities: { aws: false } }));
    act(() => result.current.setSandbox({ capabilities: { gcp: true } }));
    await answer(committed(2));

    expect(setMock).toHaveBeenLastCalledWith({ id: 'c1', patch: { capabilities: { aws: false, gcp: true } } });
    expect(result.current).toMatchObject({
      switching: true,
      sandbox: { enabled: false, capabilities: capabilitiesOf(false, { aws: false, gcp: true }) },
    });
  });

  it('merges the presses made while a set is out into one patch', async () => {
    const answer = deferred();
    setMock.mockResolvedValueOnce(committed(3));
    const { result } = renderSwitch(chat(1, true, false));

    act(() => result.current.setSandbox({ capabilities: { fullNetwork: true } }));
    act(() => result.current.setSandbox({ enabled: false }));
    act(() => result.current.setSandbox({ capabilities: { fullNetwork: false } }));
    await answer(committed(2));

    expect(setMock).toHaveBeenCalledTimes(2);
    expect(setMock).toHaveBeenLastCalledWith({
      id: 'c1',
      patch: { enabled: false, capabilities: { fullNetwork: false } },
    });
  });

  it('draws the set that held when the one after it fails', async () => {
    const answer = deferred();
    setMock.mockResolvedValueOnce(failed);
    const { result, rerender } = renderSwitch(chat(1, false, false));

    act(() => result.current.setSandbox({ enabled: true }));
    act(() => result.current.setSandbox({ capabilities: { fullNetwork: true } }));
    await answer(committed(2));
    expect(result.current).toMatchObject({
      switching: true,
      sandbox: { enabled: true, capabilities: capabilitiesOf(false) },
    });

    rerender({ watched: chat(2, true, false) });
    expect(result.current).toMatchObject({
      switching: false,
      sandbox: { enabled: true, capabilities: capabilitiesOf(false) },
    });
  });

  it("draws the chat's own sandbox again when the set fails", async () => {
    setMock.mockResolvedValue(failed);
    const { result } = renderSwitch(chat(1, true, false));

    await act(async () => result.current.setSandbox({ enabled: false }));
    expect(result.current).toMatchObject({
      switching: false,
      sandbox: { enabled: true, capabilities: capabilitiesOf(false) },
    });
  });
});
