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

// The Settings dialog's Notifications tab: whether a new notification is also shown
// through the OS, how long a read one is kept, and whether the OS allows Kubetail's
// notifications. Each control draws the watch's value and sends its own setting
// alone, so a change in another window to the other setting is kept.
import { Button } from '@kubetail/ui/elements/button';
import { Switch } from '@kubetail/ui/elements/switch';
import { useState } from 'react';

import { Input } from '@/components/primitives/text-entry';
import { VisibleText } from '@/components/primitives/visible-text';
import { snapshotState } from '@/lib/graphql/use-folded-subscription';
import { useNotificationSettings } from '@/lib/notifications';
import { useOSNotificationPermission } from '@/lib/os-notification-permission';

import { Intro } from './group';

export function NotificationsSettings() {
  // A reconnect holds the settings, so the retention draft outlives it; a refused replay
  // drops them. A held value may miss a write since, so the writes wait for `live`.
  const { settings, live, phase, osEnabled, retentionDays } = useNotificationSettings();
  // Undefined until the host answers, which draws no line.
  const permission = useOSNotificationPermission();
  if (!settings) {
    if (snapshotState(phase) === 'failed') {
      return <p className="text-sm text-muted-foreground">The notification settings could not be loaded.</p>;
    }
    return null;
  }
  return (
    <Intro lede="The bell and the inbox keep each notification until it is read, then for as many days as set here. They hold at most 1,000: past that, the oldest read notification goes first, then the oldest unread. Nothing marks one read but you.">
      {permission === 'Denied' && (
        <p role="status" className="text-xs text-destructive">
          OS notifications are off for Kubetail. New notifications still appear in your inbox. Turn them on in System
          Settings › Notifications › Kubetail.
        </p>
      )}
      <ul className="divide-y rounded-lg border">
        <li className="flex flex-col gap-1 px-4 py-3">
          <div className="flex items-center gap-4">
            <div className="flex min-w-0 flex-1 flex-col gap-0.5">
              <span className="text-sm text-popover-foreground">Show OS notifications</span>
              <span className="text-xs text-muted-foreground">
                A new notification is shown through the OS while no Kubetail window has focus.
              </span>
            </div>
            <Switch
              aria-label="Show OS notifications"
              checked={settings.osEnabled}
              disabled={!live || osEnabled.sending}
              onCheckedChange={(enabled) => void osEnabled.run(enabled)}
            />
          </div>
          <Refusal error={osEnabled.error} />
        </li>
        <li className="flex flex-col gap-1 px-4 py-3">
          {/* Keyed on the stored days, so a write from any window resets the draft. */}
          <RetentionForm
            key={settings.retentionDays}
            days={settings.retentionDays}
            disabled={!live || retentionDays.sending}
            onSave={(days) => void retentionDays.run(days)}
          />
          <Refusal error={retentionDays.error} />
        </li>
      </ul>
    </Intro>
  );
}

function RetentionForm({
  days,
  disabled,
  onSave,
}: {
  days: number;
  disabled: boolean;
  onSave: (days: number) => void;
}) {
  const [draft, setDraft] = useState(String(days));
  // A whole number alone: Local-Server refuses one out of range, and the field's
  // own bounds do not stop a typed value.
  const saveable = /^\d+$/.test(draft) && draft !== String(days);
  return (
    <form
      className="flex items-center gap-4"
      onSubmit={(e) => {
        e.preventDefault();
        if (saveable && !disabled) onSave(Number(draft));
      }}
    >
      <label htmlFor="notification-retention-days" className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="text-sm text-popover-foreground">Keep read notifications for</span>
        <span className="text-xs text-muted-foreground">
          1 to 365 days. An unread notification is kept unless the inbox is full.
        </span>
      </label>
      <Input
        id="notification-retention-days"
        type="number"
        inputMode="numeric"
        min={1}
        max={365}
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        className="w-20"
      />
      <span className="text-sm text-muted-foreground">days</span>
      <Button type="submit" variant="outline" size="sm" disabled={disabled || !saveable}>
        Save
      </Button>
    </form>
  );
}

function Refusal({ error }: { error: string | null }) {
  if (!error) return null;
  return (
    <p role="alert" className="text-xs text-destructive">
      <VisibleText text={error} />
    </p>
  );
}
