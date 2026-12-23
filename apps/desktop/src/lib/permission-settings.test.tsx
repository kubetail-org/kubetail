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

import { act, renderHook, waitFor } from '@testing-library/react';
import { createElement, type ReactNode } from 'react';
import { Client, cacheExchange, fetchExchange, Provider } from 'urql';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { RuleInput } from './permission-settings';

// The watch is a value each test sets, then rerenders to deliver, folded by
// the hook's own reducer; the rule list and the mutations go over a real urql
// Client, cache and fetchExchange, as the app runs them, to a Local-Server
// that holds each request until the test answers it, so a test orders the
// answers.
const { watch } = vi.hoisted(() => ({
  watch: {} as {
    data?: unknown;
    connected: boolean;
    // The data is the last connection's, standing in through a replay.
    stale?: boolean;
    error?: unknown;
    reopen: () => void;
    options?: unknown;
    opened: number;
    reduce: { restart?: unknown };
  },
}));
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>();
  return {
    ...actual,
    useFoldedSubscription: (
      _args: unknown,
      reduce: import('@/lib/graphql/use-folded-subscription').SubscriptionReducer<unknown, unknown>,
      options: unknown,
    ) => {
      watch.options = options;
      watch.opened += 1;
      watch.reduce = reduce;
      const frame = { permissionSettingsStateWatch: watch.data };
      const data = watch.data === undefined ? undefined : reduce(undefined, [frame]);
      return {
        data,
        connected: watch.connected,
        error: watch.error,
        phase: actual.phaseOf(reduce, data, { connected: watch.connected }, watch.stale),
        reopen: watch.reopen,
      };
    },
  };
});

const { PermissionModesProvider, usePermissionModes, usePermissionSettings } = await import('./permission-settings');

type Body = { data?: unknown; errors?: unknown[] };
type Request = { query: string; answer: (body: Body) => void };

const rule = (id: string, line: string) => ({
  __typename: 'PermissionRule',
  id,
  effect: 'Deny',
  accessLevel: 'Write',
  principal: null,
  target: 'Kubernetes',
  scope: 'c1',
  service: '*',
  operation: '*',
  resource: '*',
  line,
});

// A frame of the watch: each is a fresh object, as each folds from a fresh frame.
const settingsOf = (rules: unknown[]) => ({ targets: [], rules, alwaysAsks: [], accessControl: [] });

const listOf = (rules: unknown[]) => ({ data: { permissionRuleList: rules } });

const edit: RuleInput = {
  effect: 'Ask',
  accessLevel: 'Write',
  principal: null,
  target: 'Kubernetes',
  scope: 'c1',
  service: '*',
  operation: '*',
  resource: '*',
};

beforeEach(() => {
  watch.data = undefined;
  watch.opened = 0;
  watch.connected = true;
  watch.stale = false;
  watch.error = undefined;
  watch.reopen = vi.fn();
});

function setup() {
  const sent: Request[] = [];
  const fetch = (_url: RequestInfo | URL, init?: RequestInit) =>
    new Promise<Response>((resolve) => {
      const { query } = JSON.parse(init?.body as string);
      sent.push({
        query,
        answer: (body) =>
          resolve(new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } })),
      });
    });
  const client = new Client({
    url: 'http://server',
    exchanges: [cacheExchange, fetchExchange],
    fetch,
    preferGetMethod: false,
  });
  const wrapper = ({ children }: { children: ReactNode }) => createElement(Provider, { value: client }, children);
  const mount = (clusterID: string | null) =>
    renderHook((props: { clusterID: string | null }) => usePermissionSettings(props.clusterID), {
      wrapper,
      initialProps: { clusterID },
    });

  // urql can send one query twice, so a test answers every request of a field
  // still pending, and names the ones sent after a point by sentCount().
  const answered = new Set<Request>();
  type Window = { sentFrom?: number; sentBefore?: number };
  const pending = (field: string, { sentFrom = 0, sentBefore = Infinity }: Window = {}) =>
    sent.filter((r, i) => i >= sentFrom && i < sentBefore && !answered.has(r) && r.query.includes(field));
  // Answers each pending request of field in the window, once one is sent.
  const answer = async (field: string, body: Body, window: Window = {}) => {
    await waitFor(() => expect(pending(field, window)).not.toHaveLength(0));
    const requests = pending(field, window);
    await act(async () => {
      for (const r of requests) {
        answered.add(r);
        r.answer(body);
      }
    });
  };
  return { mount, pending, answer, sentCount: () => sent.length };
}

