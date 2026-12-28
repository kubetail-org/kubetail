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

import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { LiveMark } from './live-mark';

describe('LiveMark', () => {
  it('moves its three bars, and holds them still for a user who reduces motion', () => {
    render(<LiveMark />);
    const mark = screen.getByTestId('live-mark');
    expect(mark).toHaveAttribute('aria-hidden', 'true');
    const bars = [...mark.children];
    expect(bars).toHaveLength(3);
    bars.forEach((bar, i) => expect(bar).toHaveClass(`animate-live-bar-${i + 1}`, 'motion-reduce:animate-none'));
  });
});
