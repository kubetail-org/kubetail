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

import type { ApprovalDuration } from '@/gql/graphql';
import { storageKey } from '@/lib/storage-key';

// The scope each chat last approved with, which its next grantable request's menu
// starts on. It is kept in the window's sessionStorage, keyed by chat, so a pick
// never carries to another chat or window.
const PREFIX = storageKey('approval-scope:');

// Always is never kept: it writes a rule for every chat on the cluster, so the
// user picks it each time.
const KEEPABLE: readonly ApprovalDuration[] = ['Once', 'Command', 'Chat'];

/** The scope `chatID` keeps, or Once when it keeps none. */
export function keptScope(chatID: string): ApprovalDuration {
  try {
    const stored = sessionStorage.getItem(PREFIX + chatID);
    return KEEPABLE.find((scope) => scope === stored) ?? 'Once';
  } catch {
    return 'Once';
  }
}

export function keepScope(chatID: string, scope: ApprovalDuration) {
  if (!KEEPABLE.includes(scope)) return;
  try {
    sessionStorage.setItem(PREFIX + chatID, scope);
  } catch {
    // A refused write must not leave an older, wider scope in place.
    try {
      sessionStorage.removeItem(PREFIX + chatID);
    } catch {
      // Nothing is kept.
    }
  }
}
