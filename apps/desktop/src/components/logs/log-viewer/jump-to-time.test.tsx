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
import userEvent from '@testing-library/user-event';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';

import type { TimestampFormat } from '@/gql/graphql';
import { DEFAULT_TIMESTAMP_STYLE, formatTimestamp, type TimestampStyle } from '@/lib/timestamp-format';
import { expectCodeText } from '@/test-utils';

import { JumpToTime, ago, parseTimestamp } from './jump-to-time';

// The style the Timestamp column copies in, as the settings would give it.
const { chosen } = vi.hoisted(() => ({ chosen: { style: undefined as TimestampStyle | undefined } }));
vi.mock('@/lib/timestamp-settings', () => ({ useTimestampStyle: () => chosen.style }));

const style = (patch: Partial<TimestampStyle>): TimestampStyle => ({ ...DEFAULT_TIMESTAMP_STYLE, ...patch });

// A zone away from UTC, so a timestamp read as local time and one read as UTC differ. Serial:
// the zone is the process's.
beforeAll(() => {
  vi.stubEnv('TZ', 'America/New_York');
});
afterAll(() => {
  vi.unstubAllEnvs();
});
beforeEach(() => {
  chosen.style = DEFAULT_TIMESTAMP_STYLE;
});

describe('parseTimestamp', () => {
  it('reads nothing from an empty or blank string', () => {
    expect(parseTimestamp('')).toBeUndefined();
    expect(parseTimestamp('   ')).toBeUndefined();
  });

  it('reads a timestamp with no offset as local time', () => {
    expect(parseTimestamp('Jan 2, 2006 15:04:05')).toBe('2006-01-02T20:04:05Z');
    expect(parseTimestamp('2006-01-02T15:04:05')).toBe('2006-01-02T20:04:05Z');
    expect(parseTimestamp('2026-04-15T10:10:03.184')).toBe('2026-04-15T14:10:03.184Z');
  });

  it('reads a date alone as local midnight', () => {
    expect(parseTimestamp('2006-01-02')).toBe('2006-01-02T05:00:00Z');
  });

  describe('ISO 8601', () => {
    it('reads UTC', () => {
      expect(parseTimestamp('2006-01-02T15:04:05Z')).toBe('2006-01-02T15:04:05Z');
    });

    it('reads an offset either side of UTC', () => {
      expect(parseTimestamp('2006-01-02T15:04:05+05:30')).toBe('2006-01-02T09:34:05Z');
      expect(parseTimestamp('2006-01-02T15:04:05-07:00')).toBe('2006-01-02T22:04:05Z');
    });

    it('reads milliseconds', () => {
      expect(parseTimestamp('2006-01-02T15:04:05.123Z')).toBe('2006-01-02T15:04:05.123Z');
    });
  });

  describe('RFC 3339 with a space', () => {
    it('reads an offset', () => {
      expect(parseTimestamp('2026-04-23 14:35:22.123+00:00')).toBe('2026-04-23T14:35:22.123Z');
      expect(parseTimestamp('2026-04-23 10:35:22.123-04:00')).toBe('2026-04-23T14:35:22.123Z');
    });

    it('reads no offset as local time', () => {
      expect(parseTimestamp('2026-04-23 10:35:22')).toBe('2026-04-23T14:35:22Z');
    });
  });

  describe('RFC 2822 / RFC 1123', () => {
    it('reads its offset', () => {
      expect(parseTimestamp('Mon, 02 Jan 2006 15:04:05 -0700')).toBe('2006-01-02T22:04:05Z');
      expect(parseTimestamp('Thu, 23 Apr 2026 14:35:22 +0000')).toBe('2026-04-23T14:35:22Z');
    });
  });

  describe('Apache CLF', () => {
    it('reads its offset', () => {
      expect(parseTimestamp('02/Jan/2006:15:04:05 -0700')).toBe('2006-01-02T22:04:05Z');
      expect(parseTimestamp('02/Jan/2006:15:04:05 +0000')).toBe('2006-01-02T15:04:05Z');
    });

    it('reads no offset as local time', () => {
      expect(parseTimestamp('02/Jan/2006:15:04:05')).toBe('2006-01-02T20:04:05Z');
    });

    it('reads a numeric month', () => {
      expect(parseTimestamp('02/01/2006:15:04:05 +0000')).toBe('2006-01-02T15:04:05Z');
    });

    it('refuses a day the month does not have', () => {
      expect(parseTimestamp('31/Feb/2006:15:04:05 +0000')).toBeUndefined();
    });
  });

  it('reads Nginx’s error log time as local time', () => {
    expect(parseTimestamp('2006/01/02 15:04:05')).toBe('2006-01-02T20:04:05Z');
  });

  describe('Unix time', () => {
    it('reads 13 digits or more as milliseconds', () => {
      expect(parseTimestamp('1136214245000')).toBe('2006-01-02T15:04:05.000Z');
    });

    it('reads fewer as seconds', () => {
      expect(parseTimestamp('1136214245')).toBe('2006-01-02T15:04:05Z');
      expect(parseTimestamp('0')).toBe('1970-01-01T00:00:00Z');
    });

    it('reads a fraction of the unit', () => {
      expect(parseTimestamp('1136214245.123456789')).toBe('2006-01-02T15:04:05.123456789Z');
      expect(parseTimestamp('1136214245123.456')).toBe('2006-01-02T15:04:05.123456Z');
    });

    it('reads the unit the chosen Unix format copies, whatever its length', () => {
      expect(parseTimestamp('946684800000', style({ format: 'UNIX_MILLIS' }))).toBe('2000-01-01T00:00:00.000Z');
      expect(parseTimestamp('946684800000')).toBeUndefined();
      expect(parseTimestamp('1136214245000.5', style({ format: 'UNIX' }))).toBeUndefined();
    });

    it('refuses a signed number with a Unix format chosen, which Date would read as a year', () => {
      expect(new Date('+42').getUTCFullYear()).toBe(2042);
      expect(parseTimestamp('+42', style({ format: 'UNIX' }))).toBeUndefined();
      expect(parseTimestamp('-1.5', style({ format: 'UNIX_MILLIS' }))).toBeUndefined();
    });

    it('leaves a signed number to Date in other formats, as for an expanded ISO year', () => {
      expect(parseTimestamp('+002026')).toBe('2026-01-01T00:00:00Z');
    });
  });

  describe('a copy from the Timestamp column', () => {
    // A zone other than the machine's.
    const TOKYO = 'Asia/Tokyo';
    const AT = '2026-12-20T09:38:01.442987654Z';

    it.each<[TimestampFormat, number, string]>([
      ['ISO_8601', 9, AT],
      ['RFC_3339', 9, AT],
      ['UNIX', 9, AT],
      ['UNIX', 0, '2026-12-20T09:38:01Z'],
      ['UNIX_MILLIS', 3, '2026-12-20T09:38:01.442Z'],
      ['LOCALE', 3, '2026-12-20T09:38:01.442Z'],
    ])('reads %s at precision %i back to the instant it wrote', (format, precision, expected) => {
      const copied = style({ timezone: TOKYO, format, precision });
      expect(parseTimestamp(formatTimestamp(AT, copied), copied)).toBe(expected);
    });

    it("refuses the locale format naming a wall-clock time the zone skips, whatever the machine's zone reads", () => {
      // New York skips 02:30 on 8 March 2026. `Date` reads the en-US text, in the machine's zone.
      const gap = '03/08/2026, 02:30:00.000';
      expect(Number.isNaN(Date.parse(gap))).toBe(false);
      expect(parseTimestamp(gap, style({ format: 'LOCALE', timezone: 'America/New_York' }), 'en-US')).toBeUndefined();
    });

    it('reads other formats in the locale style', () => {
      expect(parseTimestamp('2006-01-02T15:04:05Z', style({ timezone: TOKYO, format: 'LOCALE' }))).toBe(
        '2006-01-02T15:04:05Z',
      );
    });
  });

  it('keeps every fraction digit typed', () => {
    expect(parseTimestamp('2026-12-20T09:38:01.442987654Z')).toBe('2026-12-20T09:38:01.442987654Z');
    expect(parseTimestamp('2026-12-20 18:38:01.442987654+09:00')).toBe('2026-12-20T09:38:01.442987654Z');
    expect(parseTimestamp('Jan 2, 2006 15:04:5.987654321 GMT')).toBe('2006-01-02T15:04:05.987654321Z');
  });

  it('takes the fraction from the time of day, not from a comment Date skips', () => {
    expect(parseTimestamp('Mon, 02 Jan 2006 (rack:1.25) 15:04:05.987 GMT')).toBe('2006-01-02T15:04:05.987Z');
    expect(parseTimestamp('Mon, 02 Jan 2006 (at 1:02:03.25) 15:04:05.987654 GMT')).toBe('2006-01-02T15:04:05.987Z');
  });

  it('refuses more fraction digits than the wire carries', () => {
    expect(parseTimestamp('2026-12-20T09:38:01.1234567899Z')).toBeUndefined();
    expect(parseTimestamp('1136214245123.4567899')).toBeUndefined();
  });

  it("refuses the wire's first instant, and reads the rest of its first second", () => {
    expect(parseTimestamp('0000-01-01T00:00:00.000Z')).toBeUndefined();
    expect(parseTimestamp('0000-01-01T00:00:00.500Z')).toBe('0000-01-01T00:00:00.500Z');
  });

  it('refuses what is not a time', () => {
    expect(parseTimestamp('not-a-date')).toBeUndefined();
    expect(parseTimestamp('2006-13-45')).toBeUndefined();
  });

  it('trims what is around it', () => {
    expect(parseTimestamp('  2006-01-02T15:04:05Z  ')).toBe('2006-01-02T15:04:05Z');
  });
});

