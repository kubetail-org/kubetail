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
import { beforeEach, describe, expect, it, type Mock, vi } from 'vitest';

import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';

// The seams: the watch's frames, folded by the hook's own reducer, and each
// mutation by name.
const { useFoldedSubscriptionMock, useMutationMock, watch, mutations } = vi.hoisted(() => ({
  useFoldedSubscriptionMock: vi.fn(),
  useMutationMock: vi.fn(),
  watch: {} as { frames?: unknown[]; phase?: string },
  mutations: {} as Record<string, Mock<(variables: unknown) => Promise<unknown>>>,
}));
vi.mock('urql', () => ({ useMutation: useMutationMock }));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: useFoldedSubscriptionMock,
}));
// Each document is its name, so the mock can tell the mutations apart.
vi.mock('@/gql', () => ({ graphql: (source: string) => /(?:query|subscription|mutation) (\w+)/.exec(source)![1] }));

const { useFolderGrantMutations, useFolderGrantsStateWatch } = await import('./folder-grants');

const code = { id: 'a', path: '/Users/ren/code', access: 'Read', refusal: null };
const gone = { id: 'b', path: '/Users/ren/gone', access: 'Write', refusal: 'This folder does not exist.' };
const grants = { always: [code], chat: [gone] };

beforeEach(() => {
  vi.clearAllMocks();
  watch.frames = undefined;
  watch.phase = undefined;
  useFoldedSubscriptionMock.mockImplementation((_args, reduce) => ({
    data: watch.frames && reduce(undefined, watch.frames),
    connected: true,
    phase: watch.phase ?? (watch.frames ? 'live' : 'connecting'),
  }));
  mutations.FolderGrant = vi.fn();
  mutations.FolderRevoke = vi.fn();
  mutations.ChatFolderGrant = vi.fn();
  mutations.ChatFolderRevoke = vi.fn();
  useMutationMock.mockImplementation((doc: string) => [{}, mutations[doc]]);
});

describe('useFolderGrantsStateWatch', () => {
  it('is undefined until the watch answers', () => {
    const { result } = renderHook(() => useFolderGrantsStateWatch('c1'));
    expect(result.current).toEqual({ grants: undefined, live: false });
  });

  it("follows the watch: the always grants and the chat's", () => {
    const { result, rerender } = renderHook(() => useFolderGrantsStateWatch('c1'));
    expect(useFoldedSubscriptionMock).toHaveBeenCalledWith(
      expect.objectContaining({ query: 'FolderGrantsStateWatch', variables: { chatID: 'c1', clusterID: null } }),
      expect.any(Function),
      { unshared: true },
    );
    watch.frames = [{ folderGrantsStateWatch: grants }];
    rerender();
    expect(result.current).toEqual({ grants, live: true });

    // A grant or Remove made anywhere arrives as the next whole frame.
    watch.frames.push({ folderGrantsStateWatch: { always: [], chat: [gone, code] } });
    rerender();
    expect(result.current.grants).toEqual({ always: [], chat: [gone, code] });
  });

  it('holds the grants through a replay, not live', () => {
    watch.frames = [{ folderGrantsStateWatch: grants }];
    watch.phase = 'reconnecting';
    const { result } = renderHook(() => useFolderGrantsStateWatch('c1'));
    expect(result.current).toEqual({ grants, live: false });
  });

  it("watches a cluster's grants when one is named", () => {
    renderHook(() => useFolderGrantsStateWatch(undefined, 'prod'));
    expect(useFoldedSubscriptionMock).toHaveBeenCalledWith(
      expect.objectContaining({ variables: { chatID: null, clusterID: 'prod' } }),
      expect.any(Function),
      { unshared: true },
    );
  });

  it('watches with no chat when none is named', () => {
    renderHook(() => useFolderGrantsStateWatch());
    expect(useFoldedSubscriptionMock).toHaveBeenCalledWith(
      expect.objectContaining({ variables: { chatID: null, clusterID: null } }),
      expect.any(Function),
      { unshared: true },
    );
  });
});

