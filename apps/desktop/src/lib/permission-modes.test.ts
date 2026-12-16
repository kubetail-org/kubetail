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

import { looser, MODES, stricter } from './permission-modes';

describe('permission modes', () => {
  it('orders Read-only, Manual, then Auto', () => {
    expect(MODES.map((m) => m.label)).toEqual(['Read-only', 'Manual', 'Auto']);
    expect(looser('Ask', 'ReadOnly')).toBe(true);
    expect(looser('Auto', 'Ask')).toBe(true);
    expect(looser('ReadOnly', 'ReadOnly')).toBe(false);
    expect(looser('ReadOnly', 'Auto')).toBe(false);
  });

  it('takes the stricter of two modes, whichever comes first', () => {
    expect(stricter('Auto', 'Ask')).toBe('Ask');
    expect(stricter('Ask', 'Auto')).toBe('Ask');
    expect(stricter('ReadOnly', 'Ask')).toBe('ReadOnly');
    expect(stricter('Ask', 'Ask')).toBe('Ask');
  });

  it('offers no Auto yet', () => {
    expect(MODES.find((m) => m.value === 'Auto')?.disabled).toBe(true);
  });
});
