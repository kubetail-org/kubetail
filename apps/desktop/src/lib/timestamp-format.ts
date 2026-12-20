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
import { visibleTitle } from '@/lib/visible-text';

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
/**
 * The locale format: the locale's order, separators and digits, on the Gregorian calendar,
 * whose fields `parseLocaleTime` reads back to an instant.
 */
export const LOCALE_TIME = { ...WALL_CLOCK, fractionalSecondDigits: 3, calendar: 'gregory' } as const;
const localeFormatter = formatterCache(LOCALE_TIME);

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

// RFC 3339, the one form a time is read in, as kubectl reads a CRD's date column: its date, its
// time of day, its fraction's digits and its offset.
const RFC_3339 = /^(\d{4}-\d{2}-\d{2})[Tt ](\d{2}:\d{2}:\d{2})(?:\.(\d+))?([Zz]|[+-]\d{2}:\d{2})$/;

// The fraction with its point, or nothing at precision 0. The wire carries up to nine digits,
// and `Date` holds three, so the digits come from the text. Go trims trailing zeros, which the
// padding puts back.
function fractionOf(timestamp: string, precision: number): string {
  if (precision === 0) return '';
  const digits = RFC_3339.exec(timestamp)?.[3] ?? '';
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

// `Date` is given the ECMAScript form of an RFC 3339 time, which every engine reads alike: what
// else it reads, and how many fraction digits, is the engine's choice.
function parse(timestamp: string): Date {
  const match = RFC_3339.exec(timestamp);
  if (!match) return new Date(Number.NaN);
  const [, date, time, fraction = '', offset] = match;
  const ms = fraction ? `.${fraction.slice(0, 3)}` : '';
  return new Date(`${date}T${time}${ms}${offset.toUpperCase()}`);
}

/**
 * Whether `timestamp` is an RFC 3339 time. What `formatTimestamp` writes for one is built from
 * Intl's fields, `Date`'s own ISO text and the wire's ASCII digits, never the wire's other text.
 */
export const isReadableTime = (timestamp: string) => !Number.isNaN(parse(timestamp).getTime());

/**
 * `timestamp`'s milliseconds since the epoch: NaN for no time or one `isReadableTime` refuses.
 * A dashboard field is typed by assertion over a cluster object, so it may hold no string at all.
 */
export const timestampMs = (timestamp: string | null | undefined) =>
  typeof timestamp === 'string' && timestamp !== '' ? parse(timestamp).getTime() : Number.NaN;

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
 * `timestamp` for a tooltip, which cannot hold `AbsoluteTime`: in full as `style` says, or,
 * one this engine cannot read, the wire's own text spelled out.
 */
export function formatTimeTitle(timestamp: string, style: TimestampStyle): string {
  return isReadableTime(timestamp) ? formatTimestamp(timestamp, style) : visibleTitle(timestamp);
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

// The wire's RFC 3339 has a four-digit year and nine fraction digits at most.
const FIRST_WIRE_TIME = Date.parse('0000-01-01T00:00:00Z');
const LAST_WIRE_TIME = Date.parse('9999-12-31T23:59:59Z');

/**
 * The wire time (RFC 3339, UTC) of the second that holds `ms`, followed by `fraction`'s digits,
 * or undefined outside the wire's years or past its nine digits. `Date` holds three digits, so
 * the fraction comes from the text that was read. The wire's first instant is refused: a fetch
 * at a time also asks for the nanosecond before it.
 */
export function wireTime(ms: number, fraction: string): string | undefined {
  const second = Math.floor(ms / 1000) * 1000;
  if (!(second >= FIRST_WIRE_TIME && second <= LAST_WIRE_TIME) || fraction.length > 9) return undefined;
  if (second === FIRST_WIRE_TIME && /^0*$/.test(fraction)) return undefined;
  return `${new Date(second).toISOString().slice(0, 19)}${fraction ? `.${fraction}` : ''}Z`;
}

// What each of the locale format's parts reads.
const LOCALE_FIELDS: Record<string, string> = {
  year: '(\\d{4})',
  month: '(\\d{1,2})',
  day: '(\\d{1,2})',
  hour: '(\\d{1,2})',
  minute: '(\\d{2})',
  second: '(\\d{2})',
  fractionalSecond: '(\\d+)',
};

// Marks a right-to-left locale writes around its fields, which a paste may keep or drop.
const BIDI_MARKS = /[\u200e\u200f\u061c]/g;

const escapeRegExp = (text: string) => text.replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&');

// The locale's literals, whitespace matching any run of it, a narrow no-break space included.
const literalPattern = (text: string) => text.replaceAll(BIDI_MARKS, '').split(/\s+/).map(escapeRegExp).join('\\s*');

// The locale's own digits as ASCII, for a locale that writes others.
function asciiDigits(text: string, numberingSystem: string): string {
  if (numberingSystem === 'latn') return text;
  // By code point: a digit outside the Basic Multilingual Plane is two UTF-16 units.
  const digits = [...new Intl.NumberFormat('en-US', { numberingSystem, useGrouping: false }).format(1234567890)];
  return [...text].map((c) => (digits.includes(c) ? String((digits.indexOf(c) + 1) % 10) : c)).join('');
}

const pad = (n: string) => n.padStart(2, '0');

const sameWallClock = (a: Fields, b: Omit<Fields, 'offset'>) =>
  a.year === b.year &&
  a.month === b.month &&
  a.day === b.day &&
  a.hour === b.hour &&
  a.minute === b.minute &&
  a.second === b.second;

const msOfWallClock = (f: Omit<Fields, 'offset'>) =>
  Date.UTC(Number(f.year), Number(f.month) - 1, Number(f.day), Number(f.hour), Number(f.minute), Number(f.second));

// `timezone`'s offset from UTC at the whole second `ms`, in milliseconds.
const offsetMsAt = (ms: number, timezone: string) => msOfWallClock(fieldsIn(new Date(ms), timezone)) - ms;

const DAY_MS = 86_400_000;

/**
 * A time `formatTimestamp` wrote in the `LOCALE` format, read in `timezone` and `locale`, the
 * runner's by default, as a wire time. Undefined when the text is not in the locale format;
 * null when it is but names no time the format writes: a day the month lacks, a wall-clock time
 * `timezone` skips, a time outside the years the format is written for, or a fraction past the
 * wire's nine digits. A wall-clock time
 * `timezone` repeats, the format writing no offset, reads as its first occurrence.
 */
export function parseLocaleTime(text: string, timezone: string, locale?: string): string | null | undefined {
  const formatter =
    locale === undefined
      ? localeFormatter(timezone)
      : new Intl.DateTimeFormat(locale, { ...LOCALE_TIME, timeZone: timezone });
  const { numberingSystem } = formatter.resolvedOptions();
  const fields: string[] = [];
  const pattern = formatter
    .formatToParts(0)
    .map((p) => {
      if (!(p.type in LOCALE_FIELDS)) return literalPattern(p.value);
      fields.push(p.type);
      return LOCALE_FIELDS[p.type];
    })
    .join('');
  const plain = asciiDigits(text.replaceAll(BIDI_MARKS, ''), numberingSystem);
  const m = new RegExp(`^${pattern}$`).exec(plain);
  if (!m) return undefined;
  const read = Object.fromEntries(fields.map((type, i) => [type, m[i + 1]]));
  const wall = {
    year: read.year,
    month: pad(read.month),
    day: pad(read.day),
    hour: pad(read.hour),
    minute: read.minute,
    second: read.second,
  };
  // The wall clock at the zone's offsets a day before and a day after, which differ only around
  // a change of offset. Of the instants that show it, the earlier is the first occurrence.
  const asUtc = msOfWallClock(wall);
  const shown = [asUtc - offsetMsAt(asUtc - DAY_MS, timezone), asUtc - offsetMsAt(asUtc + DAY_MS, timezone)].filter(
    (ms) => sameWallClock(fieldsIn(new Date(ms), timezone), wall),
  );
  if (shown.length === 0) return null;
  const at = Math.min(...shown);
  if (at < FIRST_LOG_TIME || at >= PAST_LAST_LOG_TIME) return null;
  return wireTime(at, read.fractionalSecond) ?? null;
}
