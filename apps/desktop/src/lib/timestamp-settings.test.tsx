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
import { type ReactNode, useReducer, useState } from 'react';
import { CombinedError } from 'urql';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';
import { DEFAULT_TIMESTAMP_STYLE } from '@/lib/timestamp-format';
import type { TimestampChoices } from '@/lib/timestamp-settings';

// Stand in for useFoldedSubscription: one watch, its frames folded through its reducer.
type Fold = { reduce: (prev: unknown, frames: unknown[]) => unknown; acc: unknown; redraw: () => void };
const { fold, sends, system } = vi.hoisted(() => ({
  fold: { current: null as Fold | null },
  sends: new Map<string, ReturnType<typeof vi.fn>>(),
  system: { zone: 'Europe/Istanbul' },
}));
type Doc = { definitions: { name?: { value: string } }[] };
const operationName = (query: Doc) => query.definitions[0].name!.value;
vi.mock('@/lib/graphql/use-folded-subscription', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/graphql/use-folded-subscription')>()),
  useFoldedSubscription: (_args: unknown, reduce: Fold['reduce']) => {
    const [, redraw] = useReducer((n: number) => n + 1, 0);
    fold.current = { reduce, acc: fold.current?.acc, redraw };
    return { data: fold.current.acc, phase: fold.current.acc === undefined ? 'connecting' : 'live' };
  },
}));
vi.mock('urql', async (importOriginal) => ({
  ...(await importOriginal<typeof import('urql')>()),
  useMutation: (query: Doc) => [{}, sends.get(operationName(query))],
}));
vi.mock('@/lib/timestamp-format', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/timestamp-format')>()),
  systemTimezone: () => system.zone,
}));

const {
  TimestampSettingsProvider,
  isPlaceTimezone,
  readCachedSettings,
  resolveSystemTimezone,
  styleOf,
  undrawableTimezone,
  useSettleTimestampChoices,
  useTimestampChoices,
  useTimestampSettingsControl,
  useTimestampStyle,
  useTimezoneOptions,
} = await import('./timestamp-settings');

const CACHE_KEY = 'kubetail:timestamp-settings';

const wrapper = ({ children }: { children: ReactNode }) => (
  <TimestampSettingsProvider>{children}</TimestampSettingsProvider>
);

function push(frame: unknown) {
  act(() => {
    fold.current!.acc = fold.current!.reduce(fold.current!.acc, [{ timestampSettingsStateWatch: frame }]);
    fold.current!.redraw();
  });
}

beforeEach(() => {
  fold.current = null;
  system.zone = 'Europe/Istanbul';
  localStorage.clear();
  for (const name of ['TimezoneSet', 'TimestampFormatSet', 'TimestampPrecisionSet']) {
    sends.set(name, vi.fn().mockResolvedValue({}));
  }
});

describe('isPlaceTimezone', () => {
  it('takes a place, as Local-Server does', () => {
    for (const zone of [
      'Europe/Paris',
      'America/Argentina/Buenos_Aires',
      'America/Port-au-Prince',
      'Asia/Ho_Chi_Minh',
    ]) {
      expect(isPlaceTimezone(zone)).toBe(true);
    }
  });

  it('refuses a fixed offset, a file of the zone database and another spelling of a path', () => {
    for (const zone of [
      'UTC',
      'Etc/GMT-3',
      'localtime',
      'posix/Europe/Paris',
      'Europe//Paris',
      'Europe/./Paris',
      'Europe',
    ]) {
      expect(isPlaceTimezone(zone)).toBe(false);
    }
  });
});

describe('resolveSystemTimezone', () => {
  it('is Local-Server’s name when this engine knows it, else the engine’s zone', () => {
    expect(resolveSystemTimezone('Asia/Tokyo', 'Europe/Istanbul')).toBe('Asia/Tokyo');
    expect(resolveSystemTimezone('', 'Europe/Istanbul')).toBe('Europe/Istanbul');
    expect(resolveSystemTimezone(undefined, 'Europe/Istanbul')).toBe('Europe/Istanbul');
    expect(resolveSystemTimezone('Mars/Olympus_Mons', 'Europe/Istanbul')).toBe('Europe/Istanbul');
  });
});

