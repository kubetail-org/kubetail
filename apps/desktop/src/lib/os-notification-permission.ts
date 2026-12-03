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

// Whether the OS shows Kubetail's notifications, as the host reads it. The Settings
// dialog's Notifications tab says so while it is denied.
import { Channel, invoke } from '@tauri-apps/api/core';
import { useEffect, useState } from 'react';

import { reportHostError } from '@/lib/error-bus';

/** Whether the OS shows Kubetail's notifications, as the host last read it. */
export type OSNotificationPermission = 'Granted' | 'Denied' | 'NotDetermined';

/** The host's answer, kept current; undefined until its first frame. */
export function useOSNotificationPermission(): OSNotificationPermission | undefined {
  const [permission, setPermission] = useState<OSNotificationPermission>();
  useEffect(() => {
    let active = true;
    const channel = new Channel<OSNotificationPermission>((value) => {
      if (active) setPermission(value);
    });
    invoke('os_notification_permission_state_watch', { channel }).catch(reportHostError);
    return () => {
      active = false;
    };
  }, []);
  return permission;
}