describe('usePermissionSettings', () => {
  it('holds what the watch last sent, read as current only while it is live', () => {
    const { mount } = setup();
    const hook = mount(null);
    expect(hook.result.current.settings).toBeUndefined();
    expect(hook.result.current.readingSettings).toBe(true);
    // An edit in the form outlives a refused read and its *Try again*.
    expect(watch.options).toEqual({ unshared: true, keepRefused: true });
    expect(watch.reduce.restart).toBeDefined();

    watch.data = settingsOf([rule('r1', 'Deny writes in c1')]);
    hook.rerender({ clusterID: null });
    expect(hook.result.current.rules?.map((r) => r.line)).toEqual(['Deny writes in c1']);
    expect(hook.result.current.readingSettings).toBe(false);

    watch.connected = false;
    hook.rerender({ clusterID: null });
    expect(hook.result.current.settings).toBe(watch.data);
    expect(hook.result.current.readingSettings).toBe(true);

    // The retry opens, and the replay's frame has yet to land.
    watch.connected = true;
    watch.stale = true;
    hook.rerender({ clusterID: null });
    expect(hook.result.current.settings).toBe(watch.data);
    expect(hook.result.current.readingSettings).toBe(true);

    watch.stale = false;
    hook.rerender({ clusterID: null });
    expect(hook.result.current.readingSettings).toBe(false);
  });

  it("asks for the cluster's rules again on retry", async () => {
    const { mount, answer, sentCount } = setup();
    watch.data = settingsOf([]);
    const hook = mount('c1');
    await answer('permissionRuleList', { errors: [{ message: 'store closed' }] });
    await waitFor(() => expect(hook.result.current.ruleListError).toBe('store closed'));

    const retried = sentCount();
    act(() => hook.result.current.retryRuleList());
    await answer('permissionRuleList', listOf([]), { sentFrom: retried });

    await waitFor(() => expect(hook.result.current.rules).toEqual([]));
    expect(hook.result.current.ruleListError).toBeNull();
  });

  it('says why the watch fails, and opens it again on retry', () => {
    const { mount } = setup();
    const hook = mount(null);
    watch.error = { graphQLErrors: [{ message: 'store closed' }], message: '[GraphQL] store closed' };
    hook.rerender({ clusterID: null });
    expect(hook.result.current.readError).toBe('store closed');

    hook.result.current.retry();
    expect(watch.reopen).toHaveBeenCalledOnce();
  });

  // A change made in any window, this one's included, sends a frame.
  it("reads the picked cluster's rules again on each frame", async () => {
    const { mount, answer, sentCount } = setup();
    watch.data = settingsOf([rule('r1', 'Deny writes in c1')]);
    const hook = mount('c1');
    await answer('permissionRuleList', listOf([rule('r1', 'Deny writes in c1')]));
    await waitFor(() => expect(hook.result.current.rules).toHaveLength(1));

    const changed = sentCount();
    watch.data = settingsOf([]);
    hook.rerender({ clusterID: 'c1' });
    // The list held is older than the frame from the render that brings it
    // until the read answers.
    expect(hook.result.current.readingRules).toBe(true);
    expect(hook.result.current.rules).toHaveLength(1);
    await answer('permissionRuleList', listOf([]), { sentFrom: changed });

    await waitFor(() => expect(hook.result.current.rules).toEqual([]));
    expect(hook.result.current.readingRules).toBe(false);
  });

  // The watch holds its last frame through a reconnect: the list is asked for
  // once, when the replay's frame lands.
  it("reads the cluster's rules once across a reconnect", async () => {
    const { mount, pending, answer, sentCount } = setup();
    watch.data = settingsOf([]);
    const hook = mount('c1');
    await answer('permissionRuleList', listOf([]));
    await waitFor(() => expect(hook.result.current.readingRules).toBe(false));

    const dropped = sentCount();
    watch.connected = false;
    hook.rerender({ clusterID: 'c1' });
    expect(hook.result.current.readingRules).toBe(false);
    watch.connected = true;
    watch.data = settingsOf([]);
    hook.rerender({ clusterID: 'c1' });

    await waitFor(() => expect(pending('permissionRuleList', { sentFrom: dropped })).toHaveLength(1));
    expect(sentCount()).toBe(dropped + 1);
  });

  // A cluster picked again answers from urql's cache first, which can be
  // older than the settings.
  it('reads a cluster picked again as stale until its answer lands', async () => {
    const { mount, answer, sentCount } = setup();
    watch.data = settingsOf([]);
    const hook = mount('c1');
    await answer('permissionRuleList', listOf([rule('r1', 'Deny writes in c1')]));
    await waitFor(() => expect(hook.result.current.readingRules).toBe(false));
    hook.rerender({ clusterID: 'c2' });
    await answer('permissionRuleList', listOf([]));
    await waitFor(() => expect(hook.result.current.readingRules).toBe(false));

    const back = sentCount();
    hook.rerender({ clusterID: 'c1' });
    expect(hook.result.current.rules).toHaveLength(1);
    expect(hook.result.current.readingRules).toBe(true);
    await answer('permissionRuleList', listOf([]), { sentFrom: back });

    await waitFor(() => expect(hook.result.current.rules).toEqual([]));
    expect(hook.result.current.readingRules).toBe(false);
  });

  // The read sent first is torn down when the next is sent, so its late
  // answer is dropped.
  it('keeps the fresh read when the stale one answers last', async () => {
    const { mount, pending, answer, sentCount } = setup();
    watch.data = settingsOf([rule('r1', 'Deny writes in c1')]);
    const hook = mount('c1');
    await waitFor(() => expect(pending('permissionRuleList')).not.toHaveLength(0));

    const changed = sentCount();
    watch.data = settingsOf([]);
    hook.rerender({ clusterID: 'c1' });
    await answer('permissionRuleList', listOf([]), { sentFrom: changed });
    await waitFor(() => expect(hook.result.current.rules).toEqual([]));
    await answer('permissionRuleList', listOf([rule('r1', 'Deny writes in c1')]), { sentBefore: changed });

    expect(hook.result.current.rules).toEqual([]);
  });

  // With no cluster picked the frame holds every rule, so nothing is read.
  it('reads no list on a frame with no cluster picked', async () => {
    const { mount, sentCount } = setup();
    watch.data = settingsOf([]);
    const hook = mount(null);
    watch.data = settingsOf([rule('r1', 'Deny writes in c1')]);
    hook.rerender({ clusterID: null });

    expect(hook.result.current.rules).toHaveLength(1);
    expect(sentCount()).toBe(0);
  });

  it('takes an edit that took though its answer could not be read, and draws a refusal', async () => {
    const { mount, answer } = setup();
    watch.data = settingsOf([rule('r1', 'Deny writes in c1')]);
    const hook = mount(null);

    let took: boolean | undefined;
    await act(async () => {
      const editing = hook.result.current.updateRule('r1', edit);
      await answer('permissionRuleUpdate', {
        errors: [{ message: 'The change was saved', extensions: { code: 'KUBETAIL_SAVED_UNREAD' } }],
      });
      took = await editing;
    });
    expect(took).toBe(true);

    await act(async () => {
      const adding = hook.result.current.addRule(edit);
      await answer('permissionRuleAdd', {
        errors: [{ message: 'That rule is already held', extensions: { code: 'KUBETAIL_VALIDATION_ERROR' } }],
      });
      took = await adding;
    });
    expect(took).toBe(false);
    expect(hook.result.current.error).toBe('That rule is already held');
  });
});

