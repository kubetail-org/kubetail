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

// Following a pressed notification as `followTarget` says: the Incidents dialog, or its
// details in the inbox. A press on an incident's notification made before the incidents
// land waits for them, then decides. A wait ends with nothing followed once its row
// leaves `notifications` or the caller stops being `active`.
import { useEffect, useRef, useState } from 'react';

import { useIncidents } from '@/lib/incidents';
import { followTarget } from '@/lib/notifications';
import type { FollowTarget, Notification } from '@/lib/notifications';

export function useFollowNotification(
  notifications: Notification[] | null,
  onFollow: (target: FollowTarget) => void,
  active: boolean,
): { waitingID: string | null; follow: (notification: Notification) => void } {
  const incidents = useIncidents();
  const [waitingID, setWaitingID] = useState<string | null>(null);
  // What a wait decided, each a new object, and the last one followed, so a redraw
  // with a new `onFollow` follows nothing again.
  const [decided, setDecided] = useState<FollowTarget | null>(null);
  const followed = useRef<FollowTarget | null>(null);
  useEffect(() => {
    if (!decided || followed.current === decided) return;
    followed.current = decided;
    onFollow(decided);
  }, [decided, onFollow]);

  // A popup closing stays mounted through its exit, and a row can leave its filter.
  const waiting = waitingID === null ? undefined : notifications?.find((n) => n.id === waitingID);
  if (waitingID !== null && (!active || (notifications !== null && !waiting))) {
    setWaitingID(null);
  } else if (waiting) {
    // Decided in the render the incidents can answer in.
    const target = followTarget(waiting, incidents);
    if (target) {
      setWaitingID(null);
      setDecided(target);
    }
  }

  const follow = (notification: Notification) => {
    const target = followTarget(notification, incidents);
    // A later press supersedes one still waiting.
    setWaitingID(target ? null : notification.id);
    if (target) onFollow(target);
  };
  return { waitingID, follow };
}
