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

// The log viewer's columns: which there are, their order and which are on, and the colour of a
// container's dot. The user's order and picks are chrome, kept in localStorage like the
// sidebars' widths.
import { useCallback, useState } from 'react';

import { storageKey } from '@/lib/storage-key';

export const COLUMNS = [
  'Timestamp',
  'Dot',
  'Pod',
  'Container',
  'Node',
  'Region',
  'Zone',
  'OS',
  'Arch',
  'Message',
] as const;

export type Column = (typeof COLUMNS)[number];

/** A column the user can move and hide: every one but the message, which is always on and last. */
export type PickableColumn = Exclude<Column, 'Message'>;

export const PICKABLE_COLUMNS = COLUMNS.filter((col): col is PickableColumn => col !== 'Message');

export type ColumnChoices = {
  /** Every pickable column, each once, in the user's order. */
  order: readonly PickableColumn[];
  /** In any order: `order` places them. */
  shown: readonly PickableColumn[];
};

export const DEFAULT_CHOICES: ColumnChoices = { order: PICKABLE_COLUMNS, shown: ['Timestamp', 'Dot'] };

export const DEFAULT_COLUMNS: Column[] = ['Timestamp', 'Dot', 'Message'];

const isPickable = (name: unknown): name is PickableColumn => PICKABLE_COLUMNS.includes(name as PickableColumn);

/** The known pickable names of a stored list, each once, in its order. */
const pickableOf = (names: unknown): PickableColumn[] | null =>
  Array.isArray(names) ? [...new Set(names.filter(isPickable))] : null;

/**
 * The choices from what localStorage holds. A column the order leaves out goes after the others,
 * in column order. A bare list, an earlier build's format, names the shown columns in their
 * order; the rest follow, hidden.
 */
export function readColumns(stored: string | null): ColumnChoices {
  if (stored === null) return DEFAULT_CHOICES;
  let value: unknown;
  try {
    value = JSON.parse(stored);
  } catch {
    return DEFAULT_CHOICES;
  }
  if (Array.isArray(value)) value = { order: value, shown: value };
  if (typeof value !== 'object' || value === null) return DEFAULT_CHOICES;
  const { order, shown } = value as { order?: unknown; shown?: unknown };
  const ordered = pickableOf(order);
  const picked = pickableOf(shown);
  if (!ordered || !picked) return DEFAULT_CHOICES;
  return { order: [...ordered, ...PICKABLE_COLUMNS.filter((col) => !ordered.includes(col))], shown: picked };
}

export function writeColumns(choices: ColumnChoices): string {
  return JSON.stringify(choices);
}

/** The columns drawn: the shown ones in the user's order, then the message. */
export function visibleColumns({ order, shown }: ColumnChoices): Column[] {
  return [...order.filter((col) => shown.includes(col)), 'Message'];
}

const KEY = storageKey('log-viewer-columns');

/** The column choices and their setter. Storage can refuse either way; the choices then live in state alone. */
export function useLogViewerColumns(): [ColumnChoices, (choices: ColumnChoices) => void] {
  const [choices, setState] = useState(() => {
    try {
      return readColumns(localStorage.getItem(KEY));
    } catch {
      return DEFAULT_CHOICES;
    }
  });
  const set = useCallback((next: ColumnChoices) => {
    setState(next);
    try {
      localStorage.setItem(KEY, writeColumns(next));
    } catch {
      // Kept for this mount alone.
    }
  }, []);
  return [choices, set];
}

export const DOT_PALETTE = [
  '#3B6EDC',
  '#2F9E5F',
  '#D14343',
  '#D38B2A',
  '#8456D8',
  '#2C9CB3',
  '#7A6BD1',
  '#D14D8A',
  '#7FA83A',
  '#E06C3A',
  '#2F9A8A',
  '#5C63D6',
  '#A46A3D',
  '#C24A77',
  '#6B8F3A',
  '#4B4FCF',
  '#9A4EB3',
  '#BFA23A',
  '#4A84C8',
  '#247A8A',
];

/**
 * A container's colour, the same in every view and window with nothing stored. `/` can be in
 * none of the three names, so two containers never hash the same string.
 */
export function dotColor(namespace: string, pod: string, container: string): string {
  // FNV-1a, 32-bit.
  let hash = 0x811c9dc5;
  const text = `${namespace}/${pod}/${container}`;
  for (let i = 0; i < text.length; i += 1) {
    hash ^= text.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193);
  }
  return DOT_PALETTE[(hash >>> 0) % DOT_PALETTE.length];
}
