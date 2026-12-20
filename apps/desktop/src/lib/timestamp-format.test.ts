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
  formatTimeTitle,
  formatTimestamp,
  isKnownTimezone,
  isReadableTime,
  LOCALE_TIME,
  parseLocaleTime,
  timestampMs,
  timezoneOffset,
  type TimestampStyle,
  wireTime,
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

  it('takes the fraction of a time parted by a lowercase t or a space', () => {
    const rfc = style({ timezone: 'Asia/Tokyo', format: 'RFC_3339' });
    expect(formatTimestamp('2026-12-20t09:38:01.442z', rfc)).toBe('2026-12-20 18:38:01.442+09:00');
    expect(formatTimestamp('2026-12-20 09:38:01.442+00:00', rfc)).toBe('2026-12-20 18:38:01.442+09:00');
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

  // `Date` reads each of these, and once took a dotted year's digits or a month for a fraction.
  it('reads RFC 3339 alone, whatever else the engine reads', () => {
    for (const timestamp of [
      '+010000-01-01T00:00:00Z',
      '12.31.2026 12:00:00Z',
      'Sun 2026.12.20 09:38:01.442Z',
      '2026-12-20T09:38:01',
      '2026-12-20',
      '42',
    ]) {
      expect(isReadableTime(timestamp)).toBe(false);
      expect(formatTimestamp(timestamp, DEFAULT_TIMESTAMP_STYLE)).toBe(timestamp);
    }
  });
});

describe('timestampMs', () => {
  it('reads a time whatever its fraction, and NaN for none or one it cannot read', () => {
    expect(timestampMs(AT)).toBe(Date.parse('2026-12-20T09:38:01.442Z'));
    expect(timestampMs(null)).toBeNaN();
    expect(timestampMs('')).toBeNaN();
    expect(timestampMs('soon')).toBeNaN();
  });

  it('reads a field that holds no string as no time', () => {
    for (const value of [0, 1766223481442, {}]) expect(timestampMs(value as unknown as string)).toBeNaN();
  });
});

