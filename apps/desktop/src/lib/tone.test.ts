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

import { describe, expect, it } from 'vitest';

import { drawnTone } from './tone';

describe('drawnTone', () => {
  it('draws a status catching up at ok muted, and keeps every other tone', () => {
    expect(drawnTone('ok', true)).toBe('muted');
    expect(drawnTone('ok', false)).toBe('ok');
    expect(drawnTone('attention', true)).toBe('attention');
    expect(drawnTone('error', true)).toBe('error');
    expect(drawnTone('muted', true)).toBe('muted');
  });
});
