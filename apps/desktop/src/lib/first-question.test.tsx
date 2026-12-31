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

const { navigate, appendDraft } = vi.hoisted(() => ({ navigate: vi.fn(), appendDraft: vi.fn() }));
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }));
vi.mock('@/lib/chat-outbox', () => ({ useAppendChatDraft: () => appendDraft }));

const { FirstQuestionProvider, useHandOffFirstQuestion } = await import('./first-question');

type Value = Parameters<typeof FirstQuestionProvider>[0]['value'];

function renderHandOff(value: Value) {
  return renderHook(() => useHandOffFirstQuestion(), {
    wrapper: ({ children }) => <FirstQuestionProvider value={value}>{children}</FirstQuestionProvider>,
  });
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe('useHandOffFirstQuestion', () => {
  it('opens a new chat on the question’s cluster with the question in its box, once', () => {
    const taken = vi.fn();
    renderHandOff({ pending: { question: 'Why?', clusterID: 'a' }, taken });
    expect(taken).toHaveBeenCalledOnce();
    expect(appendDraft).toHaveBeenCalledExactlyOnceWith('chat', 'a', 'Why?');
    expect(navigate).toHaveBeenCalledOnce();
    const { to, search } = navigate.mock.calls[0][0];
    expect(to).toBe('/chat');
    expect(search({ resource: 'pods', cluster: 'b' })).toEqual({ resource: 'pods', cluster: 'a' });
  });

  it('does nothing without a question', () => {
    renderHandOff({ pending: null, taken: vi.fn() });
    expect(appendDraft).not.toHaveBeenCalled();
    expect(navigate).not.toHaveBeenCalled();
  });

  it('does nothing outside the gate', () => {
    renderHook(() => useHandOffFirstQuestion());
    expect(appendDraft).not.toHaveBeenCalled();
    expect(navigate).not.toHaveBeenCalled();
  });
});
