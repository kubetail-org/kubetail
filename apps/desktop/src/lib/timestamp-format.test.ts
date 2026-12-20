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

import { describe, expect, it } from 'vitest';

import type { TimestampFormat } from '@/gql/graphql';

import {
  DEFAULT_TIMESTAMP_STYLE,
  formatTimeOfDay,
  formatTimestamp,
  isKnownTimezone,
  timezoneOffset,
  type TimestampStyle,
} from './timestamp-format';

const AT = '2026-12-20T09:38:01.442123456Z';
const ISTANBUL = 'Europe/Istanbul'; // +03:00 all year

const style = (patch: Partial<TimestampStyle>): TimestampStyle => ({ ...DEFAULT_TIMESTAMP_STYLE, ...patch });

describe('formatTimestamp', () => {
  it('writes ISO 8601 in UTC to the millisecond by default', () => {
    expect(formatTimestamp(AT, DEFAULT_TIMESTAMP_STYLE)).toBe('2026-12-20T09:38:01.442Z');
  });

  it('converts an offset on the wire to the zone', () => {
    expect(formatTimestamp('2026-12-20T09:38:01.442+03:00', DEFAULT_TIMESTAMP_STYLE)).toBe('2026-12-20T06:38:01.442Z');
  });

  it('writes ISO 8601 in another zone with its numeric offset', () => {
    expect(formatTimestamp(AT, style({ timezone: ISTANBUL }))).toBe('2026-12-20T12:38:01.442+03:00');
  });

  it('writes a zone at offset zero as +00:00, not Z', () => {
    expect(formatTimestamp(AT, style({ timezone: 'Europe/London' }))).toBe('2026-12-20T09:38:01.442+00:00');
  });

  it("follows a zone's daylight saving", () => {
    const ny = style({ timezone: 'America/New_York' });
    expect(formatTimestamp('2026-07-01T12:00:00Z', ny)).toBe('2026-07-01T08:00:00.000-04:00');
    expect(formatTimestamp('2026-12-01T12:00:00Z', ny)).toBe('2026-12-01T07:00:00.000-05:00');
  });

  it('writes the hour after midnight as 00', () => {
    expect(formatTimestamp('2026-12-20T00:05:00Z', DEFAULT_TIMESTAMP_STYLE)).toBe('2026-12-20T00:05:00.000Z');
  });

  it('writes RFC 3339 with a space and always a numeric offset', () => {
    expect(formatTimestamp(AT, style({ format: 'RFC_3339' }))).toBe('2026-12-20 09:38:01.442+00:00');
    expect(formatTimestamp(AT, style({ format: 'RFC_3339', timezone: ISTANBUL }))).toBe(
      '2026-12-20 12:38:01.442+03:00',
    );
  });

  it('takes the digits past the millisecond from the wire', () => {
    expect(formatTimestamp(AT, style({ precision: 6 }))).toBe('2026-12-20T09:38:01.442123Z');
    expect(formatTimestamp(AT, style({ precision: 9 }))).toBe('2026-12-20T09:38:01.442123456Z');
  });

  it('pads a fraction Go trimmed, and a time with none', () => {
    expect(formatTimestamp('2026-12-20T09:38:01.4Z', style({ precision: 9 }))).toBe('2026-12-20T09:38:01.400000000Z');
    expect(formatTimestamp('2026-12-20T09:38:01Z', DEFAULT_TIMESTAMP_STYLE)).toBe('2026-12-20T09:38:01.000Z');
  });

  it('writes Unix seconds with the fraction, to the precision', () => {
    expect(formatTimestamp(AT, style({ format: 'UNIX' }))).toBe('1797759481.442');
    expect(formatTimestamp(AT, style({ format: 'UNIX', precision: 9 }))).toBe('1797759481.442123456');
  });

  it('writes a time outside 1973 to 9999 in UTC as ISO 8601, whatever the style', () => {
    const tokyo = (format: TimestampFormat) => style({ format, timezone: 'Asia/Tokyo', precision: 6 });
    for (const format of ['ISO_8601', 'RFC_3339', 'UNIX'] as const) {
      // Go's zero time, before Unix time and before every zone's offset was whole minutes.
      expect(formatTimestamp('0001-01-01T00:00:00Z', tokyo(format))).toBe('0001-01-01T00:00:00.000000Z');
      expect(formatTimestamp('1969-12-31T23:59:59.75Z', tokyo(format))).toBe('1969-12-31T23:59:59.750000Z');
    }
    expect(formatTimestamp('1890-01-01T00:00:00Z', style({ timezone: 'Europe/Paris' }))).toBe(
      '1890-01-01T00:00:00.000Z',
    );
    expect(formatTimestamp('0000-03-01T00:00:00Z', DEFAULT_TIMESTAMP_STYLE)).toBe('0000-03-01T00:00:00.000Z');
    expect(formatTimestamp('+010000-01-01T00:00:00Z', DEFAULT_TIMESTAMP_STYLE)).toBe('+010000-01-01T00:00:00.000Z');
    // Already 10000 in Tokyo.
    expect(formatTimestamp('9999-12-31T18:00:00Z', style({ format: 'RFC_3339', timezone: 'Asia/Tokyo' }))).toBe(
      '9999-12-31T18:00:00.000Z',
    );
  });

  it('writes a time from 1973 on in the style', () => {
    expect(formatTimestamp('1973-01-01T00:00:00Z', style({ format: 'UNIX' }))).toBe('94694400.000');
  });

  it('writes whole seconds, with no point, at precision 0', () => {
    expect(formatTimestamp(AT, style({ precision: 0 }))).toBe('2026-12-20T09:38:01Z');
    expect(formatTimestamp(AT, style({ format: 'RFC_3339', timezone: ISTANBUL, precision: 0 }))).toBe(
      '2026-12-20 12:38:01+03:00',
    );
    expect(formatTimestamp(AT, style({ format: 'UNIX', precision: 0 }))).toBe('1797759481');
    expect(formatTimestamp('0001-01-01T00:00:00.5Z', style({ precision: 0 }))).toBe('0001-01-01T00:00:00Z');
    expect(formatTimeOfDay(AT, style({ precision: 0 }), new Date('2026-12-20T12:00:00Z'))).toBe('09:38:01Z');
  });

  it('writes Unix milliseconds, whatever the zone and precision', () => {
    expect(formatTimestamp(AT, style({ format: 'UNIX_MILLIS', timezone: ISTANBUL, precision: 9 }))).toBe(
      '1797759481442',
    );
  });

  it('writes the locale form in the zone, in 24-hour time', () => {
    const text = formatTimestamp('2026-12-20T20:38:01.442Z', style({ format: 'LOCALE', timezone: ISTANBUL }));
    // In the runner's locale, whose digits and separators may not be ASCII's.
    const digits = (n: number, width: number) =>
      new Intl.NumberFormat(undefined, { minimumIntegerDigits: width, useGrouping: false }).format(n);
    for (const part of [digits(23, 2), digits(38, 2), digits(1, 2), digits(442, 3)]) expect(text).toContain(part);
    expect(text).not.toMatch(/[AP]M/);
  });

  it('draws a time the engine cannot read as the wire wrote it', () => {
    expect(formatTimestamp('not a time', DEFAULT_TIMESTAMP_STYLE)).toBe('not a time');
  });
});

