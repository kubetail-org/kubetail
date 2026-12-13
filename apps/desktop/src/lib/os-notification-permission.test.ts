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
import { expect, it, vi } from 'vitest';

import { mockTauriCore } from '@/test-utils';

const { invokeMock, channels, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

const { useOSNotificationPermission } = await import('./os-notification-permission');

it('is undefined until the host’s first frame, then each frame it sends while mounted', () => {
  invokeMock.mockResolvedValue(undefined);
  const { result, unmount } = renderHook(() => useOSNotificationPermission());
  expect(result.current).toBeUndefined();
  const channel = channels.at(-1)!;
  expect(invokeMock).toHaveBeenCalledWith('os_notification_permission_state_watch', { channel });

  act(() => channel.onmessage!('Denied'));
  expect(result.current).toBe('Denied');
  unmount();
  channel.onmessage!('Granted');
});
