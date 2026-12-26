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

import { FilterNote } from './filter-note';

describe('FilterNote', () => {
  it('says how many containers of all the filter shows, muted', () => {
    render(<FilterNote summary={{ shown: 2, total: 6 }} className="px-1" />);
    expect(screen.getByTestId('logs-filtered')).toHaveTextContent('2 of 6 containers');
    expect(screen.getByTestId('logs-filtered')).toHaveClass('text-xs', 'text-muted-foreground', 'px-1');
  });

  it('names one container in the singular', () => {
    render(<FilterNote summary={{ shown: 0, total: 1 }} />);
    expect(screen.getByTestId('logs-filtered')).toHaveTextContent('0 of 1 container');
  });
});