describe('formatTimeOfDay', () => {
  const now = new Date('2026-12-20T12:00:00Z');

  it("writes the time alone, with its offset, for a time from the zone's today", () => {
    expect(formatTimeOfDay(AT, DEFAULT_TIMESTAMP_STYLE, now)).toBe('09:38:01.442Z');
    expect(formatTimeOfDay(AT, style({ timezone: ISTANBUL }), now)).toBe('12:38:01.442+03:00');
  });

  it('puts the date before a time from another day in the zone', () => {
    expect(formatTimeOfDay('2026-12-19T23:59:59.005Z', DEFAULT_TIMESTAMP_STYLE, now)).toBe('Dec 19 23:59:59.005Z');
    // Already the 20th in Istanbul.
    expect(formatTimeOfDay('2026-12-19T23:59:59.005Z', style({ timezone: ISTANBUL }), now)).toBe('02:59:59.005+03:00');
  });

  it("writes the style's precision, and three digits for a format without one", () => {
    expect(formatTimeOfDay(AT, style({ precision: 9 }), now)).toBe('09:38:01.442123456Z');
    expect(formatTimeOfDay(AT, style({ format: 'UNIX', precision: 6 }), now)).toBe('09:38:01.442123Z');
    expect(formatTimeOfDay(AT, style({ format: 'LOCALE', precision: 9 }), now)).toBe('09:38:01.442Z');
  });

  it('writes a time outside the range to the millisecond for a format without a precision, as in full', () => {
    const at = '1972-12-31T23:59:59.125Z';
    for (const format of ['LOCALE', 'UNIX_MILLIS'] as const) {
      expect(formatTimestamp(at, style({ format, precision: 0 }))).toBe('1972-12-31T23:59:59.125Z');
      expect(formatTimeOfDay(at, style({ format, precision: 0 }), now)).toBe('1972-12-31T23:59:59.125Z');
    }
  });

  it('writes a time outside 1973 to 9999 in full, in UTC', () => {
    expect(formatTimeOfDay('0001-01-01T00:00:00Z', style({ timezone: ISTANBUL }), now)).toBe(
      '0001-01-01T00:00:00.000Z',
    );
  });

  it('draws a time the engine cannot read as the wire wrote it', () => {
    expect(formatTimeOfDay('not a time', DEFAULT_TIMESTAMP_STYLE, now)).toBe('not a time');
  });
});

describe('timezoneOffset', () => {
  it("writes a zone's offset at a moment, daylight saving included", () => {
    expect(timezoneOffset('UTC', new Date('2026-07-01T00:00:00Z'))).toBe('+00:00');
    expect(timezoneOffset('Asia/Kolkata', new Date('2026-07-01T00:00:00Z'))).toBe('+05:30');
    expect(timezoneOffset('America/New_York', new Date('2026-07-01T00:00:00Z'))).toBe('-04:00');
  });
});

describe('isKnownTimezone', () => {
  it('knows an IANA zone, and not a made-up one', () => {
    expect(isKnownTimezone(ISTANBUL)).toBe(true);
    expect(isKnownTimezone('Mars/Olympus_Mons')).toBe(false);
  });
});
