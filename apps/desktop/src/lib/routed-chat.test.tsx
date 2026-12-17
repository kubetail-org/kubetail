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
import type { ReactNode } from 'react';
import { describe, expect, it } from 'vitest';

import { RoutedChatProvider, useReportRoutedChat, useRoutedChatCluster } from './routed-chat';

function Pane({
  chatID,
  drawnIn = 'k1',
  enabled = true,
}: {
  chatID: string;
  drawnIn?: string | null;
  enabled?: boolean;
}) {
  useReportRoutedChat(chatID, drawnIn, enabled);
  return null;
}

function DrawnIn({ chatID }: { chatID: string | undefined }) {
  return <p data-testid="drawn-in">{String(useRoutedChatCluster(chatID))}</p>;
}

const drawnIn = () => screen.getByTestId('drawn-in').textContent;

describe('routed chat', () => {
  it('names the cluster the pane draws its chat in', () => {
    render(
      <RoutedChatProvider>
        <Pane chatID="c1" />
        <DrawnIn chatID="c1" />
      </RoutedChatProvider>,
    );
    expect(drawnIn()).toBe('k1');
  });

  it.each([
    ['a chat the pane does not draw', 'c1', null],
    ['another chat than the reported one', 'c2', 'k1'],
    ['no chat', undefined, 'k1'],
  ])('names no cluster for %s', (_, asked, reported) => {
    render(
      <RoutedChatProvider>
        <Pane chatID="c1" drawnIn={reported} />
        <DrawnIn chatID={asked} />
      </RoutedChatProvider>,
    );
    expect(drawnIn()).toBe('null');
  });

  it('forgets the report when the pane stops reporting or unmounts', () => {
    const tree = (pane: ReactNode) => (
      <RoutedChatProvider>
        {pane}
        <DrawnIn chatID="c1" />
      </RoutedChatProvider>
    );
    const { rerender } = render(tree(<Pane chatID="c1" />));
    rerender(tree(<Pane chatID="c1" enabled={false} />));
    expect(drawnIn()).toBe('null');
    rerender(tree(<Pane chatID="c1" />));
    expect(drawnIn()).toBe('k1');
    rerender(tree(null));
    expect(drawnIn()).toBe('null');
  });

  it('reports nothing outside the provider', () => {
    render(
      <>
        <Pane chatID="c1" />
        <DrawnIn chatID="c1" />
      </>,
    );
    expect(drawnIn()).toBe('null');
  });
});
