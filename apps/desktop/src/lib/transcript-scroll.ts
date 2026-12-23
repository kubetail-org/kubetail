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

// Keeps the reader's place in the transcript when a log card changes height as it changes what
// it draws, and when the footer does. The transcript, which owns the scroll, moves it.
import { createContext, useContext, useEffect, useLayoutEffect, useRef } from 'react';
import type { RefObject } from 'react';

/** Told in a layout effect that `card` grew by `grewBy` pixels in this commit. */
export type CardResized = (card: HTMLElement, grewBy: number) => void;

/** Outside a transcript, as in a card's own test, nothing scrolls. */
export const CardResizedContext = createContext<CardResized>(() => {});

/**
 * The ref of a card that reports its growth whenever `kind`, what it draws, changes. A resize
 * with no such change, as when the column narrows and the text wraps, is not reported, and its
 * height is the one the next change counts from.
 */
export function useCardResize(kind: string): RefObject<HTMLDivElement | null> {
  const card = useRef<HTMLDivElement>(null);
  const height = useRef<number | null>(null);
  const onCardResized = useContext(CardResizedContext);

  // Before paint, so the reader never sees the transcript move.
  useLayoutEffect(() => {
    const el = card.current!;
    const last = height.current;
    height.current = el.offsetHeight;
    if (last !== null && last !== height.current) onCardResized(el, height.current - last);
  }, [kind, onCardResized]);

  useEffect(() => {
    const el = card.current!;
    const observer = new ResizeObserver(() => {
      height.current = el.offsetHeight;
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  return card;
}

/** Where the reader is: the scroll's top, and whether that is the end, which is followed. */
export type ReadingPlace = { top: number; following: boolean };

/**
 * The scroll top that holds the reader's place through a card's resize. At the end it stays at
 * the end. Else a card that starts above the view is held by its bottom edge, so what is read
 * under it stays put, and one that starts in or below the view moves nothing.
 *
 * `place` is from before the commit: a shorter transcript clamps `scrollTop`, and some engines
 * correct it themselves. The answer is a whole top, not a step, so neither counts twice.
 */
export function heldTop(scroller: HTMLElement, place: ReadingPlace, card: HTMLElement, grewBy: number): number {
  if (place.following) return scroller.scrollHeight;
  const cardTop = card.getBoundingClientRect().top - scroller.getBoundingClientRect().top + scroller.scrollTop;
  return cardTop < place.top ? place.top + grewBy : place.top;
}

// What a click can be lost on, and the log rows and cells a drag selects from. A press on
// anything else, as to select text, is not held.
const PRESSABLE = 'button, a, summary, input, textarea, [role=button], [role=gridcell], [data-pressable]';

const SCROLL_KEYS = new Set(['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' ']);

// What holds still for a press on `control`: itself, or the outermost scroller around it inside
// `content`, whose own lines move under the pointer without the transcript.
function heldBy(control: Element, content: Element): Element {
  let held = control;
  for (let el = control; el !== content; el = el.parentElement!) {
    if (/auto|scroll/.test(getComputedStyle(el).overflowY)) held = el;
  }
  return held;
}

const topOf = (el: Element) => el.getBoundingClientRect().top;

/**
 * Keeps the control the user is pressing in the transcript under the pointer while the
 * transcript changes around it, or the release would land elsewhere and its click be lost.
 * Growth above the control and growth below it need different scrolls, so it is measured.
 */
export function createPressHold() {
  // Each pointer that is down on a control, and where the control was on screen.
  const presses = new Map<number, { held: Element; top: number }>();
  let asked = false;
  // The reader has turned to scrolling mid-press: until the release, no scroll but theirs.
  let yielded = false;
  let frame: number | null = null;

  const cancelFrame = () => {
    if (frame !== null) cancelAnimationFrame(frame);
    frame = null;
  };

  const reset = () => {
    presses.clear();
    cancelFrame();
    asked = false;
    yielded = false;
  };

  // A wheel or a scrolling key. Mid-press the hold lets go until the release, and the scroll
  // event, if the input scrolls anything, says where the reader went. In the frame after a
  // release, `onRelease` is dropped.
  const yieldToReader = () => {
    if (presses.size > 0) yielded = true;
    else reset();
  };

  return {
    /**
     * Whether a press is held, up to the frame after its release. Meanwhile a scroll event is a
     * hold's own scroll or the engine's, never the reader's, whose input makes this false.
     */
    holding: () => !yielded && (presses.size > 0 || frame !== null),
    /**
     * How far the pressed control has moved, to scroll by; null while none is pressed, and 0 once
     * the reader scrolls.
     */
    drift(): number | null {
      const [press] = presses.values();
      if (!press?.held.isConnected) return null;
      asked = true;
      return yielded ? 0 : topOf(press.held) - press.top;
    },
    /** Watches presses in `content`. `onRelease` runs after the last ends, if any drift was asked for. */
    watch(content: Element, onRelease: () => void): () => void {
      // The click follows the release in the same task, and a pending scroll event comes before
      // the frame's callbacks.
      const settle = () => {
        cancelFrame();
        frame = requestAnimationFrame(() => {
          frame = null;
          const moved = asked;
          reset();
          if (moved) onRelease();
        });
      };
      const end = (ev: PointerEvent) => {
        if (presses.delete(ev.pointerId) && presses.size === 0) settle();
      };
      const listeners = new AbortController();
      const options = { capture: true, passive: true, signal: listeners.signal };
      window.addEventListener(
        'pointerdown',
        (ev) => {
          const control = (ev.target as Element).closest(PRESSABLE);
          if (ev.button !== 0 || !control || !content.contains(control)) return;
          // A press in the frame after a release takes the hold over, and its own release follows.
          cancelFrame();
          if (presses.size === 0) yielded = false;
          const held = heldBy(control, content);
          presses.set(ev.pointerId, { held, top: topOf(held) });
        },
        options,
      );
      window.addEventListener('pointerup', end, options);
      window.addEventListener(
        'pointercancel',
        (ev) => {
          // The engine takes a finger or a pen over to pan with: the reader scrolls, and has not released.
          if (ev.pointerType === 'mouse') end(ev);
          else if (presses.delete(ev.pointerId) && presses.size === 0) reset();
        },
        options,
      );
      // An engine can drop the pointerup after a native drag or a release outside the window.
      window.addEventListener('pointermove', (ev) => ev.buttons === 0 && end(ev), options);
      window.addEventListener(
        'blur',
        () => {
          if (presses.size === 0) return;
          presses.clear();
          settle();
        },
        { signal: listeners.signal },
      );
      window.addEventListener('wheel', yieldToReader, options);
      window.addEventListener('keydown', (ev) => SCROLL_KEYS.has(ev.key) && yieldToReader(), options);
      return () => {
        listeners.abort();
        reset();
      };
    },
  };
}
