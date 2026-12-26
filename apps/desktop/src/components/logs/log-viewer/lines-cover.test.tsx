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

import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { LinesCover } from './lines-cover';

const onRetry = vi.fn();
const capture = vi.fn();
// What jsdom, which lays nothing out, would find at the pointer.
let under: () => Element[] = () => [];

const draw = (covering: boolean) => (
  <>
    <button type="button">Elsewhere</button>
    <div>
      <div data-testid="scroller" tabIndex={-1}>
        <p>a line</p>
      </div>
      <button type="button" onClick={onRetry}>
        <span>Try again</span>
      </button>
      <LinesCover covering={covering} scroller={document.querySelector<HTMLElement>('[data-testid="scroller"]')} />
    </div>
  </>
);
const cover = () => screen.queryByTestId('log-lines-cover');
const label = () => screen.getByText('Try again');

beforeEach(() => {
  onRetry.mockReset();
  capture.mockReset();
  document.elementsFromPoint = () => under();
  HTMLElement.prototype.setPointerCapture = capture;
});
afterEach(() => {
  Reflect.deleteProperty(document, 'elementsFromPoint');
  Reflect.deleteProperty(HTMLElement.prototype, 'setPointerCapture');
});

describe('LinesCover', () => {
  it('hands a press to the button under it on release, though the press ends the covering', () => {
    const { rerender } = render(draw(true));
    under = () => [cover()!, label()];
    fireEvent.pointerDown(cover()!, { pointerId: 1 });
    expect(capture).toHaveBeenCalledWith(1);
    rerender(draw(false));
    expect(onRetry).not.toHaveBeenCalled();
    fireEvent.pointerUp(cover()!, { pointerId: 1 });
    expect(onRetry).toHaveBeenCalledTimes(1);
    fireEvent.lostPointerCapture(cover()!, { pointerId: 1 });
    expect(cover()).not.toBeInTheDocument();
  });

  it('keeps a press through another finger that comes and goes', () => {
    render(draw(true));
    under = () => [cover()!, label()];
    fireEvent.pointerDown(cover()!, { pointerId: 1 });
    fireEvent.pointerDown(cover()!, { pointerId: 2 });
    fireEvent.pointerUp(cover()!, { pointerId: 2 });
    fireEvent.lostPointerCapture(cover()!, { pointerId: 2 });
    expect(onRetry).not.toHaveBeenCalled();
    fireEvent.pointerUp(cover()!, { pointerId: 1 });
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('presses nothing once the pointer leaves the button', () => {
    render(draw(true));
    under = () => [cover()!, label()];
    fireEvent.pointerDown(cover()!);
    under = () => [cover()!, screen.getByText('a line')];
    fireEvent.pointerUp(cover()!);
    expect(onRetry).not.toHaveBeenCalled();
  });

  it('focuses the scroller on the release of a press over no button of the lines', () => {
    const { rerender } = render(draw(true));
    // Drawn again, so the cover is handed the scroller drawn the first time.
    rerender(draw(true));
    under = () => [cover()!, screen.getByText('Elsewhere')];
    fireEvent.pointerDown(cover()!, { pointerId: 1 });
    expect(capture).toHaveBeenCalledWith(1);
    rerender(draw(false));
    expect(document.activeElement).toBe(document.body);
    fireEvent.pointerUp(cover()!, { pointerId: 1 });
    expect(document.activeElement).toBe(screen.getByTestId('scroller'));
    expect(onRetry).not.toHaveBeenCalled();
    fireEvent.lostPointerCapture(cover()!, { pointerId: 1 });
    expect(cover()).not.toBeInTheDocument();
  });

  it('focuses nothing on the release of a press handed to a button', () => {
    render(draw(true));
    under = () => [cover()!, label()];
    fireEvent.pointerDown(cover()!);
    fireEvent.pointerUp(cover()!);
    expect(document.activeElement).toBe(document.body);
  });

  it('goes at once on a press with another mouse button', () => {
    const { rerender } = render(draw(true));
    fireEvent.pointerDown(cover()!, { button: 2 });
    expect(capture).not.toHaveBeenCalled();
    rerender(draw(false));
    expect(cover()).not.toBeInTheDocument();
  });

  it('ignores the release of a pointer it does not hold', () => {
    render(draw(true));
    fireEvent.pointerUp(cover()!, { pointerId: 7 });
    expect(document.activeElement).toBe(document.body);
  });
});
