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

const { useQueryMock, useMutationMock, uncachedQueryMock, reexecute, mutations, sources } = vi.hoisted(() => ({
  uncachedQueryMock: vi.fn(),
  useQueryMock: vi.fn(),
  useMutationMock: vi.fn(),
  reexecute: vi.fn(),
  mutations: {} as Record<string, Mock<(variables: unknown, context?: unknown) => Promise<unknown>>>,
  sources: [] as string[],
}));
// The client sends a mutation through the same mutations table, by document.
const client = {
  mutation: (doc: string, variables: unknown, context?: unknown) => ({
    toPromise: () => mutations[doc](variables, context),
  }),
};
vi.mock('urql', () => ({ useQuery: useQueryMock, useMutation: useMutationMock, useClient: () => client }));
vi.mock('@/lib/graphql/uncached-query', () => ({ uncachedQuery: uncachedQueryMock }));
// Each document is its name, so the mock can tell the mutations apart; its
// source is kept for the test to read.
vi.mock('@/gql', () => ({
  graphql: (source: string) => {
    sources.push(source);
    return /(?:query|mutation) (\w+)/.exec(source)![1];
  },
}));

const { useEnvVarImport, useEnvVars } = await import('./env-vars');

const listed = [
  { name: 'HELM_NAMESPACE', target: 'Both', refusal: null },
  { name: 'LD_PRELOAD', target: 'Sandbox', refusal: 'LD_PRELOAD changes how a program starts.' },
];

beforeEach(() => {
  vi.clearAllMocks();
  // The answer is the scope's own unless a test says otherwise.
  useQueryMock.mockImplementation(({ variables }) => [
    { fetching: false, data: { envVarsGet: listed }, operation: { variables } },
    reexecute,
  ]);
  mutations.EnvVarSet = vi.fn();
  mutations.EnvVarRemove = vi.fn();
  mutations.EnvVarsImport = vi.fn();
  useMutationMock.mockImplementation((doc: string) => [{}, mutations[doc]]);
});

