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

const { useFoldedSubscriptionMock, removeChatRule, removeAlwaysRule } = vi.hoisted(() => ({
  useFoldedSubscriptionMock: vi.fn(),
  removeChatRule: vi.fn(),
  removeAlwaysRule: vi.fn(),
}));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
vi.mock('@/gql', () => ({
  graphql: (source: string) => /(?:query|subscription|mutation|fragment) (\w+)/.exec(source)![1],
}));
vi.mock('urql', () => ({
  useMutation: (name: string) => [{}, name === 'PermissionRuleRemoveIfUnchanged' ? removeAlwaysRule : removeChatRule],
}));

import type { ChatPermissionRuleUse } from './chat-permissions';

const { chatGrantsContext } = await import('@/lib/chat-grants');
const { useChatPermissions } = await import('./chat-permissions');

type Reduce = (prev: unknown, frames: unknown[]) => unknown;
let lastArgs: { variables?: { chatID: string }; pause?: boolean } | undefined;
let lastReducer: Reduce | undefined;
let lastOptions: { unshared?: boolean } | undefined;

const ruleUse = (id: string, place: 'Chat' | 'Always'): ChatPermissionRuleUse => ({
  rule: {
    id,
    effect: 'Allow',
    accessLevel: 'Write',
    principal: null,
    target: 'Kubernetes',
    scope: 'cluster-a/default',
    service: '*',
    operation: '*',
    resource: '*',
  },
  place,
  uses: 2,
  label: 'Write in default',
});
const kube = { target: 'Kubernetes', applicable: 2, unused: 1, used: [ruleUse('r1', 'Chat')] };

function render(chatID: string | undefined, data?: unknown) {
  useFoldedSubscriptionMock.mockImplementation((args, reduce, options) => {
    lastArgs = args;
    lastReducer = reduce;
    lastOptions = options;
    return { data, phase: 'live' };
  });
  return renderHook(() => useChatPermissions(chatID));
}

beforeEach(() => {
  vi.clearAllMocks();
  lastArgs = undefined;
});

describe('useChatPermissions', () => {
  it("watches the chat's rules on a connection of its own", () => {
    const { result } = render('c1', [kube]);
    expect(lastArgs).toMatchObject({ variables: { chatID: 'c1' }, pause: false });
    expect(lastOptions).toEqual({ unshared: true });
    expect(result.current.targets).toEqual([kube]);
    expect(result.current.phase).toBe('live');
  });

  it('watches nothing for a chat not yet started', () => {
    const { result } = render(undefined);
    expect(lastArgs).toMatchObject({ pause: true });
    expect(result.current.targets).toBeUndefined();
  });

  it('takes each frame whole', () => {
    render('c1');
    const next = [{ ...kube, used: [] }];
    expect(lastReducer!(undefined, [{ chatPermissionsStateWatch: [kube] }, { chatPermissionsStateWatch: next }])).toBe(
      next,
    );
  });

  // Both mutations name the rule's type, so the composer's grants ask again. An always
  // rule's removal names the rule as drawn, so an edit since removes nothing.
  it("revokes a chat's rule from the chat, and an always rule from every chat", async () => {
    const { result } = render('c1', [kube]);
    await act(() => result.current.revoke(ruleUse('r1', 'Chat')));
    expect(removeChatRule).toHaveBeenCalledWith({ chatID: 'c1', id: 'r1' }, chatGrantsContext);
    expect(removeAlwaysRule).not.toHaveBeenCalled();

    await act(() => result.current.revoke(ruleUse('r2', 'Always')));
    expect(removeAlwaysRule).toHaveBeenCalledWith(
      {
        id: 'r2',
        expected: {
          effect: 'Allow',
          accessLevel: 'Write',
          principal: null,
          target: 'Kubernetes',
          scope: 'cluster-a/default',
          service: '*',
          operation: '*',
          resource: '*',
        },
      },
      chatGrantsContext,
    );
    expect(removeChatRule).toHaveBeenCalledTimes(1);
  });

  it('sends one removal for a rule pressed twice, and another once the first has ended', async () => {
    let end = () => {};
    removeChatRule.mockReturnValueOnce(
      new Promise<void>((resolve) => {
        end = resolve;
      }),
    );
    const { result } = render('c1', [kube]);
    let first = Promise.resolve();
    act(() => {
      first = result.current.revoke(ruleUse('r1', 'Chat'));
    });
    await act(() => result.current.revoke(ruleUse('r1', 'Chat')));
    expect(removeChatRule).toHaveBeenCalledTimes(1);

    end();
    await act(() => first);
    await act(() => result.current.revoke(ruleUse('r1', 'Chat')));
    expect(removeChatRule).toHaveBeenCalledTimes(2);
  });
});
