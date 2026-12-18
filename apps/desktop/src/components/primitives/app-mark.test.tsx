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

import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';

import { AppMark } from './app-mark';

describe('AppMark', () => {
  afterEach(cleanup);

  it('draws the light and dark heptagons inline, decoratively', () => {
    render(<AppMark size={24} />);
    const mark = screen.getByTestId('app-mark');
    expect(mark).toHaveAttribute('aria-hidden', 'true');
    const [light, dark] = mark.querySelectorAll('svg');
    expect(light.querySelector('path')).toHaveAttribute('fill', '#456EDE');
    expect(light).toHaveClass('dark:hidden');
    expect(dark.querySelector('path')).toHaveAttribute('fill', '#1E3A8A');
    expect(dark).toHaveClass('hidden', 'dark:block');
  });

  it.each([
    [24, 'size-6'],
    [48, 'size-12'],
    [52, 'size-13'],
    [80, 'size-20'],
  ] as const)('draws the %ipx size', (size, sizeClass) => {
    render(<AppMark size={size} />);
    const mark = screen.getByTestId('app-mark');
    expect(mark).toHaveClass(sizeClass);
    const svgs = mark.querySelectorAll('svg');
    expect(svgs).toHaveLength(2);
    svgs.forEach((svg) => {
      expect(svg).toHaveAttribute('width', String(size));
      expect(svg).toHaveAttribute('height', String(size));
    });
  });
});
