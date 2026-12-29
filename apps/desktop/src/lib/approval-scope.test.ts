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

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { keptScope, keepScope } from './approval-scope';

beforeEach(() => {
  sessionStorage.clear();
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('the scope a chat keeps', () => {
  it('is Once until the chat keeps one, then the last one kept', () => {
    expect(keptScope('c1')).toBe('Once');
    keepScope('c1', 'Command');
    keepScope('c1', 'Chat');
    expect(keptScope('c1')).toBe('Chat');
    expect(keptScope('c2')).toBe('Once');
  });

  it('is never Always', () => {
    keepScope('c1', 'Command');
    keepScope('c1', 'Always');
    expect(keptScope('c1')).toBe('Command');
  });

  it('reads a stored value it never keeps as Once', () => {
    sessionStorage.setItem('kubetail:approval-scope:c1', 'Always');
    expect(keptScope('c1')).toBe('Once');
  });

  // An older, wider scope must not outlive the write that replaces it.
  it('is forgotten when a write is refused', () => {
    keepScope('c1', 'Chat');
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('full');
    });
    keepScope('c1', 'Once');
    expect(keptScope('c1')).toBe('Once');
  });

  it('is Once when the store refuses every call', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('full');
    });
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied');
    });
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => {
      throw new Error('denied');
    });
    expect(() => keepScope('c1', 'Chat')).not.toThrow();
    expect(keptScope('c1')).toBe('Once');
  });
});
