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

import { describe, expect, it, vi } from 'vitest';

import { copyToClipboard } from './clipboard';
import { onError, type AppError } from './error-bus';

describe('copyToClipboard', () => {
  it('writes the text and resolves true', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.assign(navigator, { clipboard: { writeText } });
    await expect(copyToClipboard('text')).resolves.toBe(true);
    expect(writeText).toHaveBeenCalledWith('text');
  });

  it.each([new Error('denied'), 'denied'])('reports a refused write as a failed write: %s', async (error) => {
    Object.assign(navigator, { clipboard: { writeText: vi.fn().mockRejectedValue(error) } });
    const seen: AppError[] = [];
    const unsubscribe = onError((e) => seen.push(e));
    await expect(copyToClipboard('text')).resolves.toBe(false);
    unsubscribe();
    expect(seen).toHaveLength(1);
    expect(seen[0].message).toBe('clipboard: write: denied');
    expect(seen[0].failedWrite).toBeDefined();
    expect((seen[0].cause as Error).cause).toBe(error);
  });

  it('reports a failed write where the Clipboard API is absent', async () => {
    Object.assign(navigator, { clipboard: undefined });
    const seen: AppError[] = [];
    const unsubscribe = onError((e) => seen.push(e));
    await expect(copyToClipboard('text')).resolves.toBe(false);
    unsubscribe();
    expect(seen).toHaveLength(1);
    expect(seen[0].failedWrite).toBeDefined();
  });
});
