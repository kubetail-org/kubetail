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
import { describe, expect, it } from 'vitest';

import { usePermissionSettings, type RuleInput } from './permission-settings';

// The hook over a real urql Client, cache and fetchExchange, as the app runs
// it; the Local Server is a fetch that holds each request until the test answers
// it, so a test orders the answers.

type Body = { data?: unknown; errors?: unknown[] };
type Request = { query: string; variables: { clusterID?: string }; answer: (body: Body) => void };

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

const settingsOf = (rules: unknown[]) => ({
  data: {
    permissionSettingsGet: { __typename: 'PermissionSettings', targets: [], rules, alwaysAsks: [], accessControl: [] },
  },
});

const listOf = (rules: unknown[]) => ({ data: { permissionRuleList: rules } });

const removed = { data: { permissionRuleRemove: { __typename: 'PermissionSettings', alwaysAsks: [] } } };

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

function setup() {
  const sent: Request[] = [];
  const fetch = (_url: RequestInfo | URL, init?: RequestInit) =>
    new Promise<Response>((resolve) => {
      const { query, variables } = JSON.parse(init?.body as string);
      sent.push({
        query,
        variables: variables ?? {},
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
  type Window = { clusterID?: string; sentFrom?: number; sentBefore?: number };
  const pending = (field: string, { clusterID, sentFrom = 0, sentBefore = Infinity }: Window = {}) =>
    sent.filter(
      (r, i) =>
        i >= sentFrom &&
        i < sentBefore &&
        !answered.has(r) &&
        r.query.includes(field) &&
        (clusterID === undefined || r.variables.clusterID === clusterID),
    );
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
  // The cluster's first read is answered after the removal, holding the rule
  // removed; the removal's answer reads the list again.
  it("reads the picked cluster's rules again when a change lands while its first read is out", async () => {
    const { mount, pending, answer, sentCount } = setup();
    const hook = mount(null);
    await answer('permissionSettingsGet', settingsOf([rule('r1', 'Deny writes in c1')]));

    let removing!: Promise<void>;
    act(() => {
      removing = Promise.resolve(hook.result.current.removeRule('r1'));
    });
    hook.rerender({ clusterID: 'c1' });
    await waitFor(() => expect(pending('permissionRuleList', { clusterID: 'c1' })).not.toHaveLength(0));
    const landed = sentCount();
    await answer('permissionRuleRemove', removed);
    await act(() => removing);
    await answer('permissionRuleList', listOf([rule('r1', 'Deny writes in c1')]), { sentBefore: landed });
    await answer('permissionRuleList', listOf([]), { clusterID: 'c1', sentFrom: landed });

    await waitFor(() => expect(hook.result.current.rules).toEqual([]));
  });

  // The same, the answers the other way round: the read sent first is torn
  // down when the next is sent, so its late answer is dropped.
  it('keeps the fresh read when the stale one answers last', async () => {
    const { mount, pending, answer, sentCount } = setup();
    const hook = mount(null);
    await answer('permissionSettingsGet', settingsOf([rule('r1', 'Deny writes in c1')]));

    let removing!: Promise<void>;
    act(() => {
      removing = Promise.resolve(hook.result.current.removeRule('r1'));
    });
    hook.rerender({ clusterID: 'c1' });
    await waitFor(() => expect(pending('permissionRuleList', { clusterID: 'c1' })).not.toHaveLength(0));
    const landed = sentCount();
    await answer('permissionRuleRemove', removed);
    await act(() => removing);
    await answer('permissionRuleList', listOf([]), { clusterID: 'c1', sentFrom: landed });
    await waitFor(() => expect(hook.result.current.rules).toEqual([]));
    await answer('permissionRuleList', listOf([rule('r1', 'Deny writes in c1')]), { sentBefore: landed });

    expect(hook.result.current.rules).toEqual([]);
  });

  // The pane that sent the removal unmounted; the one opened after it hears
  // the answer and reads its cluster's rules again.
  it('reads again in a pane opened while a change was out', async () => {
    const { mount, pending, answer, sentCount } = setup();
    const first = mount(null);
    await answer('permissionSettingsGet', settingsOf([rule('r1', 'Deny writes in c1')]));
    let removing!: Promise<void>;
    act(() => {
      removing = Promise.resolve(first.result.current.removeRule('r1'));
    });
    first.unmount();

    const second = mount('c1');
    await waitFor(() => expect(pending('permissionRuleList', { clusterID: 'c1' })).not.toHaveLength(0));
    const landed = sentCount();
    await answer('permissionRuleRemove', removed);
    await act(() => removing);
    await answer('permissionRuleList', listOf([rule('r1', 'Deny writes in c1')]), { sentBefore: landed });
    await answer('permissionRuleList', listOf([]), { clusterID: 'c1', sentFrom: landed });

    await waitFor(() => expect(second.result.current.rules).toEqual([]));
  });

  // A change that took though its answer could not be read carries no type
  // for urql's cache to know it by.
  it('reads every rule again when an edit took though its answer could not be read', async () => {
    const { mount, answer, sentCount } = setup();
    const hook = mount(null);
    await answer('permissionSettingsGet', settingsOf([rule('r1', 'Deny writes in c1')]));

    const landed = sentCount();
    let took: boolean | undefined;
    await act(async () => {
      const editing = hook.result.current.updateRule('r1', edit);
      await answer('permissionRuleUpdate', {
        errors: [{ message: 'The change was saved', extensions: { code: 'KUBETAIL_SAVED_UNREAD' } }],
      });
      took = await editing;
    });
    expect(took).toBe(true);
    await answer('permissionSettingsGet', settingsOf([rule('r1', 'Ask for writes in c1')]), { sentFrom: landed });

    await waitFor(() => expect(hook.result.current.rules?.map((r) => r.line)).toEqual(['Ask for writes in c1']));
  });

  // Another window added r2 after the settings were read; the cluster's list
  // shows it, and so does every rule once the filter leaves the cluster. Until
  // that read answers, the hook says it is reading.
  it('reads every rule again when the filter returns to every cluster', async () => {
    const { mount, answer, sentCount } = setup();
    const hook = mount(null);
    await answer('permissionSettingsGet', settingsOf([rule('r1', 'Deny writes in c1')]));
    expect(hook.result.current.readingSettings).toBe(false);

    hook.rerender({ clusterID: 'c1' });
    const both = [rule('r1', 'Deny writes in c1'), rule('r2', 'Ask for writes in c1')];
    await answer('permissionRuleList', listOf(both), { clusterID: 'c1' });
    await waitFor(() => expect(hook.result.current.rules).toHaveLength(2));

    const left = sentCount();
    hook.rerender({ clusterID: null });
    await waitFor(() => expect(hook.result.current.readingSettings).toBe(true));
    await answer('permissionSettingsGet', settingsOf(both), { sentFrom: left });
    await waitFor(() => expect(hook.result.current.rules).toHaveLength(2));
    expect(hook.result.current.readingSettings).toBe(false);
  });
});