describe('useEnvVars', () => {
  it("reads its scope's list", () => {
    const { result } = renderHook(() => useEnvVars('prod'));
    expect(result.current.vars).toEqual(listed);
    expect(useQueryMock).toHaveBeenCalledWith(
      expect.objectContaining({ query: 'EnvVarsGet', variables: { clusterID: 'prod' } }),
    );
  });

  it('asks one query, the list with each target, refusal and last write', () => {
    renderHook(() => useEnvVars(null));
    expect(useQueryMock).toHaveBeenCalledWith(expect.objectContaining({ variables: { clusterID: null } }));
    const queries = sources.filter((s) => s.trim().startsWith('query EnvVarsGet'));
    expect(queries).toHaveLength(1);
    expect(queries[0].replaceAll(/\s+/g, ' ')).toContain(
      'envVarsGet(clusterID: $clusterID) { name target refusal updatedAt }',
    );
  });

  // useMutation's state keeps the variables it last sent, the value among them.
  it('sends a set through the client, never useMutation', async () => {
    mutations.EnvVarSet.mockResolvedValue({ data: { envVarSet: [] } });
    const { result } = renderHook(() => useEnvVars('prod'));
    await act(async () => {
      await result.current.set('VAULT_TOKEN', 'hvs.opaque', 'Sandbox');
    });
    expect(mutations.EnvVarSet).toHaveBeenCalledOnce();
    expect(useMutationMock).not.toHaveBeenCalledWith('EnvVarSet');
  });

  it('sets a variable, in flight until it answers, then asks for the list again', async () => {
    let answer!: (value: unknown) => void;
    mutations.EnvVarSet.mockImplementation(
      () =>
        new Promise((resolve) => {
          answer = resolve;
        }),
    );
    const { result } = renderHook(() => useEnvVars('prod'));

    let refusal: Promise<string | null>;
    act(() => {
      refusal = result.current.set('EDITOR', 'vi', 'Outside');
    });
    expect(mutations.EnvVarSet).toHaveBeenCalledWith(
      { clusterID: 'prod', name: 'EDITOR', value: 'vi', target: 'Outside' },
      SHOWS_OWN_ERROR,
    );
    expect(result.current.changing).toBe(true);

    await act(async () => answer({ data: { envVarSet: [] } }));
    await expect(refusal!).resolves.toBeNull();
    expect(result.current.changing).toBe(false);
    expect(reexecute).toHaveBeenCalledWith({ requestPolicy: 'network-only' });
  });

  it("answers a refused set's message", async () => {
    mutations.EnvVarSet.mockResolvedValue({
      error: { graphQLErrors: [{ message: 'Kubetail sets HOME itself.' }] },
    });
    const { result } = renderHook(() => useEnvVars('prod'));

    let refusal: string | null = null;
    await act(async () => {
      refusal = await result.current.set('HOME', '/', 'Both');
    });
    expect(refusal).toBe('Kubetail sets HOME itself.');
  });

  it("removes a variable and keeps a refused remove's message", async () => {
    mutations.EnvVarRemove.mockResolvedValue({
      error: { graphQLErrors: [{ message: 'That variable is not set.' }] },
    });
    const { result } = renderHook(() => useEnvVars('prod'));
    await act(async () => result.current.remove('PAGER'));
    expect(mutations.EnvVarRemove).toHaveBeenCalledWith({ clusterID: 'prod', name: 'PAGER' }, SHOWS_OWN_ERROR);
    expect(result.current.removeError).toBe('That variable is not set.');
    expect(reexecute).toHaveBeenCalledWith({ requestPolicy: 'network-only' });

    let answer!: (value: unknown) => void;
    mutations.EnvVarRemove.mockImplementation(
      () =>
        new Promise((resolve) => {
          answer = resolve;
        }),
    );
    act(() => void result.current.remove('HELM_NAMESPACE'));
    expect(result.current.removeError).toBeNull();
    await act(async () => answer({ data: { envVarRemove: [] } }));
  });

  // urql keeps the last answer while it asks for the next scope's, and a remove
  // there would act on the new scope.
  it("draws no list of another scope's, and no refusal from one", async () => {
    useQueryMock.mockReturnValue([
      {
        fetching: true,
        data: { envVarsGet: listed },
        error: { graphQLErrors: [{ message: 'no app.db' }] },
        operation: { variables: { clusterID: 'prod' } },
      },
      reexecute,
    ]);
    const { result } = renderHook(() => useEnvVars(null));
    expect(result.current.vars).toBeUndefined();
    expect(result.current.loadError).toBeNull();
  });

  it('answers why the list could not be read', () => {
    useQueryMock.mockReturnValue([
      {
        fetching: false,
        error: { graphQLErrors: [{ message: 'no app.db' }] },
        operation: { variables: { clusterID: 'prod' } },
      },
      reexecute,
    ]);
    const { result } = renderHook(() => useEnvVars('prod'));
    expect(result.current.vars).toBeUndefined();
    expect(result.current.loadError).toBe('no app.db');
  });

  it('keeps a refused remove with its scope, until the next change', async () => {
    mutations.EnvVarRemove.mockResolvedValue({ error: { graphQLErrors: [{ message: 'That variable is not set.' }] } });
    mutations.EnvVarSet.mockResolvedValue({ data: { envVarSet: [] } });
    const initialProps: { clusterID: string | null } = { clusterID: 'prod' };
    const { result, rerender } = renderHook(({ clusterID }) => useEnvVars(clusterID), { initialProps });
    await act(async () => result.current.remove('PAGER'));
    expect(result.current.removeError).toBe('That variable is not set.');

    rerender({ clusterID: null });
    expect(result.current.removeError).toBeNull();
    rerender({ clusterID: 'prod' });
    expect(result.current.removeError).toBe('That variable is not set.');

    await act(async () => {
      await result.current.set('EDITOR', 'vi', 'Both');
    });
    expect(result.current.removeError).toBeNull();
  });

  it('asks for the list again when the window takes focus', () => {
    renderHook(() => useEnvVars('prod'));
    window.dispatchEvent(new Event('focus'));
    expect(reexecute).toHaveBeenCalledWith({ requestPolicy: 'network-only' });
  });

  it('reloads by asking for the list again', () => {
    const { result } = renderHook(() => useEnvVars(null));
    result.current.reload();
    expect(reexecute).toHaveBeenCalledWith({ requestPolicy: 'network-only' });
  });
});

