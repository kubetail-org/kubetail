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

import { SyncingIcon } from './syncing-icon';

describe('SyncingIcon', () => {
  it('turns, and holds still for a user who reduces motion', () => {
    render(<SyncingIcon className="size-3" />);
    const icon = screen.getByTestId('syncing-icon');
    expect(icon).toHaveClass('animate-spin', 'motion-reduce:animate-none', 'size-3');
    expect(icon).toHaveAttribute('aria-hidden', 'true');
  });
});
