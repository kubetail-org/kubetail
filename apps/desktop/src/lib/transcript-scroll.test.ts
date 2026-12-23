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

import { createPressHold, heldTop } from './transcript-scroll';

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

describe('createPressHold', () => {
  const onRelease = vi.fn();
  let hold = createPressHold();
  let stop = () => {};
  let content: HTMLElement;
  let button: HTMLElement;
  // Where jsdom, which lays nothing out, says each element is.
  const tops = new Map<Element, number>();

  const add = (parent: Element, top: number, tag = 'div') => {
    const el = parent.appendChild(document.createElement(tag));
    tops.set(el, top);
    el.getBoundingClientRect = () => ({ top: tops.get(el)! }) as DOMRect;
    return el;
  };
  const pointer = (type: string, init: PointerEventInit = {}, target: Element = button) =>
    target.dispatchEvent(new PointerEvent(type, { bubbles: true, buttons: 1, pointerId: 1, ...init }));

  beforeEach(() => {
    vi.useFakeTimers();
    onRelease.mockReset();
    tops.clear();
    content = add(document.body, 0);
    button = add(content, 100, 'button');
    hold = createPressHold();
    stop = hold.watch(content, onRelease);
  });
  afterEach(() => {
    stop();
    content.remove();
    vi.useRealTimers();
  });

  it('holds nothing without a press, or for one elsewhere, on text or of another button', () => {
    const elsewhere = add(document.body, 0, 'button');
    pointer('pointerdown', {}, elsewhere);
    pointer('pointerdown', {}, add(content, 50, 'p'));
    pointer('pointerdown', { button: 2 });
    expect(hold.drift()).toBeNull();
    expect(hold.holding()).toBe(false);
    elsewhere.remove();
  });

  it('takes a press on what a control draws as one on the control', () => {
    pointer('pointerdown', {}, add(button, 104, 'span'));
    tops.set(button, 110);
    expect(hold.drift()).toBe(10);
  });

  it('says how far the pressed control moved, until it is gone', () => {
    pointer('pointerdown');
    tops.set(button, 130);
    expect(hold.drift()).toBe(30);
    button.remove();
    expect(hold.drift()).toBeNull();
  });

  it.each([
    ["a log row's number", 'button'],
    ['a log cell', 'gridcell'],
  ])('takes a press on %s, which a drag selects from', (_, role) => {
    const el = add(content, 100);
    el.setAttribute('role', role);
    pointer('pointerdown', {}, el);
    expect(hold.holding()).toBe(true);
  });

  it.each([
    ['the wheel', () => new Event('wheel')],
    ['a key that scrolls', () => new KeyboardEvent('keydown', { key: 'PageUp' })],
  ])('leaves the scroll to a reader who turns to %s, until the release', (_, input) => {
    pointer('pointerdown');
    tops.set(button, 130);
    window.dispatchEvent(input());
    expect(hold.drift()).toBe(0);
    expect(hold.holding()).toBe(false);
    pointer('pointerup');
    vi.advanceTimersToNextFrame();
    expect(onRelease).toHaveBeenCalledTimes(1);
    pointer('pointerdown');
    expect(hold.holding()).toBe(true);
  });

  it('holds through a key that scrolls nothing', () => {
    pointer('pointerdown');
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Shift' }));
    expect(hold.holding()).toBe(true);
  });

  it('says nothing of a release the reader scrolls right after', () => {
    pointer('pointerdown');
    hold.drift();
    pointer('pointerup');
    window.dispatchEvent(new Event('wheel'));
    expect(hold.holding()).toBe(false);
    vi.advanceTimersToNextFrame();
    expect(onRelease).not.toHaveBeenCalled();
  });

  it('takes a finger the engine pans with as the reader scrolling, not a release', () => {
    pointer('pointerdown', { pointerType: 'touch' });
    hold.drift();
    pointer('pointercancel', { pointerType: 'touch' });
    expect(hold.holding()).toBe(false);
    vi.advanceTimersToNextFrame();
    expect(onRelease).not.toHaveBeenCalled();
  });

  it('holds on for the finger still down when the engine pans with another', () => {
    pointer('pointerdown', { pointerType: 'touch' });
    pointer('pointerdown', { pointerType: 'touch', pointerId: 2 });
    pointer('pointercancel', { pointerType: 'touch', pointerId: 2 });
    expect(hold.holding()).toBe(true);
  });

  it('holds a scroller, not the button pressed in it', () => {
    const lines = add(content, 200);
    lines.style.overflowY = 'auto';
    const line = add(lines, 240, 'button');
    pointer('pointerdown', {}, line);
    tops.set(line, 216);
    expect(hold.drift()).toBe(0);
  });

  it.each([
    ['its pointerup', () => pointer('pointerup')],
    ['its pointercancel', () => pointer('pointercancel', { pointerType: 'mouse' })],
    ['a move with no button down, its release lost', () => pointer('pointermove', { buttons: 0 })],
    ['the window losing focus', () => window.dispatchEvent(new Event('blur'))],
  ])('ends a press with %s, and says so a frame later', (_, release) => {
    pointer('pointerdown');
    hold.drift();
    pointer('pointermove');
    expect(hold.drift()).toBe(0);
    release();
    expect(hold.drift()).toBeNull();
    expect(hold.holding()).toBe(true);
    expect(onRelease).not.toHaveBeenCalled();
    vi.advanceTimersToNextFrame();
    expect(hold.holding()).toBe(false);
    expect(onRelease).toHaveBeenCalledTimes(1);
  });

  it('holds a press made in the frame after a release, and follows on its own', () => {
    pointer('pointerdown');
    hold.drift();
    window.dispatchEvent(new Event('wheel'));
    pointer('pointerup');
    pointer('pointerdown');
    vi.advanceTimersToNextFrame();
    expect(onRelease).not.toHaveBeenCalled();
    tops.set(button, 130);
    expect(hold.drift()).toBe(30);
    pointer('pointerup');
    vi.advanceTimersToNextFrame();
    expect(onRelease).toHaveBeenCalledTimes(1);
  });

  it('holds until the last finger lifts', () => {
    pointer('pointerdown');
    pointer('pointerdown', { pointerId: 2 });
    hold.drift();
    pointer('pointerup', { pointerId: 2 });
    expect(hold.drift()).toBe(0);
    pointer('pointerup');
    vi.advanceTimersToNextFrame();
    expect(onRelease).toHaveBeenCalledTimes(1);
  });

  it('takes the window losing focus with nothing pressed as nothing', () => {
    window.dispatchEvent(new Event('blur'));
    expect(hold.holding()).toBe(false);
  });

  it('says nothing of a press nothing moved under, or once stopped', () => {
    pointer('pointerdown');
    pointer('pointerup');
    vi.advanceTimersToNextFrame();
    pointer('pointerdown');
    hold.drift();
    pointer('pointerup');
    stop();
    vi.advanceTimersToNextFrame();
    expect(onRelease).not.toHaveBeenCalled();
  });
});
