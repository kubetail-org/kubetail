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

// Writes an absolute time as the timestamp settings say (`timestamp-settings.tsx`). Every
// absolute time the app draws goes through here.
import type { TimestampFormat } from '@/gql/graphql';

/** The settings a time is written by, its zone resolved to an IANA name. */
export type TimestampStyle = {
  timezone: string;
  format: TimestampFormat;
  precision: number;
};

export const DEFAULT_TIMESTAMP_STYLE: TimestampStyle = { timezone: 'UTC', format: 'ISO_8601', precision: 3 };

/** The machine's zone: what the `system` setting resolves to. */
export function systemTimezone(): string {
  return new Intl.DateTimeFormat().resolvedOptions().timeZone;
}

/** Whether the format writes a fraction, whose digits the precision sets. */
export const hasPrecision = (format: TimestampFormat) => format !== 'UNIX_MILLIS' && format !== 'LOCALE';

/** Whether this engine can write times in `timezone`. */
export function isKnownTimezone(timezone: string): boolean {
  try {
    return new Intl.DateTimeFormat('en-US', { timeZone: timezone }).resolvedOptions().timeZone !== '';
  } catch {
    return false;
  }
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

type Fields = {
  year: string;
  month: string;
  day: string;
  hour: string;
  minute: string;
  second: string;
  offset: string;
};

const WALL_CLOCK = {
  hourCycle: 'h23',
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
} as const;

// Building a formatter is slow, and a log draws thousands of times: each kind is built once
// per zone.
function formatterCache(options: Intl.DateTimeFormatOptions, locale?: string) {
  const byZone = new Map<string, Intl.DateTimeFormat>();
  return (timezone: string) => {
    let formatter = byZone.get(timezone);
    if (!formatter) {
      formatter = new Intl.DateTimeFormat(locale, { ...options, timeZone: timezone });
      byZone.set(timezone, formatter);
    }
    return formatter;
  };
}

const fieldFormatter = formatterCache({ ...WALL_CLOCK, timeZoneName: 'longOffset' }, 'en-US');
const localeFormatter = formatterCache({ ...WALL_CLOCK, fractionalSecondDigits: 3 });

// `longOffset` writes `GMT+03:00`, and a zero offset as `GMT+00:00` or, in an older ICU than the
// tests run on, `GMT`.
function offsetOf(timeZoneName: string): string {
  /* v8 ignore next -- only an older ICU than the tests run on writes a bare `GMT` */
  if (timeZoneName === 'GMT') return '+00:00';
  return timeZoneName.slice(3);
}

/** The instant's wall-clock fields in `timezone`, and its offset as `+03:00`. */
function fieldsIn(at: Date, timezone: string): Fields {
  const parts = fieldFormatter(timezone).formatToParts(at);
  const { year, month, day, hour, minute, second, timeZoneName } = Object.fromEntries(
    parts.map((p) => [p.type, p.value]),
  );
  return { year, month, day, hour, minute, second, offset: offsetOf(timeZoneName) };
}

/**
 * `timezone`'s offset from UTC at `at`, as `+03:00`. Its formatter is not cached: the zone
 * picker asks once for every zone, and only the zone chosen draws times.
 */
export function timezoneOffset(timezone: string, at = new Date()): string {
  const formatter = new Intl.DateTimeFormat('en-US', { timeZone: timezone, timeZoneName: 'longOffset' });
  const { timeZoneName } = Object.fromEntries(formatter.formatToParts(at).map((p) => [p.type, p.value]));
  return offsetOf(timeZoneName);
}

// ISO 8601 writes UTC as `Z`. Every other zone writes its numeric offset, `+00:00` included,
// so one zone's times are all one width.
const isoOffset = (fields: Fields, timezone: string) => (timezone === 'UTC' ? 'Z' : fields.offset);

// The fraction with its point, or nothing at precision 0. The wire carries up to nine digits,
// and `Date` holds three, so the digits come from the text. Go trims trailing zeros, which the
// padding puts back.
function fractionOf(timestamp: string, precision: number): string {
  if (precision === 0) return '';
  const digits = /T[\d:]+\.(\d+)/.exec(timestamp)?.[1] ?? '';
  return `.${digits.padEnd(9, '0').slice(0, precision)}`;
}

// The times a log line can carry. Every zone has kept a whole-minute offset since 1973, and
// every year in it has four digits and no era, which the formats assume. It ends a day short
// of 10000, so no zone's wall clock reaches a five-digit year. A time outside it, such as Go's
// zero time, is written in UTC as ISO 8601, whatever the style.
const FIRST_LOG_TIME = Date.UTC(1973, 0, 1);
const PAST_LAST_LOG_TIME = Date.UTC(9999, 11, 31);

// The fraction's digits a style writes: its precision, or the millisecond for a format whose
// own text has no precision, where a time is written as ISO 8601 all the same.
const digitsOf = (style: TimestampStyle) => (hasPrecision(style.format) ? style.precision : 3);

function outsideLogTimes(at: Date, timestamp: string, precision: number): string | null {
  const ms = at.getTime();
  if (ms >= FIRST_LOG_TIME && ms < PAST_LAST_LOG_TIME) return null;
  const iso = at.toISOString();
  return `${iso.slice(0, iso.lastIndexOf('.'))}${fractionOf(timestamp, precision)}Z`;
}

// How many fraction digits `Date` parses is the engine's choice, so it gets three.
const parse = (timestamp: string) => new Date(timestamp.replace(/(\.\d{3})\d+/, '$1'));

/**
 * Whether `timestamp` is a time this engine reads. What `formatTimestamp` writes for one is
 * built from Intl's fields, `Date`'s own ISO text and the wire's ASCII digits, never the wire's
 * other text.
 */
export const isReadableTime = (timestamp: string) => !Number.isNaN(parse(timestamp).getTime());

/** `timestamp`, a wire time (RFC 3339), written in full as `style` says. */
export function formatTimestamp(timestamp: string, style: TimestampStyle): string {
  const at = parse(timestamp);
  // A time the engine cannot read is drawn as the wire wrote it.
  if (Number.isNaN(at.getTime())) return timestamp;
  const { timezone, format, precision } = style;
  const outside = outsideLogTimes(at, timestamp, digitsOf(style));
  if (outside !== null) return outside;
  switch (format) {
    case 'UNIX':
      return `${Math.floor(at.getTime() / 1000)}${fractionOf(timestamp, precision)}`;
    case 'UNIX_MILLIS':
      return String(at.getTime());
    case 'LOCALE':
      return localeFormatter(timezone).format(at);
    case 'ISO_8601':
    case 'RFC_3339': {
      const f = fieldsIn(at, timezone);
      const date = `${f.year}-${f.month}-${f.day}`;
      const time = `${f.hour}:${f.minute}:${f.second}${fractionOf(timestamp, precision)}`;
      return format === 'ISO_8601' ? `${date}T${time}${isoOffset(f, timezone)}` : `${date} ${time}${f.offset}`;
    }
  }
}

/**
 * `timestamp`'s time of day in `style`'s zone, to the style's precision (the millisecond for a
 * format without one), with its offset, and the date before it for a time not from that zone's
 * today: where only a short form fits.
 */
export function formatTimeOfDay(timestamp: string, style: TimestampStyle, now = new Date()): string {
  const at = parse(timestamp);
  if (Number.isNaN(at.getTime())) return timestamp;
  const { timezone } = style;
  const precision = digitsOf(style);
  const outside = outsideLogTimes(at, timestamp, precision);
  if (outside !== null) return outside;
  const f = fieldsIn(at, timezone);
  const time = `${f.hour}:${f.minute}:${f.second}${fractionOf(timestamp, precision)}${isoOffset(f, timezone)}`;
  const today = fieldsIn(now, timezone);
  const sameDay = f.year === today.year && f.month === today.month && f.day === today.day;
  return sameDay ? time : `${MONTHS[Number(f.month) - 1]} ${Number(f.day)} ${time}`;
}
