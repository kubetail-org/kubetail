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

const { system } = vi.hoisted(() => ({ system: { zone: 'Europe/Istanbul' } }));
vi.mock('@/lib/timestamp-format', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/timestamp-format')>()),
  systemTimezone: () => system.zone,
}));

const { TimezonePicker } = await import('./timezone-picker');

const picker = () => screen.getByRole('combobox', { name: 'Time zone' });
const selected = () =>
  within(picker())
    .getAllByRole('option')
    .find((o) => (o as HTMLOptionElement).selected);

describe('TimezonePicker', () => {
  it('draws the saved zone, System naming the machine’s zone', () => {
    render(<TimezonePicker value="system" onChange={() => {}} />);
    expect(picker()).toHaveValue('system');
    expect(selected()).toHaveTextContent('System: Europe/Istanbul (+03:00)');
  });

  it('names the machine’s zone again when the window takes focus', () => {
    render(<TimezonePicker value="system" onChange={() => {}} />);
    system.zone = 'Asia/Tokyo';
    act(() => {
      window.dispatchEvent(new Event('focus'));
    });
    expect(selected()).toHaveTextContent('System: Asia/Tokyo (+09:00)');
    system.zone = 'Europe/Istanbul';
  });

  it('offers only the zones Local-Server takes: UTC and places, never a fixed offset', () => {
    const supported = vi.spyOn(Intl, 'supportedValuesOf').mockReturnValue(['Etc/GMT-3', 'Europe/Paris', 'UTC']);
    render(<TimezonePicker value="UTC" onChange={() => {}} />);
    const values = within(picker())
      .getAllByRole('option')
      .map((o) => (o as HTMLOptionElement).value);
    expect(values).toEqual(['system', 'UTC', 'Europe/Paris']);
    supported.mockRestore();
  });

  it('draws a saved zone the engine does not list by its name', () => {
    render(<TimezonePicker value="Mars/Olympus_Mons" onChange={() => {}} />);
    expect(picker()).toHaveValue('Mars/Olympus_Mons');
    expect(selected()).toHaveTextContent('Mars/Olympus_Mons');
  });

  it('sends the zone picked', async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    render(<TimezonePicker value="UTC" onChange={onChange} />);
    await user.selectOptions(picker(), 'Asia/Tokyo');
    expect(onChange).toHaveBeenCalledWith('Asia/Tokyo');
  });

  it('sends nothing when the zone picked is the one saved', async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    render(<TimezonePicker value="UTC" onChange={onChange} />);
    await user.selectOptions(picker(), 'UTC');
    expect(onChange).not.toHaveBeenCalled();
  });

  it('names no zone until the setting is read', () => {
    render(<TimezonePicker value={undefined} disabled onChange={() => {}} />);
    expect(picker()).toBeDisabled();
    expect(picker()).toHaveValue('');
    expect(selected()).toHaveTextContent(/^$/);
  });
});