describe('formatTimeTitle', () => {
  it('writes a time it reads in full as the style says', () => {
    expect(formatTimeTitle(AT, style({ timezone: 'Asia/Tokyo', format: 'RFC_3339' }))).toBe(
      '2026-12-20 18:38:01.442+09:00',
    );
  });

  it('spells out a title time it cannot read', () => {
    expect(formatTimeTitle('soon\u202e', DEFAULT_TIMESTAMP_STYLE)).toBe('soon\\u{202E}');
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

describe('wireTime', () => {
  it('writes the second that holds the moment, then the fraction given', () => {
    expect(wireTime(Date.parse('2026-12-20T09:38:01.442Z'), '442987654')).toBe('2026-12-20T09:38:01.442987654Z');
    expect(wireTime(Date.parse('1960-01-01T00:00:00.5Z'), '5')).toBe('1960-01-01T00:00:00.5Z');
  });

  it('writes no point with no fraction, and refuses more than nine digits', () => {
    expect(wireTime(Date.parse('2026-12-20T09:38:01Z'), '')).toBe('2026-12-20T09:38:01Z');
    expect(wireTime(0, '123456789')).toBe('1970-01-01T00:00:00.123456789Z');
    expect(wireTime(0, '1234567891')).toBeUndefined();
  });

  it("refuses a moment outside the wire's four-digit years", () => {
    expect(wireTime(Date.parse('+010000-01-01T00:00:00Z'), '')).toBeUndefined();
    expect(wireTime(Date.parse('-000001-12-31T23:59:59Z'), '')).toBeUndefined();
    expect(wireTime(Number.NaN, '')).toBeUndefined();
  });

  it('refuses the first instant, whose nanosecond before has a five-digit year', () => {
    expect(wireTime(Date.parse('0000-01-01T00:00:00Z'), '')).toBeUndefined();
    expect(wireTime(Date.parse('0000-01-01T00:00:00Z'), '000')).toBeUndefined();
    expect(wireTime(Date.parse('0000-01-01T00:00:00Z'), '000000001')).toBe('0000-01-01T00:00:00.000000001Z');
    expect(wireTime(Date.parse('0000-01-01T00:00:00.5Z'), '500')).toBe('0000-01-01T00:00:00.500Z');
  });
});

describe('parseLocaleTime', () => {
  const TOKYO = 'Asia/Tokyo'; // +09:00 all year

  // The locale format in `locale` rather than the runner's.
  const write = (locale: string, timezone: string, at: string) =>
    new Intl.DateTimeFormat(locale, { ...LOCALE_TIME, timeZone: timezone }).format(new Date(at));

  it('reads back what the locale format writes, in its zone', () => {
    const copied = formatTimestamp(AT, style({ format: 'LOCALE', timezone: TOKYO }));
    expect(parseLocaleTime(copied, TOKYO)).toBe('2026-12-20T09:38:01.442Z');
  });

  it.each([
    ['en-US', '12/20/2026, 18:38:01.442'],
    ['en-GB', '20/12/2026, 18:38:01.442'],
    ['de-DE', '20.12.2026, 18:38:01,442'],
    ['ja-JP', '2026/12/20 18:38:01.442'],
    ['ar-EG', write('ar-EG', TOKYO, AT)],
    ['en-US-u-nu-mathbold', '𝟏𝟐/𝟐𝟎/𝟐𝟎𝟐𝟔, 𝟏𝟖:𝟑𝟖:𝟎𝟏.𝟒𝟒𝟐'],
    ['fa-IR', write('fa-IR', TOKYO, AT)],
    ['th-TH', '20/12/2026 18:38:01.442'],
  ])("reads %s's order, separators and digits", (locale, copied) => {
    expect(write(locale, TOKYO, AT)).toBe(copied);
    expect(parseLocaleTime(copied, TOKYO, locale)).toBe('2026-12-20T09:38:01.442Z');
  });

  it('reads a paste that lost its whitespace or direction marks', () => {
    expect(parseLocaleTime('12/20/2026,18:38:01.442', TOKYO, 'en-US')).toBe('2026-12-20T09:38:01.442Z');
    const arabic = write('ar-EG', TOKYO, AT).replaceAll(/[\u200e\u200f\u061c]/g, '');
    expect(parseLocaleTime(arabic, TOKYO, 'ar-EG')).toBe('2026-12-20T09:38:01.442Z');
  });

  it("reads the wall clock at the zone's offset that day", () => {
    // New York moved to summer time at 02:00 on 8 March 2026.
    expect(parseLocaleTime('03/08/2026, 01:59:59.000', 'America/New_York', 'en-US')).toBe('2026-03-08T06:59:59.000Z');
    expect(parseLocaleTime('03/08/2026, 03:00:00.000', 'America/New_York', 'en-US')).toBe('2026-03-08T07:00:00.000Z');
  });

  it('reads no time from the format naming a wall-clock time the zone skips, a day the month lacks, or a year it is not written for', () => {
    expect(parseLocaleTime('03/08/2026, 02:30:00.000', 'America/New_York', 'en-US')).toBeNull();
    expect(parseLocaleTime('02/31/2026, 12:00:00.000', TOKYO, 'en-US')).toBeNull();
    expect(parseLocaleTime('01/01/1960, 12:00:00.000', TOKYO, 'en-US')).toBeNull();
    expect(parseLocaleTime('12/20/2026, 18:38:01.1234567899', TOKYO, 'en-US')).toBeNull();
  });

  it('writes the Gregorian year in a locale whose own calendar is another', () => {
    expect(write('fa-IR', TOKYO, AT)).toContain('۲۰۲۶');
  });

  it.each([
    // New York repeats 01:00 to 02:00 on 1 November 2026, at 05:00Z and 06:00Z.
    ['America/New_York', '2026-11-01T05:30:00.000Z', '2026-11-01T06:30:00.000Z'],
    // Berlin repeats 02:00 to 03:00 on 25 October 2026, at 00:00Z and 01:00Z.
    ['Europe/Berlin', '2026-10-25T00:30:00.000Z', '2026-10-25T01:30:00.000Z'],
  ])('reads a wall-clock time %s repeats as its first occurrence', (timezone, first, second) => {
    const copied = write('en-US', timezone, second);
    expect(write('en-US', timezone, first)).toBe(copied);
    expect(parseLocaleTime(copied, timezone, 'en-US')).toBe(first);
  });

  it('refuses text in another order', () => {
    expect(parseLocaleTime('2026-12-20T18:38:01.442', TOKYO, 'en-US')).toBeUndefined();
  });
});
