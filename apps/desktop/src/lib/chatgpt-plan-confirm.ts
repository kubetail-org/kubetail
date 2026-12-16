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

// The ChatGPT plan's one-time confirmation: after the first sign-in, the window
// that started it says requests use the user's plan. Settings' Connectors tab and
// onboarding both start a sign-in, so both hold it.
import { useEffect, useState } from 'react';

import type { ChatGPTConnection } from '@/lib/connectors';
import { storageKey } from '@/lib/storage-key';

// planConfirmedKey marks the plan's confirmation as seen, once for every window.
// planPendingKey marks a sign-in this window started and has not confirmed: the
// window's own, kept while the view that started it is unmounted.
const planConfirmedKey = storageKey('chatgpt-plan-confirmed');
const planPendingKey = storageKey('chatgpt-plan-pending');

// Storage that refuses reads as unset, so a refused confirmed key shows the
// confirmation again; a refused write is dropped.
function isSet(storage: () => Storage, key: string): boolean {
  try {
    return storage().getItem(key) !== null;
  } catch {
    return false;
  }
}

function setFlag(storage: () => Storage, key: string, on: boolean) {
  try {
    if (on) storage().setItem(key, '1');
    else storage().removeItem(key);
  } catch {
    // Refused: the flag lasts as long as the hook's state.
  }
}

const local = () => localStorage;
const session = () => sessionStorage;

export type FirstConnectionConfirm = {
  // Draw the confirmation.
  open: boolean;
  // Seen: never again, in any window.
  dismiss: () => void;
  // Call as this window sends a sign-in.
  sent: () => void;
};

/**
 * The first connection's confirmation, shown only in the window that started it,
 * until the user dismisses it once. The confirmed key is read as the phase
 * reaches Connected, never at mount: another window may have set it since.
 */
export function useFirstConnectionConfirm(connection: ChatGPTConnection | undefined): FirstConnectionConfirm {
  const [sentHere, setSentHere] = useState(() => isSet(session, planPendingKey));
  // Each frame is a new object and a click sends none, so a frame saying the
  // attempt is over, or the one the view mounts onto, ends what this window sent.
  const [seen, setSeen] = useState<ChatGPTConnection>();
  if (connection !== seen) {
    setSeen(connection);
    if (connection?.phase === 'SignedOut' || connection?.phase === 'Failed') setSentHere(false);
  }
  useEffect(() => setFlag(session, planPendingKey, sentHere), [sentHere]);
  return {
    open: sentHere && connection?.phase === 'Connected' && !isSet(local, planConfirmedKey),
    dismiss: () => {
      setFlag(local, planConfirmedKey, true);
      setSentHere(false);
    },
    sent: () => setSentHere(true),
  };
}
