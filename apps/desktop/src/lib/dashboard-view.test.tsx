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

import { act, render, renderHook } from '@testing-library/react';
import { useState } from 'react';
import type { ReactNode } from 'react';
import { describe, expect, it } from 'vitest';

import type { DashboardStatusTab } from '@/gql/graphql';

import {
  DashboardViewProvider,
  NONE_REMOVED,
  objectInputOf,
  useDashboardContext,
  useDashboardView,
  useShowDashboardControls,
  useShowDashboardObject,
  useShowDashboardPage,
  viewInputOf,
} from './dashboard-view';
import type { DashboardView, RemovedChips, ShownObject, ShownPage } from './dashboard-view';

const PODS: ShownPage = { page: 'KIND', label: 'Pods', apiVersion: 'v1', resource: 'pods', served: true };
// Pods held through a replay of the catalog.
const HELD_PODS: ShownPage = { ...PODS, served: false };
const EVENTS: ShownPage = { page: 'EVENTS', label: 'Events' };
const POD: ShownObject = { apiVersion: 'v1', resource: 'pods', kind: 'Pod', uid: 'a1b2-c3', name: 'web-1' };

type Shown = {
  page?: ShownPage;
  namespace?: string;
  status?: DashboardStatusTab | null;
  filter?: string;
  object?: ShownObject;
  table?: boolean;
};

// A dashboard page as the routes write it: the page, a table's controls while the
// table is mounted, and the open object.
function Page({ page, namespace, object }: Shown) {
  useShowDashboardPage(page, namespace);
  useShowDashboardObject(object);
  return null;
}

function Table({ status = null, filter = '' }: Shown) {
  useShowDashboardControls(status, filter);
  return null;
}

function Screen(shown: Shown) {
  return (
    <>
      <Page {...shown} />
      {shown.table !== false && <Table {...shown} />}
    </>
  );
}

// The provider with a page under it, and the reader beside the page, as the sidebar's
// composer is beside the routes.
function renderDashboard<T>(read: () => T, shown: Shown) {
  let screen = shown;
  const wrapper = ({ children }: { children: ReactNode }) => (
    <DashboardViewProvider>
      <Screen {...screen} />
      {children}
    </DashboardViewProvider>
  );
  const hook = renderHook(read, { wrapper });
  return {
    ...hook,
    show: (next: Shown) => {
      screen = next;
      hook.rerender();
    },
  };
}

// The chips, with their removals held above the hook, as the outbox holds them.
function useChips() {
  const [removed, setRemoved] = useState<RemovedChips>(NONE_REMOVED);
  return useDashboardContext(removed, setRemoved);
}

// The chips beside what they have removed.
function useRemovedChips() {
  const [removed, setRemoved] = useState<RemovedChips>(NONE_REMOVED);
  return { ...useDashboardContext(removed, setRemoved), removed };
}

const view = (over: Partial<DashboardView>): DashboardView => ({
  page: PODS,
  namespace: undefined,
  controls: { status: null, filter: '' },
  object: undefined,
  ...over,
});

describe('DashboardViewProvider', () => {
  it('follows the page, its scope, its table and its open object', () => {
    const { result, show } = renderDashboard(useDashboardView, {
      page: PODS,
      namespace: 'shop',
      status: 'FAILING',
      filter: 'web',
      object: POD,
    });
    expect(result.current).toEqual({
      page: PODS,
      namespace: 'shop',
      controls: { status: 'FAILING', filter: 'web' },
      object: POD,
    });

    show({ page: EVENTS });
    expect(result.current).toEqual({
      page: EVENTS,
      namespace: undefined,
      controls: { status: null, filter: '' },
      object: undefined,
    });
  });

  it('forgets each part as its writer unmounts', () => {
    const { result, show } = renderDashboard(useDashboardView, { page: PODS, filter: 'web', object: POD });
    show({ page: PODS, object: POD, table: false });
    expect(result.current.controls).toEqual({ status: null, filter: '' });
    expect(result.current.object).toEqual(POD);
  });

  it('shows nothing once the dashboard is gone', () => {
    let mounted = true;
    const wrapper = ({ children }: { children: ReactNode }) => (
      <DashboardViewProvider>
        {mounted && <Screen page={PODS} filter="web" object={POD} />}
        {children}
      </DashboardViewProvider>
    );
    const { result, rerender } = renderHook(useDashboardView, { wrapper });
    mounted = false;
    rerender();
    expect(result.current).toEqual({
      page: undefined,
      namespace: undefined,
      controls: { status: null, filter: '' },
      object: undefined,
    });
  });

  it('shows nothing, and takes no write, outside a provider', () => {
    const { result } = renderHook(useDashboardView);
    render(<Screen page={PODS} object={POD} />);
    expect(result.current.page).toBeUndefined();
    expect(result.current.object).toBeUndefined();
  });
});