describe('useFolderGrantMutations', () => {
  it("grants and revokes always for the hook's cluster", async () => {
    mutations.FolderGrant.mockResolvedValue({ data: { folderGrant: { id: 'a' } } });
    mutations.FolderRevoke.mockResolvedValue({ data: { folderRevoke: true } });
    const { result } = renderHook(() => useFolderGrantMutations(undefined, 'prod'));
    await act(async () => {
      await result.current.grant('/srv/prod', 'Read', false);
    });
    expect(mutations.FolderGrant).toHaveBeenCalledWith({ path: '/srv/prod', access: 'Read', clusterID: 'prod' });
    await act(async () => result.current.revoke('a', false));
    expect(mutations.FolderRevoke).toHaveBeenCalledWith({ id: 'a', clusterID: 'prod' }, SHOWS_OWN_ERROR);
  });

  it('opens no watch', () => {
    renderHook(() => useFolderGrantMutations('c1'));
    expect(useFoldedSubscriptionMock).not.toHaveBeenCalled();
  });

  it('grants a folder, in flight until it answers', async () => {
    let answer!: (value: unknown) => void;
    mutations.FolderGrant.mockImplementation(
      () =>
        new Promise((resolve) => {
          answer = resolve;
        }),
    );
    const { result } = renderHook(() => useFolderGrantMutations());

    let granted!: Promise<boolean>;
    act(() => {
      granted = result.current.grant('/Users/ren/code', 'Write', false);
    });
    expect(mutations.FolderGrant).toHaveBeenCalledWith({ path: '/Users/ren/code', access: 'Write', clusterID: null });
    expect(result.current.granting).toBe(true);

    await act(async () => answer({ data: { folderGrant: { id: 'a' } } }));
    await expect(granted).resolves.toBe(true);
    expect(result.current.granting).toBe(false);
  });

  it('grants a folder to the chat with the chat mutation', async () => {
    mutations.ChatFolderGrant.mockResolvedValue({ data: { chatFolderGrant: { id: 'b' } } });
    const { result } = renderHook(() => useFolderGrantMutations('c1'));
    await act(async () => {
      await result.current.grant('/Users/ren/code', 'Read', true);
    });
    expect(mutations.ChatFolderGrant).toHaveBeenCalledWith(
      { chatID: 'c1', path: '/Users/ren/code', access: 'Read' },
      SHOWS_OWN_ERROR,
    );
    expect(mutations.FolderGrant).not.toHaveBeenCalled();
  });

  // A grant for every chat names no chat, though the hook has one.
  it('grants a folder always from a chat with the always mutation', async () => {
    mutations.FolderGrant.mockResolvedValue({ data: { folderGrant: { id: 'a' } } });
    const { result } = renderHook(() => useFolderGrantMutations('c1'));
    await act(async () => {
      await result.current.grant('/Users/ren/code', 'Read', false);
    });
    expect(mutations.FolderGrant).toHaveBeenCalledWith({ path: '/Users/ren/code', access: 'Read', clusterID: null });
    expect(mutations.ChatFolderGrant).not.toHaveBeenCalled();
  });

  it("refuses a chat's grant and revoke with no chat, sending neither", async () => {
    const { result } = renderHook(() => useFolderGrantMutations());
    let granted = true;
    await act(async () => {
      granted = await result.current.grant('/Users/ren/code', 'Read', true);
      await result.current.revoke('b', true);
    });
    expect(granted).toBe(false);
    expect(result.current.grantError).toEqual({ message: 'This grant needs a chat.', target: null });
    expect(result.current.revokeError).toBe('This grant needs a chat.');
    Object.values(mutations).forEach((mutation) => expect(mutation).not.toHaveBeenCalled());
  });

  it("keeps a refused grant's reason, and a link's target", async () => {
    mutations.FolderGrant.mockResolvedValue({
      error: {
        graphQLErrors: [
          {
            message: '/Users/ren/src is a link to /Users/ren/code; grant /Users/ren/code instead.',
            extensions: { code: 'KUBETAIL_VALIDATION_ERROR', rule: 'link', target: '/Users/ren/code' },
          },
        ],
      },
    });
    const { result } = renderHook(() => useFolderGrantMutations());
    let granted!: boolean;
    await act(async () => {
      granted = await result.current.grant('/Users/ren/src', 'Read', false);
    });
    expect(granted).toBe(false);
    expect(result.current.grantError).toEqual({
      message: '/Users/ren/src is a link to /Users/ren/code; grant /Users/ren/code instead.',
      target: '/Users/ren/code',
    });

    mutations.FolderGrant.mockResolvedValue({
      error: { graphQLErrors: [{ message: 'Your home can be granted read-only.', extensions: { rule: 'home' } }] },
    });
    await act(async () => {
      await result.current.grant('/Users/ren', 'Write', false);
    });
    expect(result.current.grantError).toEqual({ message: 'Your home can be granted read-only.', target: null });
  });

  it("keeps a failed send's own message when the server named no reason", async () => {
    mutations.FolderGrant.mockResolvedValue({ error: { graphQLErrors: [], message: 'The server did not answer.' } });
    const { result } = renderHook(() => useFolderGrantMutations());
    await act(async () => {
      await result.current.grant('/Users/ren/code', 'Read', false);
    });
    expect(result.current.grantError).toEqual({ message: 'The server did not answer.', target: null });
  });

  it('revokes an always grant, leaving no refusal', async () => {
    mutations.FolderRevoke.mockResolvedValue({ data: { folderRevoke: true } });
    const { result } = renderHook(() => useFolderGrantMutations('c1'));
    await act(async () => result.current.revoke('a', false));
    expect(mutations.FolderRevoke).toHaveBeenCalledWith({ id: 'a', clusterID: null }, SHOWS_OWN_ERROR);
    expect(mutations.ChatFolderRevoke).not.toHaveBeenCalled();
    expect(result.current.revokeError).toBeNull();
  });

  it('revokes a grant, in flight by its id, and keeps a refusal', async () => {
    mutations.FolderRevoke.mockResolvedValue({ error: { graphQLErrors: [{ message: 'Record not found' }] } });
    const { result } = renderHook(() => useFolderGrantMutations());
    await act(async () => result.current.revoke('a', false));
    expect(mutations.FolderRevoke).toHaveBeenCalledWith({ id: 'a', clusterID: null }, SHOWS_OWN_ERROR);
    expect(result.current.revokeError).toBe('Record not found');
    expect(result.current.revoking).toEqual(new Set());
  });

  it("keeps a failed removal's refusal when an overlapping one succeeds, until the next starts", async () => {
    const answers: Record<string, (value: unknown) => void> = {};
    mutations.FolderRevoke.mockImplementation(
      (variables) =>
        new Promise((resolve) => {
          answers[(variables as { id: string }).id] = resolve;
        }),
    );
    const { result } = renderHook(() => useFolderGrantMutations());
    act(() => {
      void result.current.revoke('a', false);
      void result.current.revoke('b', false);
    });
    expect(result.current.revoking).toEqual(new Set(['a', 'b']));

    await act(async () => answers.a({ error: { graphQLErrors: [{ message: 'Record not found' }] } }));
    await act(async () => answers.b({ data: { folderRevoke: true } }));
    expect(result.current.revokeError).toBe('Record not found');
    expect(result.current.revoking).toEqual(new Set());

    act(() => {
      void result.current.revoke('a', false);
    });
    expect(result.current.revokeError).toBeNull();
  });

  it("shows a removal's refusal in its own scope alone", async () => {
    mutations.FolderRevoke.mockResolvedValue({ error: { graphQLErrors: [{ message: 'Record not found' }] } });
    // The props' type is named, so a rerender may drop the cluster.
    const initialProps: { clusterID?: string } = { clusterID: 'prod' };
    const { result, rerender } = renderHook(({ clusterID }) => useFolderGrantMutations(undefined, clusterID), {
      initialProps,
    });
    await act(async () => result.current.revoke('a', false));
    expect(result.current.revokeError).toBe('Record not found');

    rerender({ clusterID: undefined });
    expect(result.current.revokeError).toBeNull();
    rerender({ clusterID: 'prod' });
    expect(result.current.revokeError).toBe('Record not found');
  });

  it("keeps a scope's refusal when another scope's removal fails after it", async () => {
    const answers: Record<string, (value: unknown) => void> = {};
    mutations.FolderRevoke.mockImplementation(
      (variables) =>
        new Promise((resolve) => {
          answers[(variables as { clusterID: string }).clusterID] = resolve;
        }),
    );
    const { result, rerender } = renderHook(({ clusterID }) => useFolderGrantMutations(undefined, clusterID), {
      initialProps: { clusterID: 'prod' },
    });
    act(() => {
      void result.current.revoke('a', false);
    });
    rerender({ clusterID: 'staging' });
    act(() => {
      void result.current.revoke('b', false);
    });

    await act(async () => answers.staging({ error: { graphQLErrors: [{ message: 'Staging refused' }] } }));
    await act(async () => answers.prod({ error: { graphQLErrors: [{ message: 'Prod refused' }] } }));
    expect(result.current.revokeError).toBe('Staging refused');
    rerender({ clusterID: 'prod' });
    expect(result.current.revokeError).toBe('Prod refused');
  });

  // A chat's folder grant is no rule: it is revoked with chatFolderRevoke,
  // naming the chat.
  it("revokes a chat's grant as the chat's", async () => {
    mutations.ChatFolderRevoke.mockResolvedValue({ data: { chatFolderRevoke: true } });
    const { result } = renderHook(() => useFolderGrantMutations('c1'));
    await act(async () => result.current.revoke('b', true));
    expect(mutations.ChatFolderRevoke).toHaveBeenCalledWith({ chatID: 'c1', id: 'b' }, SHOWS_OWN_ERROR);
    expect(mutations.FolderRevoke).not.toHaveBeenCalled();
    expect(result.current.revokeError).toBeNull();
  });
});
