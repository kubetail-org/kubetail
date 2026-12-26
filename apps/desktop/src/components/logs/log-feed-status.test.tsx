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

import { LogFeedStatus } from './log-feed-status';
import type { LogFeed } from './log-viewer';

const draw = (over: Partial<LogFeed> = {}) =>
  render(
    <p data-testid="status">
      <LogFeedStatus feed={{ state: 'live', notices: 0, ...over }} />
    </p>,
  );
const status = () => screen.getByTestId('status');
const dot = () => status().querySelector('[aria-hidden]');

describe('LogFeedStatus', () => {
  it('says the feed is live, with a green dot', () => {
    draw();
    expect(status()).toHaveTextContent(/^Live$/);
    expect(dot()).toHaveClass('bg-success');
  });

  it.each([
    ['loading', 'Loading'],
    ['failed', 'Not loaded'],
    ['paused', 'Paused'],
    ['ended', 'Ended'],
  ] as const)('says the feed is %s as %s, with a muted dot', (state, label) => {
    draw({ state });
    expect(status()).toHaveTextContent(new RegExp(`^${label}$`));
    expect(dot()).toHaveClass('bg-muted-foreground');
  });

  it.each([
    [1, '· 1 notice'],
    [3, '· 3 notices'],
  ])('counts %i notices', (notices, said) => {
    draw({ state: 'paused', notices });
    expect(status()).toHaveTextContent(`Paused${said}`);
  });
});