describe('ago', () => {
  const from = new Date('2026-04-15T12:00:00Z');

  it('steps back in each unit', () => {
    expect(ago(30, 'minutes', from)).toEqual(new Date('2026-04-15T11:30:00Z'));
    expect(ago(2, 'hours', from)).toEqual(new Date('2026-04-15T10:00:00Z'));
    expect(ago(3, 'days', from)).toEqual(new Date('2026-04-12T12:00:00Z'));
    expect(ago(1, 'weeks', from)).toEqual(new Date('2026-04-08T12:00:00Z'));
  });

  it('keeps the wall clock across a change of offset', () => {
    // New York moved to summer time on 8 March 2026.
    expect(ago(1, 'weeks', new Date('2026-03-10T12:00:00-04:00'))).toEqual(new Date('2026-03-03T12:00:00-05:00'));
  });
});

describe('JumpToTime', () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  function open() {
    const onJump = vi.fn();
    render(<JumpToTime disabled={false} onJump={onJump} />);
    fireEvent.click(screen.getByRole('button', { name: 'Jump to a time' }));
    return onJump;
  }

  const apply = (form: 0 | 1) => fireEvent.click(screen.getAllByRole('button', { name: 'Apply' })[form]);

  it("turns off the webview's suggestions in both fields", () => {
    open();
    expectCodeText(screen.getByPlaceholderText('Value'));
    expectCodeText(screen.getByPlaceholderText('Timestamp'));
  });

  describe('relative time', () => {
    it('jumps to a preset and closes', () => {
      vi.useFakeTimers({ toFake: ['Date'], now: new Date('2026-04-15T12:00:00Z') });
      const onJump = open();
      fireEvent.click(screen.getByRole('button', { name: '5' }));
      expect(onJump).toHaveBeenCalledWith('2026-04-15T11:55:00.000Z');
      expect(screen.queryByPlaceholderText('Value')).not.toBeInTheDocument();
    });

    it('jumps to a value typed in minutes', () => {
      vi.useFakeTimers({ toFake: ['Date'], now: new Date('2026-04-15T12:00:00Z') });
      const onJump = open();
      fireEvent.change(screen.getByPlaceholderText('Value'), { target: { value: '10' } });
      apply(0);
      expect(onJump).toHaveBeenCalledWith('2026-04-15T11:50:00.000Z');
    });

    it('jumps to a value typed in another unit', async () => {
      vi.useFakeTimers({ toFake: ['Date'], now: new Date('2026-04-15T12:00:00Z') });
      const onJump = open();
      fireEvent.change(screen.getByPlaceholderText('Value'), { target: { value: '2' } });
      const user = userEvent.setup();
      await user.click(screen.getByRole('combobox'));
      await user.click(await screen.findByRole('option', { name: 'Hours ago' }));
      apply(0);
      expect(onJump).toHaveBeenCalledWith('2026-04-15T10:00:00.000Z');
    });

    it('refuses a value that is not positive', () => {
      const onJump = open();
      const input = screen.getByPlaceholderText('Value');
      fireEvent.change(input, { target: { value: '0' } });
      apply(0);
      expect(onJump).not.toHaveBeenCalled();
      expect(input).toHaveClass('border-destructive');
    });

    it('applies on Enter', () => {
      const onJump = open();
      const input = screen.getByPlaceholderText('Value');
      fireEvent.change(input, { target: { value: '15' } });
      fireEvent.keyDown(input, { key: 'Enter' });
      expect(onJump).toHaveBeenCalledOnce();
    });
  });

  describe('absolute time', () => {
    it('jumps to a timestamp it reads', () => {
      const onJump = open();
      fireEvent.change(screen.getByPlaceholderText('Timestamp'), { target: { value: '2006-01-02T15:04:05Z' } });
      apply(1);
      expect(onJump).toHaveBeenCalledWith('2006-01-02T15:04:05Z');
    });

    it('reads a timestamp in the style the Timestamp column copies in', () => {
      chosen.style = style({ format: 'UNIX_MILLIS' });
      const onJump = open();
      fireEvent.change(screen.getByPlaceholderText('Timestamp'), { target: { value: '946684800000' } });
      apply(1);
      expect(onJump).toHaveBeenCalledWith('2000-01-01T00:00:00.000Z');
    });

    it('marks a timestamp it cannot read until the next keystroke', () => {
      const onJump = open();
      const input = screen.getByPlaceholderText('Timestamp');
      fireEvent.change(input, { target: { value: 'bad' } });
      apply(1);
      expect(onJump).not.toHaveBeenCalled();
      expect(input).toHaveClass('border-destructive');
      fireEvent.change(input, { target: { value: 'bad!' } });
      expect(input).not.toHaveClass('border-destructive');
    });

    it('applies on Enter', () => {
      const onJump = open();
      const input = screen.getByPlaceholderText('Timestamp');
      fireEvent.change(input, { target: { value: '2006-01-02T15:04:05Z' } });
      fireEvent.keyDown(input, { key: 'Enter' });
      expect(onJump).toHaveBeenCalledOnce();
    });
  });

  it('is disabled while loading', () => {
    render(<JumpToTime disabled onJump={vi.fn()} />);
    expect(screen.getByRole('button', { name: 'Jump to a time' })).toBeDisabled();
  });
});