describe('usePermissionModes', () => {
  const modes = { targets: [{ target: 'Kubernetes', defaultMode: 'Manual', accounts: [] }] };

  const wrapper = ({ children }: { children: ReactNode }) => createElement(PermissionModesProvider, null, children);

  it('holds the last modes through a reconnect, as not live', () => {
    const { result, rerender } = renderHook(() => usePermissionModes(), { wrapper });
    expect(result.current).toMatchObject({ targets: undefined, live: false });

    watch.data = modes;
    rerender();
    expect(result.current).toMatchObject({ targets: modes.targets, live: true });
    expect(watch.reduce.restart).toBeDefined();

    watch.connected = false;
    rerender();
    expect(result.current).toMatchObject({ targets: modes.targets, live: false });
  });

  it('opens one watch however many read it', () => {
    renderHook(() => [usePermissionModes(), usePermissionModes(), usePermissionModes()], { wrapper });
    expect(watch.opened).toBe(1);
    expect(watch.options).toBeUndefined();
  });

  it('refuses a reader outside the provider', () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => {});
    expect(() => renderHook(() => usePermissionModes())).toThrow(/PermissionModesProvider/);
    spy.mockRestore();
  });

  it('says why the watch fails, and opens it again on retry', () => {
    watch.error = { graphQLErrors: [{ message: 'store closed' }], message: '[GraphQL] store closed' };
    const { result } = renderHook(() => usePermissionModes(), { wrapper });
    expect(result.current.readError).toBe('store closed');

    result.current.retry();
    expect(watch.reopen).toHaveBeenCalledOnce();
  });
});