describe('viewInputOf', () => {
  it("names a KIND page's kind, scope, tab and filter", () => {
    expect(viewInputOf(view({ namespace: 'shop', controls: { status: 'OK', filter: 'web' } }))).toEqual({
      page: 'KIND',
      apiVersion: 'v1',
      resource: 'pods',
      namespace: 'shop',
      status: 'OK',
      filter: 'web',
    });
  });

  it('names no kind and no tab on another page', () => {
    expect(viewInputOf(view({ page: EVENTS, controls: { status: 'OK', filter: 'oom' } }))).toEqual({
      page: 'EVENTS',
      apiVersion: null,
      resource: null,
      namespace: null,
      status: null,
      filter: 'oom',
    });
  });

  // The Local Server refuses a send whose namespace is not a DNS-1123 label.
  it('is null off the dashboard, and under a scope no namespace can be', () => {
    expect(viewInputOf(view({ page: undefined }))).toBeNull();
    expect(viewInputOf(view({ namespace: 'Not A Label' }))).toBeNull();
    expect(viewInputOf(view({ namespace: 'a'.repeat(64) }))).toBeNull();
    expect(viewInputOf(view({ namespace: 'a'.repeat(63) }))?.namespace).toBe('a'.repeat(63));
  });

  // The Local Server refuses a send naming a kind its cache lacks, or one it would not take.
  it('is null for a kind the catalog does not serve, or the Local Server would not take', () => {
    expect(viewInputOf(view({ page: HELD_PODS }))).toBeNull();
    expect(viewInputOf(view({ page: { ...PODS, apiVersion: `${'a'.repeat(250)}/v1beta1` } }))).toBeNull();
    expect(viewInputOf(view({ page: { ...PODS, apiVersion: 'apps /v1' } }))).toBeNull();
    expect(viewInputOf(view({ page: { ...PODS, resource: 'a'.repeat(254) } }))).toBeNull();
    expect(viewInputOf(view({ page: { ...PODS, resource: 'pods/log' } }))).toBeNull();
    expect(viewInputOf(view({ page: { ...PODS, resource: 'a'.repeat(253) } }))?.resource).toBe('a'.repeat(253));
  });

  it('cuts the filter to 256 bytes between characters', () => {
    expect(viewInputOf(view({ controls: { status: null, filter: 'x'.repeat(300) } }))?.filter).toBe('x'.repeat(256));
    // Each é is two bytes: 128 fit, and the 129th is left whole or not at all.
    const cut = viewInputOf(view({ controls: { status: null, filter: `${'é'.repeat(128)}éé` } }))?.filter;
    expect(cut).toBe('é'.repeat(128));
    expect(viewInputOf(view({ controls: { status: null, filter: `x${'é'.repeat(128)}` } }))?.filter).toBe(
      `x${'é'.repeat(127)}`,
    );
  });
});

describe('objectInputOf', () => {
  it("is the object's identity alone", () => {
    expect(objectInputOf(view({ object: POD }))).toEqual({ apiVersion: 'v1', resource: 'pods', uid: 'a1b2-c3' });
  });

  it('is null with none open, and for a uid the Local Server would refuse', () => {
    expect(objectInputOf(view({}))).toBeNull();
    expect(objectInputOf(view({ object: { ...POD, uid: 'not/a uid' } }))).toBeNull();
    expect(objectInputOf(view({ object: { ...POD, uid: 'a'.repeat(65) } }))).toBeNull();
    expect(objectInputOf(view({ object: { ...POD, apiVersion: `${'a'.repeat(250)}/v1beta1` } }))).toBeNull();
    expect(objectInputOf(view({ object: { ...POD, resource: 'Pods' } }))).toBeNull();
  });

  // The open object is of the page's kind, which the Local Server refuses while unserved.
  it('is null on a KIND page whose kind is not served', () => {
    expect(objectInputOf(view({ page: HELD_PODS, object: POD }))).toBeNull();
    expect(objectInputOf(view({ page: EVENTS, object: POD }))).not.toBeNull();
  });
});

