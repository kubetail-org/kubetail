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

import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';

import { type TimestampChoices, useTimestampChoices } from '@/lib/timestamp-settings';

import { TimestampOptions } from './timestamp-options';

// Outside the provider the saved settings are the defaults: UTC, ISO 8601, milliseconds.
function Options({
  start = {},
  savedTimezone,
  onChange,
}: {
  start?: TimestampChoices;
  savedTimezone?: string;
  onChange?: (c: TimestampChoices) => void;
}) {
  const [choices, setChoices] = useState(start);
  const control = useTimestampChoices(choices, (next) => {
    setChoices(next);
    onChange?.(next);
  });
  return <TimestampOptions {...control} {...(savedTimezone !== undefined && { savedTimezone })} />;
}

const setting = (name: string) => screen.getByRole('combobox', { name });
const reset = () => screen.queryByRole('button', { name: 'Reset' });

describe('TimestampOptions', () => {
  it('shows the settings in effect, with no Reset while they are the app’s', () => {
    render(<Options />);
    expect(setting('Time zone')).toHaveTextContent('UTC');
    expect(setting('Format')).toHaveTextContent('ISO 8601');
    expect(setting('Precision')).toHaveTextContent('Milliseconds (3)');
    expect(reset()).not.toBeInTheDocument();
  });

  it.each([
    ['Time zone', 'Asia/Tokyo (+09:00)', 'Asia/Tokyo', { timezone: 'Asia/Tokyo' }],
    ['Time zone', /^System: /, 'System', { timezone: 'system' }],
    ['Format', 'RFC 3339', 'RFC 3339', { format: 'RFC_3339' }],
    ['Precision', 'Seconds (0)', 'Seconds (0)', { precision: 0 }],
  ])('chooses a %s of %s', async (name, option, shown, choices) => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    render(<Options onChange={onChange} />);
    await user.click(setting(name));
    await user.click(await screen.findByRole('option', { name: option }));
    expect(onChange).toHaveBeenCalledWith(choices);
    expect(setting(name)).toHaveTextContent(shown);
    expect(reset()).toBeInTheDocument();
  });

  it('resets every choice, and moves focus off the button that goes', async () => {
    const user = userEvent.setup();
    render(<Options start={{ timezone: 'Asia/Tokyo', format: 'RFC_3339', precision: 0 }} />);
    await user.click(reset()!);
    expect(setting('Time zone')).toHaveTextContent('UTC');
    expect(setting('Format')).toHaveTextContent('ISO 8601');
    expect(setting('Precision')).toHaveTextContent('Milliseconds (3)');
    expect(reset()).not.toBeInTheDocument();
    expect(setting('Time zone')).toHaveFocus();
  });

  it('finds a zone by typing its name', async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    render(<Options onChange={onChange} />);
    setting('Time zone').focus();
    await user.keyboard('{Enter}');
    await waitFor(() => expect(screen.getByRole('option', { name: 'UTC' })).toHaveFocus());
    await user.keyboard('asia/tok');
    await waitFor(() => expect(screen.getByRole('option', { name: /^Asia\/Tokyo/ })).toHaveFocus());
    await user.keyboard('{Enter}');
    expect(onChange).toHaveBeenCalledWith({ timezone: 'Asia/Tokyo' });
  });

  it('says when this system cannot show the zone, and that times are in UTC', () => {
    render(<Options start={{ timezone: 'Mars/Olympus_Mons' }} />);
    expect(setting('Time zone')).toHaveAccessibleDescription(
      'This system cannot show times in Mars/Olympus_Mons, so they are shown in UTC.',
    );
  });

  it('says nothing under a zone it can show', () => {
    render(<Options start={{ timezone: 'Asia/Tokyo' }} />);
    expect(setting('Time zone')).not.toHaveAccessibleDescription();
  });

  it('keeps the app’s zone on offer under another, when the engine does not list it', async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    render(<Options start={{ timezone: 'Asia/Tokyo' }} savedTimezone="Mars/Olympus_Mons" onChange={onChange} />);
    await user.click(setting('Time zone'));
    await user.click(await screen.findByRole('option', { name: 'Mars/Olympus_Mons' }));
    expect(onChange).toHaveBeenCalledWith({ timezone: 'Mars/Olympus_Mons' });
  });

  it('builds the zone list when it opens, not with the menu', async () => {
    const zones = vi.spyOn(Intl, 'supportedValuesOf');
    const user = userEvent.setup();
    render(<Options />);
    await user.click(setting('Format'));
    await user.click(await screen.findByRole('option', { name: 'RFC 3339' }));
    expect(zones).not.toHaveBeenCalled();
    await user.click(setting('Time zone'));
    await screen.findByRole('option', { name: 'UTC' });
    expect(zones).toHaveBeenCalledTimes(1);
    zones.mockRestore();
  });

  it.each(['UNIX_MILLIS', 'LOCALE'] as const)('offers no precision for %s, which has none to set', (format) => {
    render(<Options start={{ format }} />);
    expect(setting('Precision')).toBeDisabled();
  });
});
