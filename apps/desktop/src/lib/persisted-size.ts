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

// A pane's width or height, clamped and remembered. Windows share one localStorage but
// never sync live — resizing one leaves the others untouched; a new window opens at the
// last-saved size.
import { useCallback, useState } from 'react';

import { storageKey } from '@/lib/storage-key';

export type SizeBounds = { min: number; max: number; initial: number };

export function usePersistedSize(name: string, { min, max, initial }: SizeBounds): [number, (px: number) => void] {
  const key = storageKey(name);
  const clamp = useCallback((px: number) => Math.min(max, Math.max(min, px)), [min, max]);

  // Storage can be unavailable or refuse a write; the pane then keeps its size for the
  // session alone.
  const read = useCallback(() => {
    let stored = 0;
    try {
      stored = Number(localStorage.getItem(key));
    } catch {
      // The default below.
    }
    // `Number` reads `Infinity`, which no clamp to an unbounded maximum would catch.
    return Number.isFinite(stored) && stored > 0 ? clamp(stored) : initial;
  }, [clamp, initial, key]);

  // The key travels with the state, so a caller that switches names (a pane whose
  // width is kept per mode) reads the new one's width instead of carrying the old
  // one's across.
  const [state, setState] = useState(() => ({ key, size: read() }));
  if (state.key !== key) setState({ key, size: read() });

  const set = useCallback(
    (px: number) => {
      const next = clamp(px);
      setState({ key, size: next });
      try {
        localStorage.setItem(key, String(next));
      } catch {
        // Kept for the session alone.
      }
    },
    [clamp, key],
  );

  return [state.size, set];
}