describe('styleOf', () => {
  it('is the defaults before the first frame', () => {
    expect(styleOf(undefined, 'Europe/Istanbul')).toBe(DEFAULT_TIMESTAMP_STYLE);
  });

  it('resolves system to the machine’s zone', () => {
    expect(styleOf({ timezone: 'system', format: 'RFC_3339', precision: 6 }, 'Asia/Tokyo')).toEqual({
      timezone: 'Asia/Tokyo',
      format: 'RFC_3339',
      precision: 6,
    });
  });

  it('writes UTC for a zone this engine does not know', () => {
    expect(styleOf({ timezone: 'Mars/Olympus_Mons', format: 'ISO_8601', precision: 6 }, 'Asia/Tokyo')).toEqual({
      timezone: 'UTC',
      format: 'ISO_8601',
      precision: 6,
    });
  });
});

describe('useTimestampStyle', () => {
  it('is the defaults outside the provider', () => {
    const { result } = renderHook(() => useTimestampStyle());
    expect(result.current).toBe(DEFAULT_TIMESTAMP_STYLE);
  });

  it('follows the watch, a new object for each new style', () => {
    const { result } = renderHook(() => useTimestampStyle(), { wrapper });
    expect(result.current).toEqual(DEFAULT_TIMESTAMP_STYLE);
    push({ timezone: 'Asia/Tokyo', format: 'UNIX', precision: 9 });
    const tokyo = result.current;
    expect(tokyo).toEqual({ timezone: 'Asia/Tokyo', format: 'UNIX', precision: 9 });
    push({ timezone: 'Asia/Tokyo', format: 'UNIX', precision: 3 });
    expect(result.current).not.toBe(tokyo);
  });

  it('keeps one object while a frame repeats the style', () => {
    const { result } = renderHook(() => useTimestampStyle(), { wrapper });
    const first = result.current;
    push({ timezone: 'UTC', format: 'ISO_8601', precision: 3 });
    expect(result.current).toBe(first);
    push({ timezone: 'UTC', format: 'ISO_8601', precision: 3 });
    expect(result.current).toBe(first);
  });

  it('draws the machine’s zone as Local-Server names it, not as the engine reads it', () => {
    system.zone = 'Europe/Istanbul';
    const { result } = renderHook(() => useTimestampStyle(), { wrapper });
    push({ timezone: 'system', format: 'ISO_8601', precision: 3, systemTimezone: 'Asia/Tokyo' });
    expect(result.current.timezone).toBe('Asia/Tokyo');

    push({ timezone: 'system', format: 'ISO_8601', precision: 3, systemTimezone: 'America/New_York' });
    expect(result.current.timezone).toBe('America/New_York');
  });

  it('draws the engine’s zone while Local-Server names none', () => {
    system.zone = 'Europe/Istanbul';
    const { result } = renderHook(() => useTimestampStyle(), { wrapper });
    push({ timezone: 'system', format: 'ISO_8601', precision: 3, systemTimezone: '' });
    expect(result.current.timezone).toBe('Europe/Istanbul');
  });

  it('draws the engine’s zone when this engine does not know Local-Server’s name', () => {
    system.zone = 'Europe/Istanbul';
    const { result } = renderHook(() => useTimestampStyle(), { wrapper });
    push({ timezone: 'system', format: 'ISO_8601', precision: 3, systemTimezone: 'Mars/Olympus_Mons' });
    expect(result.current.timezone).toBe('Europe/Istanbul');
  });

  it('hands Settings the machine’s zone it draws in', () => {
    system.zone = 'Europe/Istanbul';
    const { result } = renderHook(() => useTimestampSettingsControl(), { wrapper });
    push({ timezone: 'UTC', format: 'ISO_8601', precision: 3, systemTimezone: 'Asia/Tokyo' });
    expect(result.current.systemTimezone).toBe('Asia/Tokyo');
  });
});

