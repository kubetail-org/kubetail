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

import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { expectProseText } from '@/test-utils';

// The seam: the stored record, which a test sets, and its save, which a test
// answers.
type Stored = { text: string | undefined; loadFailed: boolean; clusterIDs: (string | null)[] };
const { stored, saveMock } = vi.hoisted(() => ({
  stored: { text: '', loadFailed: false, clusterIDs: [] } as Stored,
  saveMock: vi.fn<(text: string) => Promise<string | null>>(),
}));
vi.mock('@/lib/custom-instructions', () => ({
  useCustomInstructions: (clusterID: string | null) => {
    stored.clusterIDs.push(clusterID);
    return { text: stored.text, loadFailed: stored.loadFailed, save: saveMock };
  },
}));

const { CustomInstructions, SAVED_SHOWN_MS } = await import('./custom-instructions');

const box = () => screen.getByRole('textbox', { name: 'Custom instructions' });
// Hidden by opacity, so it is in the tree throughout.
const saved = () => screen.getByText('Saved');
const type = (text: string) => fireEvent.change(box(), { target: { value: text } });
// A blur's save answers on a microtask, so the act awaits it.
const leave = async () => {
  await act(async () => {
    fireEvent.blur(box());
  });
};
const advance = (ms: number) => {
  act(() => {
    vi.advanceTimersByTime(ms);
  });
};

