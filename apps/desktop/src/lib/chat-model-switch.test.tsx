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

import { act, fireEvent, render, renderHook, screen } from '@testing-library/react';
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { ModelPick } from './models';

const { setMock } = vi.hoisted(() => ({ setMock: vi.fn() }));
vi.mock('urql', () => ({ useMutation: () => [{}, setMock] }));
vi.mock('@/gql', () => ({ graphql: () => ({}) }));

const { ChatSwitchProvider } = await import('./chat-switch');
const { useChatModelSwitch } = await import('./chat-model-switch');

const wrapper = ({ children }: { children: ReactNode }) => <ChatSwitchProvider>{children}</ChatSwitchProvider>;

const pickOf = (id: string, effort = 'high'): ModelPick => ({ model: { providerID: 'fake', id }, effort });
const chatModelOf = (id: string, effort = 'high') => ({ providerID: 'fake', modelID: id, effort });

const committed = (revision: number) => ({ data: { chatModelSet: { id: 'c1', revision } } });

// The set's answer, held until the test lets it go.
function deferred() {
  let resolve!: (result: unknown) => void;
  setMock.mockReturnValueOnce(
    new Promise((r) => {
      resolve = r;
    }),
  );
  return (result: unknown) => act(async () => resolve(result));
}

type Watched = { revision: number; model: ReturnType<typeof chatModelOf> } | undefined;

const renderSwitch = (watched: Watched) =>
  renderHook(({ chat }) => useChatModelSwitch('c1', chat), { wrapper, initialProps: { chat: watched } });

beforeEach(() => {
  vi.clearAllMocks();
});

describe('useChatModelSwitch', () => {
  it("draws the chat's model as the list watch has it, and nothing before", () => {
    const { result, rerender } = renderSwitch(undefined);
    expect(result.current.model).toBeUndefined();
    rerender({ chat: { revision: 3, model: chatModelOf('a', 'low') } });
    expect(result.current.model).toEqual(pickOf('a', 'low'));
  });

  it('sets the model, and holds Send until the watch shows the revision it committed', async () => {
    setMock.mockResolvedValue(committed(4));
    const { result, rerender } = renderSwitch({ revision: 3, model: chatModelOf('a') });

    await act(async () => {
      result.current.setModel(pickOf('b', 'low'));
    });
    expect(setMock).toHaveBeenCalledExactlyOnceWith({ chatID: 'c1', providerID: 'fake', modelID: 'b', effort: 'low' });
    expect(result.current.switching).toBe(true);
    // The pick is drawn while its set is out.
    expect(result.current.model).toEqual(pickOf('b', 'low'));

    rerender({ chat: { revision: 4, model: chatModelOf('b', 'low') } });
    expect(result.current.switching).toBe(false);
    expect(result.current.model).toEqual(pickOf('b', 'low'));
  });

  // Two sets in flight at once could commit, or answer, in either order and leave
  // the first pick in place, so the second waits for the first's answer.
  it('ends two quick picks on the second, whatever order the answers come in', async () => {
    const first = deferred();
    const second = deferred();
    const { result, rerender } = renderSwitch({ revision: 3, model: chatModelOf('a') });

    act(() => result.current.setModel(pickOf('b')));
    act(() => result.current.setModel(pickOf('c')));
    expect(setMock).toHaveBeenCalledOnce();
    expect(result.current.model).toEqual(pickOf('c'));

    await first(committed(4));
    expect(setMock).toHaveBeenCalledTimes(2);
    expect(setMock).toHaveBeenLastCalledWith({ chatID: 'c1', providerID: 'fake', modelID: 'c', effort: 'high' });
    // The first's commit reaches the watch before the second's.
    rerender({ chat: { revision: 4, model: chatModelOf('b') } });
    expect(result.current.switching).toBe(true);
    expect(result.current.model).toEqual(pickOf('c'));

    await second(committed(5));
    rerender({ chat: { revision: 5, model: chatModelOf('c') } });
    expect(result.current.switching).toBe(false);
    expect(result.current.model).toEqual(pickOf('c'));
  });

  it('sends only the newest of the picks made while a set is out', async () => {
    const first = deferred();
    setMock.mockResolvedValue(committed(5));
    const { result } = renderSwitch({ revision: 3, model: chatModelOf('a') });

    act(() => result.current.setModel(pickOf('b')));
    act(() => result.current.setModel(pickOf('c')));
    act(() => result.current.setModel(pickOf('d')));
    await first(committed(4));

    expect(setMock.mock.calls.map(([vars]) => vars.modelID)).toEqual(['b', 'd']);
  });

  // The pick is the provider's, above the routes, so a pane mounted again while
  // its set is out draws it too.
  it('draws the pending pick in a pane mounted again while its set is out', () => {
    deferred();
    const watched = { revision: 3, model: chatModelOf('a') };
    function Pane() {
      const { model, setModel } = useChatModelSwitch('c1', watched);
      return (
        <button type="button" onClick={() => setModel(pickOf('b'))}>
          {model?.model.id}
        </button>
      );
    }
    const { rerender } = render(
      <ChatSwitchProvider>
        <Pane key="1" />
      </ChatSwitchProvider>,
    );

    fireEvent.click(screen.getByRole('button'));
    rerender(
      <ChatSwitchProvider>
        <Pane key="2" />
      </ChatSwitchProvider>,
    );

    expect(screen.getByRole('button')).toHaveTextContent('b');
  });

  it('leaves the committed model shown when the set fails', async () => {
    setMock.mockResolvedValue({ error: { graphQLErrors: [{ extensions: { code: 'KUBETAIL_MODEL_UNAVAILABLE' } }] } });
    const { result } = renderSwitch({ revision: 3, model: chatModelOf('a') });

    await act(async () => {
      result.current.setModel(pickOf('gone'));
    });
    expect(result.current.switching).toBe(false);
    expect(result.current.model).toEqual(pickOf('a'));
  });
});
