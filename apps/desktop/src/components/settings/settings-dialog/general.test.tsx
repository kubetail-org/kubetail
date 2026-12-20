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

import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { DEFAULT_TIMESTAMP_STYLE, type TimestampStyle } from '@/lib/timestamp-format';
import type { TimestampSettingsControl } from '@/lib/timestamp-settings';
import { mockTauriCore } from '@/test-utils';

const { factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

const { control, style } = vi.hoisted(() => ({
  control: { current: null as unknown as TimestampSettingsControl },
  style: { current: null as unknown as TimestampStyle },
}));
vi.mock('@/lib/timestamp-settings', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/timestamp-settings')>()),
  useTimestampSettingsControl: () => control.current,
  useTimestampStyle: () => style.current,
}));

const { ThemeProvider } = await import('@/lib/theme');
const { GeneralSettings } = await import('./general');

const send = () => ({ sending: false, error: null as string | null, run: vi.fn().mockResolvedValue(undefined) });

function controlWith(over: Partial<TimestampSettingsControl>): TimestampSettingsControl {
  return {
    settings: { timezone: 'UTC', format: 'ISO_8601', precision: 3, systemTimezone: '' },
    phase: 'live',
    systemTimezone: 'Europe/Istanbul',
    timezone: send(),
    format: send(),
    precision: send(),
    ...over,
  };
}

function draw() {
  render(
    <ThemeProvider>
      <GeneralSettings />
    </ThemeProvider>,
  );
  return screen.getByRole('group', { name: 'Time' });
}

beforeEach(() => {
  control.current = controlWith({});
  style.current = DEFAULT_TIMESTAMP_STYLE;
});

describe('GeneralSettings', () => {
  it('holds the Appearance group, its Mode row holding the scheme picker', () => {
    draw();
    const appearance = screen.getByRole('group', { name: 'Appearance' });
    expect(appearance).toHaveTextContent('Follow your system, or pick one.');
    expect(within(appearance).getByRole('radiogroup', { name: 'Mode' })).toBeInTheDocument();
  });

  it('holds the Time group: the zone, the format and the precision, as saved', () => {
    const time = draw();
    expect(within(time).getByRole('combobox', { name: 'Time zone' })).toHaveValue('UTC');
    expect(within(time).getByRole('combobox', { name: 'Format' })).toHaveValue('ISO_8601');
    expect(within(time).getByRole('combobox', { name: 'Precision' })).toHaveValue('3');
  });

  it('shows each format at one instant, in the zone chosen', () => {
    style.current = { ...DEFAULT_TIMESTAMP_STYLE, timezone: 'Europe/Istanbul' };
    const time = draw();
    const format = within(time).getByRole('combobox', { name: 'Format' });
    expect(within(format).getByRole('option', { name: 'ISO 8601: 2026-12-20T12:38:01.442+03:00' })).toBeInTheDocument();
    expect(within(format).getByRole('option', { name: 'Unix milliseconds: 1797759481442' })).toBeInTheDocument();
  });

  it('names the machine’s zone as times are drawn in it', () => {
    control.current = controlWith({
      settings: { timezone: 'system', format: 'ISO_8601', precision: 3, systemTimezone: 'Asia/Tokyo' },
      systemTimezone: 'Asia/Tokyo',
    });
    expect(within(draw()).getByRole('option', { name: /^System: Asia\/Tokyo/ })).toBeInTheDocument();
  });

  it('sends a new format and a new precision', async () => {
    const user = userEvent.setup();
    const time = draw();
    await user.selectOptions(within(time).getByRole('combobox', { name: 'Format' }), 'RFC_3339');
    expect(control.current.format.run).toHaveBeenCalledWith('RFC_3339');
    await user.selectOptions(within(time).getByRole('combobox', { name: 'Precision' }), '9');
    expect(control.current.precision.run).toHaveBeenCalledWith(9);
    await user.selectOptions(within(time).getByRole('combobox', { name: 'Precision' }), 'Seconds (0)');
    expect(control.current.precision.run).toHaveBeenCalledWith(0);
  });

  it('sends a new zone', async () => {
    const user = userEvent.setup();
    const time = draw();
    await user.selectOptions(within(time).getByRole('combobox', { name: 'Time zone' }), 'Asia/Tokyo');
    expect(control.current.timezone.run).toHaveBeenCalledWith('Asia/Tokyo');
  });

  it('offers no precision for a format without a fraction', () => {
    style.current = { ...DEFAULT_TIMESTAMP_STYLE, format: 'UNIX_MILLIS' };
    control.current = controlWith({
      settings: { timezone: 'UTC', format: 'UNIX_MILLIS', precision: 3, systemTimezone: '' },
    });
    const time = draw();
    expect(within(time).getByRole('combobox', { name: 'Precision' })).toBeDisabled();
  });

  it('holds every control until the settings are read, and says so if they cannot be', () => {
    control.current = controlWith({ settings: undefined, phase: 'failed' });
    const time = draw();
    expect(time).toHaveTextContent('Kubetail could not read the time settings.');
    expect(within(time).getByRole('combobox', { name: 'Time zone' })).toBeDisabled();
    expect(within(time).getByRole('combobox', { name: 'Format' })).toBeDisabled();
    expect(within(time).getByRole('combobox', { name: 'Precision' })).toBeDisabled();
  });

  it('says when this system cannot show the saved zone, and that times are in UTC', () => {
    control.current = controlWith({
      settings: { timezone: 'Mars/Olympus_Mons', format: 'ISO_8601', precision: 3, systemTimezone: '' },
    });
    const time = draw();
    expect(time).toHaveTextContent('This system cannot show times in Mars/Olympus_Mons, so they are shown in UTC.');
    expect(within(time).getByRole('combobox', { name: 'Time zone' })).toHaveValue('Mars/Olympus_Mons');
  });

  it('says nothing of a zone this system knows', () => {
    control.current = controlWith({
      settings: { timezone: 'Asia/Tokyo', format: 'ISO_8601', precision: 3, systemTimezone: '' },
    });
    expect(draw()).not.toHaveTextContent('cannot show');
  });

  it('shows a refused send on its own row', () => {
    control.current = controlWith({ timezone: { ...send(), error: 'a time zone is an IANA name' } });
    const time = draw();
    expect(time).toHaveTextContent('a time zone is an IANA name');
  });
});