describe('CustomInstructions', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    stored.text = '';
    stored.loadFailed = false;
    stored.clusterIDs = [];
    saveMock.mockReset();
    saveMock.mockResolvedValue(null);
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('keeps spellcheck but no other suggestions', () => {
    render(<CustomInstructions clusterID={null} />);
    expectProseText(box());
  });

  it('describes itself for one cluster unless told otherwise', () => {
    const { rerender } = render(<CustomInstructions clusterID="prod" />);
    expect(screen.getByText('How Kubetail should behave on this cluster.')).toBeInTheDocument();
    rerender(<CustomInstructions clusterID={null} description="Given to every chat." />);
    expect(screen.getByText('Given to every chat.')).toBeInTheDocument();
  });

  it("reads its scope's stored instructions", () => {
    stored.text = 'Keep answers brief.';
    render(<CustomInstructions clusterID="prod" />);
    expect(stored.clusterIDs).toContain('prod');
    expect(box()).toHaveValue('Keep answers brief.');
    expect(box()).not.toHaveAttribute('readonly');
  });

  it('opens empty, with its placeholder and "Saved" hidden', () => {
    render(<CustomInstructions clusterID={null} />);
    expect(box()).toHaveValue('');
    expect(box()).toHaveAttribute('placeholder', 'e.g. keep explanations brief and to the point');
    expect(saved()).toHaveAttribute('aria-hidden', 'true');
    expect(saved()).toHaveClass('opacity-0');
  });

  it('is read-only and saves nothing until the stored text arrives', async () => {
    stored.text = undefined;
    const { rerender } = render(<CustomInstructions clusterID={null} />);
    expect(box()).toHaveAttribute('readonly');
    await leave();
    expect(saveMock).not.toHaveBeenCalled();

    stored.text = 'Keep answers brief.';
    rerender(<CustomInstructions clusterID={null} />);
    expect(box()).toHaveValue('Keep answers brief.');
    expect(box()).not.toHaveAttribute('readonly');
  });

  it('says so when the stored text cannot be read', () => {
    stored.text = undefined;
    stored.loadFailed = true;
    render(<CustomInstructions clusterID={null} />);
    expect(screen.getByRole('alert')).toHaveTextContent('The instructions could not be read.');
  });

  it('never saves while typing, however long the pause', () => {
    render(<CustomInstructions clusterID={null} />);
    type('Always use traefik.');
    expect(box()).toHaveValue('Always use traefik.');
    advance(60_000);
    expect(saveMock).not.toHaveBeenCalled();
    expect(saved()).toHaveAttribute('aria-hidden', 'true');
  });

  it('shows "Saved" only once the save succeeds, then hides it', async () => {
    let answer!: (refusal: string | null) => void;
    saveMock.mockImplementation(
      () =>
        new Promise((resolve) => {
          answer = resolve;
        }),
    );
    render(<CustomInstructions clusterID="prod" />);
    type('Always use traefik.');
    await leave();
    expect(saveMock).toHaveBeenCalledWith('Always use traefik.');
    expect(saved()).toHaveAttribute('aria-hidden', 'true');
    expect(box()).toHaveAttribute('readonly');

    await act(async () => answer(null));
    expect(saved()).toHaveAttribute('aria-hidden', 'false');
    expect(saved()).not.toHaveClass('opacity-0');
    expect(screen.getByRole('status')).toBe(saved());
    expect(box()).not.toHaveAttribute('readonly');

    advance(SAVED_SHOWN_MS);
    expect(saved()).toHaveAttribute('aria-hidden', 'true');
  });

  it('shows why a save failed, never "Saved", and saves again on the next blur', async () => {
    saveMock.mockResolvedValueOnce('This looks like a credential. Custom instructions never keep one.');
    render(<CustomInstructions clusterID={null} />);
    type('token sk-ant-0123456789abcdefghij');
    await leave();
    expect(saved()).toHaveAttribute('aria-hidden', 'true');
    expect(screen.getByRole('alert')).toHaveTextContent(
      'This looks like a credential. Custom instructions never keep one.',
    );
    expect(box()).toHaveAttribute('aria-invalid', 'true');
    expect(box()).toHaveValue('token sk-ant-0123456789abcdefghij');

    await leave();
    expect(saveMock).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(saved()).toHaveAttribute('aria-hidden', 'false');
  });

  it('clears the error when typing resumes', async () => {
    saveMock.mockResolvedValueOnce('These instructions are too long. Shorten them.');
    render(<CustomInstructions clusterID={null} />);
    type('long');
    await leave();
    type('short');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('saves on Cmd+Enter or Ctrl+Enter, keeping the text', async () => {
    render(<CustomInstructions clusterID={null} />);
    type('Always use traefik.');
    await act(async () => {
      fireEvent.keyDown(box(), { key: 'Enter', metaKey: true });
    });
    expect(saveMock).toHaveBeenLastCalledWith('Always use traefik.');
    expect(saved()).toHaveAttribute('aria-hidden', 'false');
    expect(box()).toHaveValue('Always use traefik.');

    type('Always use nginx.');
    await act(async () => {
      fireEvent.keyDown(box(), { key: 'Enter', ctrlKey: true });
    });
    expect(saveMock).toHaveBeenLastCalledWith('Always use nginx.');
    expect(saved()).toHaveAttribute('aria-hidden', 'false');
  });

  it('does not save on a bare Enter or while an IME composes', () => {
    render(<CustomInstructions clusterID={null} />);
    type('Always use traefik.');
    fireEvent.keyDown(box(), { key: 'Enter' });
    fireEvent.keyDown(box(), { key: 'Enter', metaKey: true, isComposing: true });
    expect(saveMock).not.toHaveBeenCalled();
  });

  it('does not save when the text is unchanged since the last save', async () => {
    render(<CustomInstructions clusterID={null} />);
    await leave();
    expect(saveMock).not.toHaveBeenCalled();

    type('Always use traefik.');
    await leave();
    advance(SAVED_SHOWN_MS);
    await leave();
    expect(saveMock).toHaveBeenCalledTimes(1);
    expect(saved()).toHaveAttribute('aria-hidden', 'true');
  });

  it('keeps its saved text while the stored answer is stale, and takes a newer one', async () => {
    stored.text = 'old';
    const { rerender } = render(<CustomInstructions clusterID={null} />);
    type('new');
    await leave();
    rerender(<CustomInstructions clusterID={null} />);
    expect(box()).toHaveValue('new');

    stored.text = 'from another window';
    rerender(<CustomInstructions clusterID={null} />);
    expect(box()).toHaveValue('from another window');
  });

  it('never overwrites an unsaved draft with a newer stored value', () => {
    const { rerender } = render(<CustomInstructions clusterID={null} />);
    type('draft');
    stored.text = 'from another window';
    rerender(<CustomInstructions clusterID={null} />);
    expect(box()).toHaveValue('draft');
  });

  // A clear empties the stored text under a draft whose save was refused.
  it('saves a draft that matches the old stored value once a newer one lands', async () => {
    stored.text = 'Keep answers brief.';
    saveMock.mockResolvedValueOnce('The sidecar refused.');
    const { rerender } = render(<CustomInstructions clusterID={null} />);
    type('draft');
    await leave();
    expect(box()).toHaveValue('draft');

    stored.text = '';
    rerender(<CustomInstructions clusterID={null} />);
    expect(box()).toHaveValue('draft');
    type('Keep answers brief.');
    await leave();
    expect(saveMock).toHaveBeenLastCalledWith('Keep answers brief.');
  });

  it('hides "Saved" when typing resumes', async () => {
    render(<CustomInstructions clusterID={null} />);
    type('Always');
    await leave();
    type('Always use traefik.');
    expect(saved()).toHaveAttribute('aria-hidden', 'true');
    // The hide timer from the last save is gone, not left to fire later.
    expect(vi.getTimerCount()).toBe(0);
  });

  it('drops its timer when it unmounts', async () => {
    const { unmount } = render(<CustomInstructions clusterID={null} />);
    type('Always use traefik.');
    await leave();
    unmount();
    expect(vi.getTimerCount()).toBe(0);
  });
});
