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

import { useState } from 'react';
import type { PointerEvent } from 'react';

// The button drawn under the cover at a pointer's place, if any.
function buttonUnder(ev: PointerEvent<HTMLElement>): HTMLButtonElement | null {
  const lines = ev.currentTarget.parentElement!;
  for (const el of document.elementsFromPoint(ev.clientX, ev.clientY)) {
    const button = lines.contains(el) ? el.closest('button') : null;
    if (button) return button;
  }
  return null;
}

/**
 * Lies over the lines while the viewer leaves the wheel to what is around it. It sits beside
 * the scroller, so neither a wheel nor a press on it reaches the core: entering the viewer this
 * way leaves the tail following. The cover holds a primary press until its release, though the
 * press may have turned `covering` off. A press on a button it covers (*Try again*, *Keep
 * looking*) is handed to the button; any other focuses the scroller, so its keys work at once.
 */
export function LinesCover({ covering, scroller }: { covering: boolean; scroller: HTMLElement | null }) {
  // The press being held, by its own pointer: another finger's release is not its end.
  const [pressed, setPressed] = useState<{ button: HTMLButtonElement | null; pointerId: number } | null>(null);
  if (!covering && pressed === null) return null;
  return (
    <div
      aria-hidden
      data-testid="log-lines-cover"
      // Held still in the transcript as the button under it would be (`transcript-scroll.ts`).
      data-pressable
      className="absolute inset-0 z-40"
      // In the capture phase, as the box around it reads a press: React would draw the box's
      // change, and take the cover away, before the bubble phase.
      onPointerDownCapture={(ev) => {
        if (ev.button !== 0 || pressed !== null) return;
        // The release comes here wherever the pointer goes.
        ev.currentTarget.setPointerCapture(ev.pointerId);
        setPressed({ button: buttonUnder(ev), pointerId: ev.pointerId });
      }}
      onPointerUp={(ev) => {
        if (ev.pointerId !== pressed?.pointerId) return;
        // Focused on the release, since the press's own default moves focus off the cover.
        if (pressed.button === null) scroller?.focus({ preventScroll: true });
        else if (buttonUnder(ev) === pressed.button) pressed.button.click();
      }}
      onLostPointerCapture={(ev) => {
        if (ev.pointerId === pressed?.pointerId) setPressed(null);
      }}
    />
  );
}
