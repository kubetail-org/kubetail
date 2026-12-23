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

// Keeps the transcript still when a log card changes height as it changes what it draws. The
// card says by how much it grew; the transcript, which owns the scroll, moves it.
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
