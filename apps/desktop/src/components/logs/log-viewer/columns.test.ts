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

import { act, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  COLUMNS,
  DEFAULT_CHOICES,
  DEFAULT_COLUMNS,
  DOT_PALETTE,
  PICKABLE_COLUMNS,
  dotColor,
  readColumns,
  useLogViewerColumns,
  visibleColumns,
  writeColumns,
} from './columns';

afterEach(() => {
  localStorage.clear();
  vi.restoreAllMocks();
});

describe('the columns', () => {
  it('are in kubetail’s order, the message last', () => {
    expect(COLUMNS).toEqual([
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
    ]);
  });

  it('default to the time, the dot and the message', () => {
    expect(DEFAULT_COLUMNS).toEqual(['Timestamp', 'Dot', 'Message']);
    expect(visibleColumns(DEFAULT_CHOICES)).toEqual(DEFAULT_COLUMNS);
  });

  it('can all be picked but the message', () => {
    expect(PICKABLE_COLUMNS).toEqual(COLUMNS.filter((col) => col !== 'Message'));
  });
});

// Every pickable column but these, in column order.
const restOf = (...cols: string[]) => PICKABLE_COLUMNS.filter((col) => !cols.includes(col));

describe('readColumns', () => {
  it('reads nothing stored as the default', () => {
    expect(readColumns(null)).toEqual(DEFAULT_CHOICES);
  });

  it('reads a value that does not parse, or is not a list or an object, as the default', () => {
    expect(readColumns('{oops')).toEqual(DEFAULT_CHOICES);
    expect(readColumns('"Pod"')).toEqual(DEFAULT_CHOICES);
    expect(readColumns('null')).toEqual(DEFAULT_CHOICES);
  });

  it('reads an object missing either part as the default', () => {
    expect(readColumns('{"order":["Pod"]}')).toEqual(DEFAULT_CHOICES);
    expect(readColumns('{"shown":["Pod"],"order":"Pod"}')).toEqual(DEFAULT_CHOICES);
  });

  it('round-trips what writeColumns stores', () => {
    const choices = { order: ['Pod', ...restOf('Pod')], shown: ['Node', 'Pod'] } as const;
    expect(readColumns(writeColumns(choices))).toEqual(choices);
  });

  it('drops a name it does not know, the message, and a repeat', () => {
    expect(readColumns('{"order":["Node","Message","Namespace",3,"Node"],"shown":["Pod","Message","Pod"]}')).toEqual({
      order: ['Node', ...restOf('Node')],
      shown: ['Pod'],
    });
  });

  it('puts a column the order leaves out after the others, in column order', () => {
    expect(readColumns('{"order":["Zone","Pod"],"shown":[]}').order).toEqual(['Zone', 'Pod', ...restOf('Zone', 'Pod')]);
  });

  it('reads a bare list, as kept before hidden columns had places, as those shown in its order, the rest hidden', () => {
    expect(readColumns('["Node","Message","Timestamp"]')).toEqual({
      order: ['Node', 'Timestamp', ...restOf('Node', 'Timestamp')],
      shown: ['Node', 'Timestamp'],
    });
  });
});

describe('visibleColumns', () => {
  it('draws the shown columns in the order, then the message', () => {
    expect(
      visibleColumns({
        order: ['Pod', 'Zone', 'Timestamp', ...restOf('Pod', 'Zone', 'Timestamp')],
        shown: ['Timestamp', 'Pod'],
      }),
    ).toEqual(['Pod', 'Timestamp', 'Message']);
  });
});

describe('dotColor', () => {
  it('is stable for one container and always a palette colour', () => {
    const a = dotColor('prod', 'webapp-7f9c', 'app');
    expect(dotColor('prod', 'webapp-7f9c', 'app')).toBe(a);
    expect(DOT_PALETTE).toContain(a);
  });

  it('spreads containers over the palette', () => {
    const colors = new Set(Array.from({ length: 200 }, (_, i) => dotColor('prod', `pod-${i}`, 'app')));
    expect(colors.size).toBeGreaterThan(DOT_PALETTE.length / 2);
  });
});

describe('useLogViewerColumns', () => {
  it('opens with what the last window left, and keeps what the user picks', () => {
    localStorage.setItem('kubetail:log-viewer-columns', '["Pod"]');
    const { result } = renderHook(() => useLogViewerColumns());
    expect(result.current[0]).toEqual({ order: ['Pod', ...restOf('Pod')], shown: ['Pod'] });

    const next = { order: ['Node', ...restOf('Node')], shown: ['Node'] } as const;
    act(() => result.current[1](next));
    expect(result.current[0]).toEqual(next);
    expect(JSON.parse(localStorage.getItem('kubetail:log-viewer-columns')!)).toEqual(next);
  });

  it('opens with the default, and still changes, when storage refuses', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied');
    });
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('denied');
    });
    const { result } = renderHook(() => useLogViewerColumns());
    expect(result.current[0]).toEqual(DEFAULT_CHOICES);
    const next = { order: PICKABLE_COLUMNS, shown: ['Pod'] } as const;
    act(() => result.current[1](next));
    expect(result.current[0]).toEqual(next);
  });
});