describe('readCachedSettings', () => {
  it('reads the settings a watch cached', () => {
    localStorage.setItem(CACHE_KEY, JSON.stringify({ timezone: 'system', format: 'LOCALE', precision: 0 }));
    expect(readCachedSettings()).toEqual({ timezone: 'system', format: 'LOCALE', precision: 0 });
  });

  it('reads the zones Local-Server takes', () => {
    for (const timezone of ['UTC', 'system', 'Asia/Tokyo']) {
      localStorage.setItem(CACHE_KEY, JSON.stringify({ timezone, format: 'UNIX', precision: 3 }));
      expect(readCachedSettings()?.timezone).toBe(timezone);
    }
  });

  it('reads nothing for no value, or one this build cannot use', () => {
    expect(readCachedSettings()).toBeUndefined();
    for (const value of [
      '{',
      'null',
      '"Asia/Tokyo"',
      JSON.stringify({ timezone: 7, format: 'UNIX', precision: 3 }),
      JSON.stringify({ timezone: 'Etc/GMT-3', format: 'UNIX', precision: 3 }),
      JSON.stringify({ timezone: 'localtime', format: 'UNIX', precision: 3 }),
      JSON.stringify({ timezone: 'Asia/Tokyo', format: 'STARDATE', precision: 3 }),
      JSON.stringify({ timezone: 'Asia/Tokyo', format: 'UNIX', precision: 4 }),
      JSON.stringify({ timezone: 'Asia/Tokyo', format: 'UNIX' }),
    ]) {
      localStorage.setItem(CACHE_KEY, value);
      expect(readCachedSettings()).toBeUndefined();
    }
  });
});

describe('the cached settings', () => {
  it('draw every time before the first frame, with no redraw when the frame agrees', () => {
    localStorage.setItem(CACHE_KEY, JSON.stringify({ timezone: 'Asia/Tokyo', format: 'RFC_3339', precision: 6 }));
    const seen: unknown[] = [];
    renderHook(
      () => {
        const style = useTimestampStyle();
        seen.push(style);
        return style;
      },
      { wrapper },
    );
    push({ timezone: 'Asia/Tokyo', format: 'RFC_3339', precision: 6 });
    expect(seen[0]).toEqual({ timezone: 'Asia/Tokyo', format: 'RFC_3339', precision: 6 });
    expect(new Set(seen).size).toBe(1);
  });

  it('give way to a frame, which is cached for the next window', () => {
    localStorage.setItem(CACHE_KEY, JSON.stringify({ timezone: 'Asia/Tokyo', format: 'RFC_3339', precision: 6 }));
    const { result } = renderHook(() => useTimestampStyle(), { wrapper });
    push({ timezone: 'system', format: 'UNIX', precision: 9 });
    expect(result.current).toEqual({ timezone: 'Europe/Istanbul', format: 'UNIX', precision: 9 });
    expect(readCachedSettings()).toEqual({ timezone: 'system', format: 'UNIX', precision: 9 });
  });

  it('are not drawn again after a frame, when a replay is refused', () => {
    localStorage.setItem(CACHE_KEY, JSON.stringify({ timezone: 'Asia/Tokyo', format: 'RFC_3339', precision: 6 }));
    const { result } = renderHook(() => useTimestampStyle(), { wrapper });
    push({ timezone: 'America/New_York', format: 'UNIX', precision: 9 });
    act(() => {
      fold.current!.acc = undefined;
      fold.current!.redraw();
    });
    expect(result.current).toEqual(DEFAULT_TIMESTAMP_STYLE);
  });

  it('let a frame draw when the store is full', () => {
    const setItem = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('full', 'QuotaExceededError');
    });
    const { result } = renderHook(() => useTimestampStyle(), { wrapper });
    push({ timezone: 'Asia/Tokyo', format: 'UNIX', precision: 9 });
    expect(result.current).toEqual({ timezone: 'Asia/Tokyo', format: 'UNIX', precision: 9 });
    setItem.mockRestore();
    expect(readCachedSettings()).toBeUndefined();
  });

  it('are not the watch’s, which Settings draws', () => {
    localStorage.setItem(CACHE_KEY, JSON.stringify({ timezone: 'Asia/Tokyo', format: 'RFC_3339', precision: 6 }));
    const { result } = renderHook(() => useTimestampSettingsControl(), { wrapper });
    expect(result.current.settings).toBeUndefined();
  });
});

