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

import { mockTauriCore } from '@/test-utils';

const { invokeMock, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

describe('install-error-handlers', () => {
  it('records an uncaught rejection once imported', async () => {
    invokeMock.mockResolvedValue(undefined);
    await import('./install-error-handlers');

    window.dispatchEvent(Object.assign(new Event('unhandledrejection'), { reason: new Error('module failed') }));

    expect(invokeMock).toHaveBeenCalledWith('webview_record_error', {
      record: expect.objectContaining({ source: 'render', message: 'module failed' }),
    });
  });
});