describe('useDashboardContext', () => {
  it('rides the view and the object, each with its chip', () => {
    const { result } = renderDashboard(useChips, { page: PODS, object: POD });
    expect(result.current.view).toEqual({ label: 'Pods · All namespaces' });
    expect(result.current.object).toEqual({ kind: 'Pod', name: 'web-1' });
    expect(result.current.context).toEqual({
      input: {
        view: { page: 'KIND', apiVersion: 'v1', resource: 'pods', namespace: null, status: null, filter: '' },
        object: { apiVersion: 'v1', resource: 'pods', uid: 'a1b2-c3' },
      },
      view: { label: 'Pods · All namespaces' },
      object: { kind: 'Pod', name: 'web-1' },
    });
  });

  it('names the scope on the view chip', () => {
    const { result } = renderDashboard(useChips, { page: EVENTS, namespace: 'shop' });
    expect(result.current.view).toEqual({ label: 'Events · shop' });
    expect(result.current.object).toBeNull();
  });

  it("leaves a removed chip's part out, and sends nothing with both removed", () => {
    const { result } = renderDashboard(useChips, { page: PODS, object: POD });
    act(() => result.current.removeView());
    expect(result.current.view).toBeNull();
    expect(result.current.context).toEqual({
      input: { view: null, object: expect.objectContaining({ uid: 'a1b2-c3' }) },
      view: null,
      object: { kind: 'Pod', name: 'web-1' },
    });

    act(() => result.current.removeObject());
    expect(result.current.object).toBeNull();
    expect(result.current.context).toBeNull();
  });

  it('draws the view chip on another page, scope, tab or filter, and hides it back on the removed one', () => {
    const changes: Shown[] = [
      { page: EVENTS },
      { page: PODS, namespace: 'shop' },
      { page: PODS, status: 'FAILING' },
      { page: PODS, filter: 'web' },
    ];
    for (const change of changes) {
      const { result, show } = renderDashboard(useChips, { page: PODS });
      act(() => result.current.removeView());
      // The same view written again is still the removed one.
      show({ page: { ...PODS } });
      expect(result.current.view).toBeNull();
      show(change);
      expect(result.current.view).not.toBeNull();
      show({ page: PODS });
      expect(result.current.view).toBeNull();
    }
  });

  it('keeps every removed chip out, however many are removed after it', () => {
    const POD_2 = { ...POD, uid: 'd4', name: 'web-2' };
    const { result, show } = renderDashboard(useChips, { page: PODS, object: POD });
    act(() => result.current.removeView());
    act(() => result.current.removeObject());
    show({ page: EVENTS, object: POD_2 });
    act(() => result.current.removeView());
    act(() => result.current.removeObject());

    show({ page: PODS, object: POD });
    expect(result.current.view).toBeNull();
    expect(result.current.object).toBeNull();
    expect(result.current.context).toBeNull();
  });

  // A replay of the catalog takes the view off the send, not out of the user's sight.
  it('keeps a removed view chip out through a replay', () => {
    const { result, show } = renderDashboard(useChips, { page: PODS, filter: 'web' });
    act(() => result.current.removeView());
    show({ page: HELD_PODS, filter: 'web' });
    expect(result.current.context).toBeNull();
    show({ page: PODS, filter: 'web' });
    expect(result.current.view).toBeNull();
  });

  // The send cuts the filter to 256 bytes; the table filters by all of it.
  it('brings the view chip back on a filter changed past the cut', () => {
    const { result, show } = renderDashboard(useChips, { page: PODS, filter: `${'x'.repeat(256)}a` });
    act(() => result.current.removeView());
    show({ page: PODS, filter: `${'x'.repeat(256)}b` });
    expect(result.current.view).not.toBeNull();
  });

  it('draws the object chip for another uid, and hides it back on the removed one', () => {
    const { result, show } = renderDashboard(useChips, { page: PODS, object: POD });
    act(() => result.current.removeObject());
    show({ page: PODS, object: { ...POD, name: 'web-1' } });
    expect(result.current.object).toBeNull();
    show({ page: PODS, object: { ...POD, uid: 'd4', name: 'web-2' } });
    expect(result.current.object).toEqual({ kind: 'Pod', name: 'web-2' });
    show({ page: PODS });
    show({ page: PODS, object: POD });
    expect(result.current.object).toBeNull();
  });

  it('has no chip off the dashboard', () => {
    const { result } = renderHook(useChips);
    expect(result.current).toMatchObject({ view: null, object: null, context: null });
  });

  it('removes a chip once, and nothing where none is drawn', () => {
    const { result, show } = renderDashboard(useRemovedChips, { page: PODS, object: POD });
    act(() => result.current.removeView());
    act(() => result.current.removeView());
    expect(result.current.removed.views).toHaveLength(1);

    show({ page: PODS });
    act(() => result.current.removeObject());
    expect(result.current.removed.objects).toEqual([]);
  });
});
