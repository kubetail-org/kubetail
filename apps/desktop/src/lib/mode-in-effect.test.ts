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

const { targets } = vi.hoisted(() => {
  const watched: { current: unknown } = { current: undefined };
  return { targets: watched };
});
vi.mock('@/lib/permission-settings', () => ({
  usePermissionModes: () => ({ targets: targets.current, readError: null, retry: () => {} }),
}));

const { modeInEffect, sentModeInEffect, useClusterMode, useSentModeInEffect } = await import('./mode-in-effect');

describe('modeInEffect', () => {
  // The rows Local-Server's TestTheModeInEffectIsTheStricterOfTheChatsAndItsClusters pins.
  it.each([
    [null, 'ReadOnly', 'ReadOnly'],
    [null, 'Manual', 'Manual'],
    ['ReadOnly', 'Manual', 'ReadOnly'],
    ['Auto', 'Manual', 'Manual'],
  ] as const)("takes the chat's %s under its cluster's %s as %s", (own, cluster, want) => {
    expect(modeInEffect(own, cluster)).toBe(want);
  });
});

describe('sentModeInEffect', () => {
  it('names the mode in effect in the sandbox', () => {
    expect(sentModeInEffect(true, false, 'ReadOnly', 'Manual')).toBe('ReadOnly');
  });

  it('names none outside the sandbox or with no sandbox, known or not', () => {
    expect(sentModeInEffect(true, true, undefined, undefined)).toBeNull();
    expect(sentModeInEffect(false, false, undefined, undefined)).toBeNull();
  });

  it('is unknown until the sandbox, the switch and both modes are', () => {
    expect(sentModeInEffect(undefined, false, null, 'Manual')).toBeUndefined();
    expect(sentModeInEffect(true, undefined, null, 'Manual')).toBeUndefined();
    expect(sentModeInEffect(true, false, undefined, 'Manual')).toBeUndefined();
    expect(sentModeInEffect(true, false, null, undefined)).toBeUndefined();
  });
});

describe('useClusterMode', () => {
  const kube = { target: 'Kubernetes', defaultMode: 'Manual', accounts: [{ clusterID: '1', mode: 'ReadOnly' }] };

  it("reads a cluster's own entry, else its target's default", () => {
    targets.current = [kube];
    expect(renderHook(() => useClusterMode('1')).result.current.clusterMode).toBe('ReadOnly');
    expect(renderHook(() => useClusterMode('2')).result.current.clusterMode).toBe('Manual');
  });

  it('is unknown with no cluster or before the watch answers', () => {
    targets.current = [kube];
    expect(renderHook(() => useClusterMode(undefined)).result.current.clusterMode).toBeUndefined();
    targets.current = undefined;
    expect(renderHook(() => useClusterMode('1')).result.current.clusterMode).toBeUndefined();
  });
});

describe('useSentModeInEffect', () => {
  it("names the mode in effect under the cluster's mode it reads", () => {
    targets.current = [{ target: 'Kubernetes', defaultMode: 'ReadOnly', accounts: [] }];
    expect(renderHook(() => useSentModeInEffect('1', true, false, null)).result.current).toBe('ReadOnly');
  });
});
