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
import { describe, expect, it, vi } from 'vitest';

const { useObjectsMock } = vi.hoisted(() => ({ useObjectsMock: vi.fn() }));
vi.mock('@/lib/cluster-cached-data-objects', () => ({ useClusterCachedDataObjects: useObjectsMock }));

const { objectYaml, useObjectYaml } = await import('./object-yaml');

describe('objectYaml', () => {
  it('leads with kubectl’s keys, the rest in the body’s order', () => {
    const body = { status: { phase: 'Running' }, extra: 1, metadata: { name: 'web' }, kind: 'Pod', apiVersion: 'v1' };
    expect(objectYaml(body)).toBe(
      'apiVersion: v1\nkind: Pod\nmetadata:\n  name: web\nstatus:\n  phase: Running\nextra: 1\n',
    );
  });

  it('keeps a long value on its line', () => {
    const long = 'x '.repeat(100).trim();
    expect(objectYaml({ data: { note: long } })).toBe(`data:\n  note: ${long}\n`);
  });

  it('prints a body that is not an object as it is', () => {
    expect(objectYaml(null)).toBe('null\n');
    expect(objectYaml(undefined)).toBe('null\n');
    expect(objectYaml(['a'])).toBe('- a\n');
  });
});

describe('useObjectYaml', () => {
  const POD = { apiVersion: 'v1', resource: 'pods', kind: 'Pod', uid: 'u1', namespace: 'shop', name: 'web-1' };
  const row = (phase: string, uid = 'u1') => ({ uid, name: 'web-1', rawJSON: { status: { phase } } });
  const watch = (objects: unknown[], phase = 'live', active = true) =>
    useObjectsMock.mockReturnValue({ objects, active, phase });
  const RUNNING = 'status:\n  phase: Running\n';

  it('watches the object’s kind on a connection of its own', () => {
    watch([]);
    renderHook(() => useObjectYaml(POD));
    expect(useObjectsMock).toHaveBeenCalledWith(POD, { unshared: true });
  });

  it('follows the body live as it changes', () => {
    watch([row('Pending')]);
    const { result, rerender } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'live', yaml: 'status:\n  phase: Pending\n' });
    watch([row('Running')]);
    rerender();
    expect(result.current).toEqual({ state: 'live', yaml: RUNNING });
  });

  it('keeps the last body through a reconnect, and marks it deleted once the live watch lacks it', () => {
    watch([row('Running')]);
    const { result, rerender } = renderHook(() => useObjectYaml(POD));
    watch([], 'reconnecting');
    rerender();
    expect(result.current).toEqual({ state: 'reconnecting', yaml: RUNNING });
    watch([row('Running', 'other')]);
    rerender();
    expect(result.current).toEqual({ state: 'deleted', yaml: RUNNING });
  });

  it('waits for the snapshot, then says the object is missing from it', () => {
    watch([], 'connecting');
    const { result, rerender } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'loading', yaml: undefined });
    watch([row('Running', 'other')]);
    rerender();
    expect(result.current).toEqual({ state: 'missing', yaml: undefined });
  });

  it('says there is no cache without an active one', () => {
    watch([row('Running')], 'live', false);
    const { result } = renderHook(() => useObjectYaml(POD));
    expect(result.current).toEqual({ state: 'no-cache', yaml: undefined });
  });
});