describe('useTimestampChoices', () => {
  const saved = { timezone: 'Asia/Tokyo', format: 'ISO_8601', precision: 3 };
  const render = () =>
    renderHook(
      () => {
        const [choices, setChoices] = useState<TimestampChoices>({});
        useSettleTimestampChoices(choices, setChoices);
        return { choices, view: useTimestampChoices(choices, setChoices), app: useTimestampStyle() };
      },
      { wrapper },
    ).result;

  it('writes the view’s times in the choices, for the view alone, and saves nothing', () => {
    const result = render();
    push(saved);
    expect(result.current.view).toMatchObject({ settings: saved, style: saved, changed: false });

    act(() => result.current.view.choose({ timezone: 'Europe/Paris' }));
    act(() => result.current.view.choose({ format: 'RFC_3339' }));
    act(() => result.current.view.choose({ precision: 0 }));
    expect(result.current.view.style).toEqual({ timezone: 'Europe/Paris', format: 'RFC_3339', precision: 0 });
    expect(result.current.view.changed).toBe(true);
    expect(result.current.app).toEqual(saved);
    for (const send of sends.values()) expect(send).not.toHaveBeenCalled();
  });

  it('goes back to the saved settings on a reset', () => {
    const result = render();
    push(saved);
    act(() => result.current.view.choose({ timezone: 'UTC', format: 'UNIX', precision: 9 }));
    act(() => result.current.view.reset());
    expect(result.current.view).toMatchObject({ settings: saved, style: saved, changed: false });
  });

  it('writes System in the machine’s zone', () => {
    const result = render();
    push(saved);
    act(() => result.current.view.choose({ timezone: 'system' }));
    expect(result.current.view.settings.timezone).toBe('system');
    expect(result.current.view.style.timezone).toBe('Europe/Istanbul');
  });

  it('follows a saved setting that changes, where the view chose none', () => {
    const result = render();
    push(saved);
    act(() => result.current.view.choose({ timezone: 'UTC' }));
    push({ timezone: 'Europe/Paris', format: 'RFC_3339', precision: 6 });
    expect(result.current.view.style).toEqual({ timezone: 'UTC', format: 'RFC_3339', precision: 6 });
  });

  it('follows the saved setting again once its value is picked', () => {
    const result = render();
    push(saved);
    act(() => result.current.view.choose({ timezone: 'UTC' }));
    act(() => result.current.view.choose({ timezone: 'Asia/Tokyo' }));
    expect(result.current.view.changed).toBe(false);
    push({ ...saved, timezone: 'Europe/Paris' });
    expect(result.current.view.style.timezone).toBe('Europe/Paris');
  });

  it('follows the saved setting again once that setting catches up with the choice', () => {
    const result = render();
    push(saved);
    act(() => result.current.view.choose({ timezone: 'UTC', precision: 0 }));
    push({ ...saved, timezone: 'UTC' });
    expect(result.current.choices).toEqual({ precision: 0 });
    push({ ...saved, timezone: 'Europe/Paris' });
    expect(result.current.view.style).toEqual({ ...saved, timezone: 'Europe/Paris', precision: 0 });
  });

  it('keeps a choice until the saved settings are read, since the cached ones may be old', () => {
    localStorage.setItem(CACHE_KEY, JSON.stringify({ ...saved, timezone: 'UTC' }));
    const result = render();
    act(() => result.current.view.choose({ timezone: 'UTC' }));
    push(saved);
    expect(result.current.view.style.timezone).toBe('UTC');
  });

  it('follows the machine’s zone while System is chosen over a saved place', () => {
    const result = render();
    push({ ...saved, systemTimezone: 'Europe/Istanbul' });
    act(() => result.current.view.choose({ timezone: 'system' }));
    expect(result.current.view.style.timezone).toBe('Europe/Istanbul');
    push({ ...saved, systemTimezone: 'America/New_York' });
    expect(result.current.view.style.timezone).toBe('America/New_York');
    expect(result.current.app.timezone).toBe('Asia/Tokyo');
  });
});

