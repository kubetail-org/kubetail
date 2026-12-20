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
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { onError } from '@/lib/error-bus';
import { mockTauriCore } from '@/test-utils';

const { invokeMock, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

const { pickAttachments } = await import('./attachment-picker');

beforeEach(() => {
  invokeMock.mockReset();
});

describe('pickAttachments', () => {
  it('asks the host for a picker by kind alone and attaches each path as the kind the host read', async () => {
    invokeMock.mockResolvedValueOnce({
      attachments: [
        { path: '/home/me/values.yaml', kind: 'File' },
        { path: '/home/me/code', kind: 'Folder' },
      ],
      dropped: 0,
    });
    expect(await pickAttachments('filesAndFolders')).toEqual({
      attachments: [
        { kind: 'File', path: '/home/me/values.yaml' },
        { kind: 'Folder', path: '/home/me/code' },
      ],
      dropped: 0,
    });
    expect(invokeMock).toHaveBeenLastCalledWith('pick_attachments', { pick: 'filesAndFolders' });

    invokeMock.mockResolvedValueOnce({ attachments: [], dropped: 0 });
    await pickAttachments('folder');
    expect(invokeMock).toHaveBeenLastCalledWith('pick_attachments', { pick: 'folder' });
  });

  it('attaches nothing when the user cancels', async () => {
    invokeMock.mockResolvedValueOnce({ attachments: [], dropped: 0 });
    expect(await pickAttachments('files')).toEqual({ attachments: [], dropped: 0 });
  });

  it('counts what the host picked but could not name', async () => {
    invokeMock.mockResolvedValueOnce({ attachments: [{ path: '/home/me/a.txt', kind: 'File' }], dropped: 2 });
    expect(await pickAttachments('files')).toEqual({
      attachments: [{ kind: 'File', path: '/home/me/a.txt' }],
      dropped: 2,
    });
  });

  it('attaches nothing and reports it when the host fails', async () => {
    const errors: unknown[] = [];
    const off = onError((e) => errors.push(e));
    invokeMock.mockRejectedValueOnce(new Error('no window'));
    expect(await pickAttachments('folder')).toEqual({ attachments: [], dropped: 0 });
    off();
    expect(errors).toHaveLength(1);
  });
});
