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
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import type { NotificationSettingsControl } from '@/lib/notifications';
import type { OSNotificationPermission } from '@/lib/os-notification-permission';
import { expectCodeText } from '@/test-utils';

const { state, setOS, setDays } = vi.hoisted(() => ({
  state: {} as {
    settings: NotificationSettingsControl['settings'];
    live: boolean;
    phase: SubscriptionPhase;
    osError: string | null;
    daysError: string | null;
    permission: OSNotificationPermission | undefined;
  },
  setOS: vi.fn(),
  setDays: vi.fn(),
}));
vi.mock('@/lib/notifications', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/notifications')>()),
  useNotificationSettings: () => ({
    settings: state.settings,
    live: state.live,
    phase: state.phase,
    osEnabled: { sending: false, error: state.osError, run: setOS },
    retentionDays: { sending: false, error: state.daysError, run: setDays },
  }),
}));
vi.mock('@/lib/os-notification-permission', () => ({ useOSNotificationPermission: () => state.permission }));

const { NotificationsSettings } = await import('./notifications');

const days = () => screen.getByRole('spinbutton', { name: /Keep read notifications for/ });

beforeEach(() => {
  vi.clearAllMocks();
  state.settings = { osEnabled: true, retentionDays: 30 };
  state.live = true;
  state.phase = 'live';
  state.osError = null;
  state.daysError = null;
  state.permission = 'Granted';
});

describe('NotificationsSettings', () => {
  it('draws nothing before the first frame', () => {
    state.settings = undefined;
    state.live = false;
    state.phase = 'connecting';
    const { container } = render(<NotificationsSettings />);
    expect(container).toBeEmptyDOMElement();
  });

  it('says the settings could not be loaded when the watch is refused before its first frame', () => {
    state.settings = undefined;
    state.phase = 'failed';
    render(<NotificationsSettings />);
    expect(screen.getByText('The notification settings could not be loaded.')).toBeInTheDocument();
    expect(screen.queryByRole('switch')).toBeNull();
  });

  it('draws the stored settings', () => {
    render(<NotificationsSettings />);
    expect(screen.getByRole('switch', { name: 'Show OS notifications' })).toBeChecked();
    expect(days()).toHaveValue(30);
    expectCodeText(days());
  });

  it('sends the switch’s setting alone', async () => {
    render(<NotificationsSettings />);
    await userEvent.click(screen.getByRole('switch', { name: 'Show OS notifications' }));
    expect(setOS).toHaveBeenCalledWith(false);
    expect(setDays).not.toHaveBeenCalled();
  });

  it('sends the days alone, on Save, and holds Save until the draft differs', async () => {
    render(<NotificationsSettings />);
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
    await userEvent.clear(days());
    await userEvent.type(days(), '7{Enter}');
    expect(setDays).toHaveBeenCalledWith(7);
    expect(setOS).not.toHaveBeenCalled();
  });

  it.each(['', '2.5', '1e3'])('holds Save, and sends nothing, for the draft %j', async (typed) => {
    render(<NotificationsSettings />);
    await userEvent.clear(days());
    if (typed) await userEvent.type(days(), typed);
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
    await userEvent.type(days(), '{Enter}');
    // A submit that bypasses the disabled Save sends nothing either.
    fireEvent.submit(days().closest('form')!);
    expect(setDays).not.toHaveBeenCalled();
  });

  it('resets the draft to days another window wrote', async () => {
    const { rerender } = render(<NotificationsSettings />);
    await userEvent.clear(days());
    await userEvent.type(days(), '9');
    state.settings = { osEnabled: false, retentionDays: 14 };
    rerender(<NotificationsSettings />);
    expect(days()).toHaveValue(14);
    expect(screen.getByRole('switch', { name: 'Show OS notifications' })).not.toBeChecked();
  });

  it('keeps an unsaved draft through a reconnect, and holds the writes until it is live', async () => {
    const { rerender } = render(<NotificationsSettings />);
    await userEvent.clear(days());
    await userEvent.type(days(), '7');
    state.live = false;
    rerender(<NotificationsSettings />);
    expect(days()).toHaveValue(7);
    expect(screen.getByRole('switch', { name: 'Show OS notifications' })).toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
    // A submit that bypasses the disabled Save sends nothing either.
    fireEvent.submit(days().closest('form')!);
    expect(setDays).not.toHaveBeenCalled();
    state.live = true;
    rerender(<NotificationsSettings />);
    expect(days()).toHaveValue(7);
    expect(screen.getByRole('switch', { name: 'Show OS notifications' })).not.toHaveAttribute('aria-disabled');
    await userEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect(setDays).toHaveBeenCalledWith(7);
  });

  it('says the settings could not be loaded, and removes the controls, when Local-Server refuses the replay', () => {
    const { rerender } = render(<NotificationsSettings />);
    state.settings = undefined;
    state.live = false;
    state.phase = 'failed';
    rerender(<NotificationsSettings />);
    expect(screen.getByText('The notification settings could not be loaded.')).toBeInTheDocument();
    expect(screen.queryByRole('switch')).toBeNull();
    expect(screen.queryByRole('spinbutton')).toBeNull();
  });

  it('draws each refused write beside its control', () => {
    state.osError = 'os refused';
    state.daysError = 'days refused';
    render(<NotificationsSettings />);
    expect(screen.getAllByRole('alert').map((a) => a.textContent)).toEqual(['os refused', 'days refused']);
  });

  it('says while OS notifications are denied how to turn them on, and nothing otherwise', () => {
    state.permission = 'Denied';
    const { rerender } = render(<NotificationsSettings />);
    expect(screen.getByRole('status')).toHaveTextContent(
      'OS notifications are off for Kubetail. New notifications still appear in your inbox. Turn them on in System Settings › Notifications › Kubetail.',
    );
    for (const permission of ['Granted', 'NotDetermined', undefined] as const) {
      state.permission = permission;
      rerender(<NotificationsSettings />);
      expect(screen.queryByRole('status')).not.toBeInTheDocument();
    }
  });
});