describe('undrawableTimezone', () => {
  it('names a zone this engine cannot write times in, and nothing else', () => {
    expect(undrawableTimezone('Mars/Olympus_Mons')).toBe(
      'This system cannot show times in Mars/Olympus_Mons, so they are shown in UTC.',
    );
    for (const zone of ['system', 'UTC', 'Asia/Tokyo']) expect(undrawableTimezone(zone)).toBeNull();
  });
});

describe('useTimezoneOptions', () => {
  it('keeps each zone the engine does not list, once, by its name', () => {
    const { result } = renderHook(() => useTimezoneOptions(['Mars/A', 'Mars/B', 'Mars/A', 'UTC', undefined], 'UTC'));
    expect(result.current.slice(-2)).toEqual([
      { value: 'Mars/A', label: 'Mars/A' },
      { value: 'Mars/B', label: 'Mars/B' },
    ]);
    expect(result.current.filter((o) => o.value === 'UTC')).toHaveLength(1);
  });

  it('builds the zones once, and only when enabled', () => {
    const zones = vi.spyOn(Intl, 'supportedValuesOf');
    const { result, rerender } = renderHook(({ enabled }) => useTimezoneOptions(['UTC'], 'UTC', { enabled }), {
      initialProps: { enabled: false },
    });
    expect(result.current).toEqual([]);
    expect(zones).not.toHaveBeenCalled();
    rerender({ enabled: true });
    expect(result.current.length).toBeGreaterThan(2);
    expect(zones).toHaveBeenCalledTimes(1);
    zones.mockRestore();
  });

  it('reads the offsets again when the machine’s zone moves, and on focus', () => {
    const { result, rerender } = renderHook(({ zone }) => useTimezoneOptions([], zone), {
      initialProps: { zone: 'UTC' },
    });
    rerender({ zone: 'Asia/Tokyo' });
    expect(result.current[0].label).toContain('Asia/Tokyo');
    const before = result.current;
    act(() => void window.dispatchEvent(new Event('focus')));
    expect(result.current).not.toBe(before);
  });
});

describe('useTimestampSettingsControl', () => {
  it('draws the saved settings, and sends each by its own mutation', async () => {
    const { result } = renderHook(() => useTimestampSettingsControl(), { wrapper });
    expect(result.current.settings).toBeUndefined();
    expect(result.current.phase).toBe('connecting');
    push({ timezone: 'system', format: 'ISO_8601', precision: 3 });
    expect(result.current.settings).toEqual({ timezone: 'system', format: 'ISO_8601', precision: 3 });
    expect(result.current.phase).toBe('live');

    await act(() => result.current.timezone.run('Asia/Tokyo'));
    expect(sends.get('TimezoneSet')).toHaveBeenCalledWith({ timezone: 'Asia/Tokyo' }, SHOWS_OWN_ERROR);
    await act(() => result.current.format.run('LOCALE'));
    expect(sends.get('TimestampFormatSet')).toHaveBeenCalledWith({ format: 'LOCALE' }, SHOWS_OWN_ERROR);
    await act(() => result.current.precision.run(9));
    expect(sends.get('TimestampPrecisionSet')).toHaveBeenCalledWith({ precision: 9 }, SHOWS_OWN_ERROR);
  });

  it('holds a refusal on its own send', async () => {
    sends.get('TimezoneSet')!.mockResolvedValue({
      error: new CombinedError({
        graphQLErrors: [{ message: 'a time zone is an IANA name', extensions: { code: 'KUBETAIL_VALIDATION_ERROR' } }],
      }),
    });
    const { result } = renderHook(() => useTimestampSettingsControl(), { wrapper });
    await act(() => result.current.timezone.run('Nowhere'));
    expect(result.current.timezone.error).toBe('a time zone is an IANA name');
    expect(result.current.format.error).toBeNull();
  });
});
