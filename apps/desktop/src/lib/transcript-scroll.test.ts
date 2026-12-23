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

import { heldTop } from './transcript-scroll';

// A transcript 1000px high whose scroller sits 50px down the page, and a card that starts
// `cardTop` into its content.
function layout({ scrollTop, cardTop }: { scrollTop: number; cardTop: number }) {
  const at = (top: number) => () => ({ top }) as DOMRect;
  const scroller = document.createElement('div');
  Object.defineProperty(scroller, 'scrollHeight', { value: 1000 });
  scroller.scrollTop = scrollTop;
  scroller.getBoundingClientRect = at(50);
  const card = document.createElement('div');
  card.getBoundingClientRect = at(50 + cardTop - scrollTop);
  return { scroller, card };
}

describe('heldTop', () => {
  it('keeps a reader at the end there', () => {
    const { scroller, card } = layout({ scrollTop: 600, cardTop: 100 });
    expect(heldTop(scroller, { top: 600, following: true }, card, -168)).toBe(1000);
  });

  it('moves with a card that starts above the view, shrunk or grown', () => {
    const { scroller, card } = layout({ scrollTop: 500, cardTop: 100 });
    expect(heldTop(scroller, { top: 500, following: false }, card, -168)).toBe(332);
    expect(heldTop(scroller, { top: 500, following: false }, card, 168)).toBe(668);
  });

  it('moves nothing for a card that starts in or below the view', () => {
    const { scroller, card } = layout({ scrollTop: 500, cardTop: 500 });
    expect(heldTop(scroller, { top: 500, following: false }, card, -168)).toBe(500);
  });

  it('counts once a move the engine made first, a clamp or a correction of its own', () => {
    const { scroller, card } = layout({ scrollTop: 332, cardTop: 100 });
    expect(heldTop(scroller, { top: 500, following: false }, card, -168)).toBe(332);
  });
});