describe('useEnvVarImport', () => {
  const offered = [{ name: 'EDITOR' }];

  beforeEach(() => {
    useQueryMock.mockReturnValue([{ fetching: false, data: { envVarShellCandidatesGet: offered } }, reexecute]);
  });

  it('asks the shell afresh each time it mounts', () => {
    const { result } = renderHook(() => useEnvVarImport());
    expect(result.current.candidates).toEqual(offered);
    expect(useQueryMock).toHaveBeenCalledWith(
      expect.objectContaining({
        query: 'EnvVarShellCandidatesGet',
        requestPolicy: 'network-only',
        // Refreshed by an import sent from another opening, whose answer is EnvVars.
        context: { additionalTypenames: ['EnvVar'] },
      }),
    );
  });

  it("answers why the shell's variables could not be read", () => {
    useQueryMock.mockReturnValue([
      { fetching: false, error: { graphQLErrors: [{ message: 'Your shell did not answer: timeout.' }] } },
      reexecute,
    ]);
    const { result } = renderHook(() => useEnvVarImport());
    expect(result.current.candidates).toBeUndefined();
    expect(result.current.loadError).toBe('Your shell did not answer: timeout.');
  });

  it('imports the names picked, in flight until it answers, and answers a refusal', async () => {
    let answer!: (value: unknown) => void;
    mutations.EnvVarsImport.mockImplementation(
      () =>
        new Promise((resolve) => {
          answer = resolve;
        }),
    );
    const { result } = renderHook(() => useEnvVarImport());

    let refusal: Promise<string | null>;
    act(() => {
      refusal = result.current.importNames(['EDITOR']);
    });
    expect(mutations.EnvVarsImport).toHaveBeenCalledWith({ names: ['EDITOR'] }, SHOWS_OWN_ERROR);
    expect(result.current.importing).toBe(true);
    expect(useQueryMock).toHaveBeenLastCalledWith(expect.objectContaining({ pause: true }));

    await act(async () => answer({ error: { graphQLErrors: [{ message: 'The list holds at most 100 variables.' }] } }));
    await expect(refusal!).resolves.toBe('The list holds at most 100 variables.');
    expect(result.current.importing).toBe(false);
  });

  it('takes an import whose list could not be read back', async () => {
    mutations.EnvVarsImport.mockResolvedValue({
      error: {
        graphQLErrors: [
          { message: 'The variables were imported, but…', extensions: { code: 'KUBETAIL_SAVED_UNREAD' } },
        ],
      },
    });
    const { result } = renderHook(() => useEnvVarImport());
    let refusal: string | null = 'unset';
    await act(async () => {
      refusal = await result.current.importNames(['EDITOR']);
    });
    expect(refusal).toBeNull();
  });
});

describe('readValue', () => {
  it("reads a scope's value through the uncached query, and says when it is not set", async () => {
    uncachedQueryMock.mockResolvedValueOnce({ data: { envVarValueGet: 'apps' } });
    const { result } = renderHook(() => useEnvVars('prod'));
    await expect(result.current.readValue('HELM_NAMESPACE')).resolves.toEqual({ value: 'apps' });
    expect(uncachedQueryMock).toHaveBeenCalledWith('EnvVarValueGet', { clusterID: 'prod', name: 'HELM_NAMESPACE' });

    uncachedQueryMock.mockResolvedValueOnce({ data: { envVarValueGet: null } });
    await expect(result.current.readValue('GONE')).resolves.toEqual({ error: 'That variable is not set.' });
  });

  it("reads a shell value through the uncached query, and answers the shell's refusal", async () => {
    uncachedQueryMock.mockResolvedValueOnce({ data: { envVarShellValueGet: 'vi' } });
    const { result } = renderHook(() => useEnvVarImport());
    await expect(result.current.readValue('EDITOR')).resolves.toEqual({ value: 'vi' });
    expect(uncachedQueryMock).toHaveBeenCalledWith('EnvVarShellValueGet', { name: 'EDITOR' });

    uncachedQueryMock.mockResolvedValueOnce({ data: { envVarShellValueGet: null } });
    await expect(result.current.readValue('EDITOR')).resolves.toEqual({
      error: 'Your shell no longer offers that variable.',
    });
    uncachedQueryMock.mockResolvedValueOnce({
      error: { graphQLErrors: [{ message: 'Your shell did not answer: timeout.' }] },
    });
    await expect(result.current.readValue('EDITOR')).resolves.toEqual({ error: 'Your shell did not answer: timeout.' });
  });

  it('asks no list for a value', () => {
    const lists = sources.filter((s) => /query EnvVar(sGet|ShellCandidatesGet)\b/.test(s));
    expect(lists).toHaveLength(2);
    for (const list of lists) expect(list).not.toMatch(/\bvalue\b/);
  });
});
