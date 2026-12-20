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

import { act, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

const { TimezonePicker } = await import('./timezone-picker');

const picker = () => screen.getByRole('combobox', { name: 'Time zone' });
const selected = () =>
  within(picker())
    .getAllByRole('option')
    .find((o) => (o as HTMLOptionElement).selected);

describe('TimezonePicker', () => {
  it('draws the saved zone, System naming the machine’s zone', () => {
    render(<TimezonePicker value="system" systemTimezone="Europe/Istanbul" onChange={() => {}} />);
    expect(picker()).toHaveValue('system');
    expect(selected()).toHaveTextContent('System: Europe/Istanbul (+03:00)');
  });

  it('names the machine’s zone again when it moves', () => {
    const { rerender } = render(<TimezonePicker value="system" systemTimezone="Europe/Istanbul" onChange={() => {}} />);
    rerender(<TimezonePicker value="system" systemTimezone="Asia/Tokyo" onChange={() => {}} />);
    expect(selected()).toHaveTextContent('System: Asia/Tokyo (+09:00)');
  });

  it('reads the offsets again when the machine’s zone moves', () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date('2026-03-29T00:59:00Z'));
    const { rerender } = render(<TimezonePicker value="system" systemTimezone="UTC" onChange={() => {}} />);
    vi.setSystemTime(new Date('2026-03-29T01:01:00Z'));
    rerender(<TimezonePicker value="system" systemTimezone="Europe/Berlin" onChange={() => {}} />);
    expect(selected()).toHaveTextContent('System: Europe/Berlin (+02:00)');
    vi.useRealTimers();
  });

  it('reads each offset again when the window takes focus', () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date('2026-07-01T00:00:00Z'));
    render(<TimezonePicker value="system" systemTimezone="Europe/Berlin" onChange={() => {}} />);
    expect(selected()).toHaveTextContent('System: Europe/Berlin (+02:00)');
    vi.setSystemTime(new Date('2026-12-01T00:00:00Z'));
    act(() => {
      window.dispatchEvent(new Event('focus'));
    });
    expect(selected()).toHaveTextContent('System: Europe/Berlin (+01:00)');
    vi.useRealTimers();
  });

  it('offers only the zones Local-Server takes: UTC and places, never a fixed offset', () => {
    const supported = vi.spyOn(Intl, 'supportedValuesOf').mockReturnValue(['Etc/GMT-3', 'Europe/Paris', 'UTC']);
    render(<TimezonePicker value="UTC" systemTimezone="Europe/Istanbul" onChange={() => {}} />);
    const values = within(picker())
      .getAllByRole('option')
      .map((o) => (o as HTMLOptionElement).value);
    expect(values).toEqual(['system', 'UTC', 'Europe/Paris']);
    supported.mockRestore();
  });

  it('draws a saved zone the engine does not list by its name', () => {
    render(<TimezonePicker value="Mars/Olympus_Mons" systemTimezone="Europe/Istanbul" onChange={() => {}} />);
    expect(picker()).toHaveValue('Mars/Olympus_Mons');
    expect(selected()).toHaveTextContent('Mars/Olympus_Mons');
  });

  it('sends the zone picked', async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    render(<TimezonePicker value="UTC" systemTimezone="Europe/Istanbul" onChange={onChange} />);
    await user.selectOptions(picker(), 'Asia/Tokyo');
    expect(onChange).toHaveBeenCalledWith('Asia/Tokyo');
  });

  it('sends nothing when the zone picked is the one saved', async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    render(<TimezonePicker value="UTC" systemTimezone="Europe/Istanbul" onChange={onChange} />);
    await user.selectOptions(picker(), 'UTC');
    expect(onChange).not.toHaveBeenCalled();
  });

  it('names no zone until the setting is read', () => {
    render(<TimezonePicker value={undefined} systemTimezone="Europe/Istanbul" disabled onChange={() => {}} />);
    expect(picker()).toBeDisabled();
    expect(picker()).toHaveValue('');
    expect(selected()).toHaveTextContent(/^$/);
  });
});
